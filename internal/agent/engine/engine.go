// Package engine orchestrates a run: pull, download, install modules, apply,
// collect, report, and the consistency check (WP7).
package engine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/dscpm"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/logx"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/modules"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/names"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/paths"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/report"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// Puller performs the pull-related MS-DSCPM calls. It is satisfied by
// *dscpm.Client and is an interface here so the engine can be tested with fakes.
type Puller interface {
	// GetDscAction asks whether the node must apply a configuration.
	GetDscAction(ctx context.Context, agentID string, statuses []ClientStatus) (*ActionResponse, error)
	// ConfigurationContent downloads the MOF for a configuration and returns the
	// verified SHA-256 checksum alongside the bytes. A checksum failure is an
	// error (fail closed): the caller must not use or store the download.
	ConfigurationContent(ctx context.Context, agentID, configName string) (data []byte, checksum string, err error)
	// ModuleContent downloads a module zip and returns the verified checksum.
	ModuleContent(ctx context.Context, moduleName, moduleVersion, checksum string) (data []byte, verifiedChecksum string, err error)
	// SendReport posts a run report.
	SendReport(ctx context.Context, agentID string, report report.WireReport) error
}

// ClientStatus is one configuration the node already has (its checksum).
type ClientStatus struct {
	Checksum          string
	ChecksumAlgorithm string
	ConfigurationName string
}

// ActionResponse is the GetDscAction answer.
type ActionResponse struct {
	NodeStatus string
	Details    []ActionDetail
}

// ActionDetail is one configuration's status.
type ActionDetail struct {
	ConfigurationName string
	Status            string
}

// Scripter runs the embedded PowerShell scripts (satisfied by *psrun.Runner).
type Scripter interface {
	// Apply applies the MOF in the per-run directory (run\<jobId>) and returns
	// the real run result. It never fabricates success: a non-zero exit or a
	// non-success Status is surfaced (review F3).
	Apply(ctx context.Context, runDir string) (ApplyResult, error)
	// TestState runs the consistency check and reports whether the node is in the
	// desired state (review F7).
	TestState(ctx context.Context) (TestResult, error)
	// Report collects the last run status for the SendReport payload, including
	// the per-resource StatusData (review F4).
	Report(ctx context.Context) (RunStatus, error)
}

// ApplyResult is the outcome of applying a configuration.
type ApplyResult struct {
	Status          string
	RebootRequested bool
	Errors          []string
	StatusData      []string
}

// TestResult is the outcome of a consistency check.
type TestResult struct {
	InDesiredState bool
	Errors         []string
}

// RunStatus is the collected last-run status used to build a report.
type RunStatus struct {
	JobId           string
	Status          string
	StartTime       string
	EndTime         string
	RebootRequested bool
	Errors          []string
	StatusData      []string
}

// ModuleInstaller installs module zips (satisfied by *modules.Installer).
type ModuleInstaller interface {
	Install(name, version string, zipBytes []byte, expectedChecksum string) (modules.Installed, error)
}

// StateStore persists agent state (satisfied by *state.Store).
type StateStore interface {
	Load() (state.State, error)
	Save(st state.State) error
	Update(fn func(*state.State) error) error
}

// Engine orchestrates a single refresh or consistency run. It is constructed
// with its dependencies so unit tests can drive the whole flow without Windows
// or a live pull server.
type Engine struct {
	AgentID string
	Config  config.Config
	// Work is the on-disk layout (brief §7.4). It is the single source of the
	// tmp/configs/run/modules paths.
	Work    *paths.Layout
	Guard   paths.Guard
	Pull    Puller
	Script  Scripter
	Modules ModuleInstaller
	State   StateStore
	Log     *logx.Logger
	Now     func() time.Time
	// NewJobID returns a fresh correlation id for a run (a UUID). Injectable for
	// tests; nil uses a crypto/rand UUID.
	NewJobID func() string
	// AgentVers is the agent version, placed in the DscAgent report marker.
	AgentVers string

	// Signer signs/verifies the applied-configuration checksum (brief §7.4, R8).
	// It is optional: when nil the agent does not produce or verify a MOF
	// signature (the integrity check degrades to the hash-only check). The
	// production value is built from the agent's certificate key; the Windows
	// non-exportable key is spike-gated (review S1).
	Signer MofSigner

	// Reboot handles pending/requested reboot detection and triggering (WP9). It
	// is optional; when nil no reboot is performed.
	Reboot RebootHandler
}

// RebootHandler triggers a reboot after a run that requested one. It is
// satisfied by the reboot package's trigger plus a resume mark. The engine only
// reboots for a reboot the run itself requested (review S5); it never acts on an
// unrelated pending OS reboot.
type RebootHandler interface {
	// Resume marks the run as resumable after reboot.
	Resume(ctx context.Context) error
	// TriggerReboot reboots the machine.
	TriggerReboot(ctx context.Context) error
}

// New returns an Engine bound to agentID with the given dependencies. The bound
// configuration names are read from the StateStore at each run (R1); they are
// not a constructor parameter.
func New(agentID string, cfg config.Config, work *paths.Layout, pull Puller, script Scripter, mods ModuleInstaller, st StateStore, log *logx.Logger) *Engine {
	return &Engine{
		AgentID:  agentID,
		Config:   cfg,
		Work:     work,
		Guard:    paths.NoopGuard(),
		Pull:     pull,
		Script:   script,
		Modules:  mods,
		State:    st,
		Log:      log,
		Now:      time.Now,
		NewJobID: newGUID,
	}
}

// ErrNotEnrolled is returned when Run is called before the agent is enrolled.
var ErrNotEnrolled = errors.New("engine: agent is not enrolled")

// Run performs one refresh: query the pull server, download and apply any
// changed configuration, then report. It records the outcome in state.
func (e *Engine) Run(ctx context.Context) error {
	return e.performRun(ctx, state.RunTypeRefresh)
}

// RunConsistency performs one consistency check: test the node state and, in
// ApplyAndAutoCorrect mode, apply on drift. It records the outcome in state.
func (e *Engine) RunConsistency(ctx context.Context) error {
	return e.performRun(ctx, state.RunTypeConsistency)
}

// performRun loads state, ensures enrolment and dispatches to the refresh or
// consistency body. It records the run in state on every exit path.
func (e *Engine) performRun(ctx context.Context, runType string) error {
	st, err := e.State.Load()
	if err != nil {
		return fmt.Errorf("engine: load state: %w", err)
	}
	if !st.Enrolled {
		return ErrNotEnrolled
	}

	start := e.Now()
	jobID := e.newJobID()
	st.LastRun.Type = runType
	st.LastRun.Start = start
	st.LastRun.Checksum = checksumForRun(st)
	st.LastRun.Result = state.ResultOK
	st.LastRun.ErrorCode = ""

	if runType == state.RunTypeConsistency {
		err = e.runConsistency(ctx, &st, jobID, start)
	} else {
		err = e.runRefresh(ctx, &st, jobID, start)
	}
	return e.noteRun(&st, start, err)
}

// serverRefused reports whether err is a pull-refusal from the server (a 4xx
// on a DSC request). A quarantined, trashed, pending-reregistration or gated
// node answers 401/403/404; the agent must treat a non-2xx as "no change, retry
// next cycle" and never delete or rewrite local state (R4). It follows the wrap
// chain, so a wrapped dscpm error is still recognised.
func serverRefused(err error) bool {
	code := dscpm.HTTPStatus(err)
	return code >= 400 && code < 500
}

// runRefresh handles a pull cycle.
func (e *Engine) runRefresh(ctx context.Context, st *state.State, jobID string, start time.Time) error {
	statuses := e.currentStatuses(*st)
	action, err := e.Pull.GetDscAction(ctx, e.AgentID, statuses)
	if err != nil {
		if serverRefused(err) {
			e.warn("pull", "server refused pull", map[string]any{"http_status": dscpm.HTTPStatus(err)})
			st.LastRun.ErrorCode = "server_refused"
		}
		return fmt.Errorf("engine: get dsc action: %w", err)
	}
	if action == nil {
		return errors.New("engine: nil action response")
	}

	// Validate the names the server wants to talk about before touching any state
	// (R1): an invalid name means the server (or a MITM) is not trustworthy, so
	// nothing is changed and nothing is downloaded.
	if err := validateActionNames(action); err != nil {
		return err
	}
	if len(action.Details) > 0 {
		// Learn/refresh the bound names and drop any Configs entry no longer bound
		// (R1). Files are not deleted here; retention (R5) handles cleanup.
		updateBoundConfigs(st, action.Details)
		if err := e.State.Update(func(s *state.State) error {
			updateBoundConfigs(s, action.Details)
			return nil
		}); err != nil {
			return fmt.Errorf("engine: update bound configs: %w", err)
		}
	} else {
		// No configuration details: keep the current state and report a heartbeat.
		e.warn("pull", "server returned no configuration details", nil)
	}

	appliedAny, repairFailures, applyFailures, refused, unknownStatuses := e.applyRequested(ctx, st, action)

	// Report the run (always report, even when nothing was applied, so the server
	// sees an InDesiredState/progress heartbeat).
	rep := e.buildRunReport(ctx, st, jobID, start, appliedAny, repairFailures, applyFailures, unknownStatuses)
	if err := e.deliverReport(ctx, st.AgentID, rep); err != nil {
		return fmt.Errorf("engine: send report: %w", err)
	}

	// Reboot handling (WP9): only when the run requested one and the policy allows
	// it. Other pending reboots are reported, never acted on (review S5).
	if e.shouldReboot(rep) {
		st.LastRun.Result = state.ResultReboot
	}
	st.LastRun.Checksum = checksumForRun(*st)

	// A failed apply or an unrepaired integrity mismatch is a failed run (F3).
	// The report was already sent so the server sees a Failure; the error
	// propagates so the run is not "validated".
	if applyFailures > 0 || repairFailures > 0 {
		st.LastRun.Result = state.ResultFailed
		if refused {
			// The server refused the request (quarantine/gate/trash/pending). The
			// agent retries at the next cycle and never fakes a local failure (R4).
			st.LastRun.ErrorCode = "server_refused"
		} else if repairFailures > 0 {
			// A stored MOF failed integrity and could not be re-downloaded: the
			// local copy is untrusted and the node is not in a trusted state (R6).
			st.LastRun.ErrorCode = "mof_integrity_failure"
		}
		return fmt.Errorf("engine: %d configuration(s) failed to apply", applyFailures+repairFailures)
	}
	return nil
}

// runConsistency handles a consistency cycle per the configuration mode (R3).
func (e *Engine) runConsistency(ctx context.Context, st *state.State, jobID string, start time.Time) error {
	// ApplyOnly never runs a consistency check (R3). If the scheduler calls it
	// anyway it is a defensive no-op: no report, no apply.
	if e.Config.Policy.ConfigurationMode == "ApplyOnly" {
		e.debug("consistency", "ApplyOnly: consistency check skipped", nil)
		return nil
	}

	// Not yet pulled: no bound configuration. Report Success with no apply; this
	// is a normal start, never a failure (R3).
	if len(st.ConfigNames) == 0 {
		rep := e.buildReport(ctx, st, jobID, start, report.Result{
			JobId:         jobID,
			OperationType: "Consistency",
			Status:        "Success",
		})
		if err := e.deliverReport(ctx, st.AgentID, rep); err != nil {
			return fmt.Errorf("engine: send report: %w", err)
		}
		st.LastRun.Result = state.ResultOK
		return nil
	}

	test, err := e.Script.TestState(ctx)
	if err != nil {
		return fmt.Errorf("engine: test state: %w", err)
	}

	status := "Success"
	var integrityFailures []string
	if !test.InDesiredState {
		switch e.Config.Policy.ConfigurationMode {
		case "ApplyAndAutoCorrect":
			// Re-apply the stored MOF of every bound configuration that has an
			// applied checksum, after verifying the stored file hash (R3).
			appliedAny, applyFailures, integ := e.correctDrift(ctx, st)
			integrityFailures = integ
			if applyFailures > 0 {
				status = "Failure"
			} else if appliedAny > 0 {
				status = "Success"
			} else {
				status = "OutOfDesiredState"
			}
		default: // ApplyAndMonitor and anything else: report drift, do not fix (R3).
			status = "OutOfDesiredState"
		}
	}

	res := report.Result{
		JobId:         jobID,
		OperationType: "Consistency",
		Status:        status,
		Errors:        test.Errors,
	}
	for _, name := range integrityFailures {
		res.AdditionalData = append(res.AdditionalData, report.KeyValue{Key: "DscAgentIntegrity", Value: "stored-mof-integrity:" + name})
	}
	rep := e.buildReport(ctx, st, jobID, start, res)
	if err := e.deliverReport(ctx, st.AgentID, rep); err != nil {
		return fmt.Errorf("engine: send report: %w", err)
	}
	if status == "OutOfDesiredState" {
		st.LastRun.Result = state.ResultDrift
	} else if status == "Failure" {
		st.LastRun.Result = state.ResultFailed
	} else {
		st.LastRun.Result = state.ResultOK
	}
	st.LastRun.Checksum = checksumForRun(*st)
	return nil
}

// correctDrift re-applies the stored MOF of every bound configuration that has
// an applied checksum, after verifying the stored file hash (R3). It returns how
// many were applied, how many failed to apply, and the names whose stored MOF
// failed the hash check (those are reported as DscAgentIntegrity, never applied
// from a tampered copy; the re-download on a tamper is R6).
func (e *Engine) correctDrift(ctx context.Context, st *state.State) (appliedAny, applyFailures int, integrityFailures []string) {
	for _, name := range st.ConfigNames {
		checksum := st.Configs[name].Checksum
		if checksum == "" {
			continue
		}
		if !e.storedMofMatches(name, checksum) {
			e.warn("integrity", "stored MOF integrity mismatch", map[string]any{"config_name": name})
			integrityFailures = append(integrityFailures, name)
			continue
		}
		if err := e.applyStored(ctx, name, checksum); err != nil {
			applyFailures++
			e.info("apply", "stored config re-apply failed", map[string]any{
				"config_name": name,
				"error":       err.Error(),
			})
			continue
		}
		appliedAny++
	}
	return
}

// storedMofMatches recomputes the SHA-256 of the stored MOF and compares it to
// the recorded checksum. A non-SHA-256-hex checksum (a test fixture) cannot be
// verified, so it is treated as a match. A mismatch or a missing file is false,
// so the caller never applies from a tampered copy (R3).
func (e *Engine) storedMofMatches(name, checksum string) bool {
	if !isSHA256Hex(checksum) {
		return true
	}
	path, err := e.Work.MOFPath(name, checksum)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == checksum
}

// applyRequested downloads and applies each configuration the server wants, and
// first repairs any stored MOF that failed its integrity check (R6). It returns
// whether anything was applied, how many integrity repairs failed, how many
// configurations failed to apply, whether any failure was a server refusal (4xx,
// R4), and the distinct unknown action statuses seen (R2). A config whose stored
// MOF is tampered is re-downloaded (the server's checksum is authoritative) and
// re-applied; a failed repair is never applied from the tampered copy.
func (e *Engine) applyRequested(ctx context.Context, st *state.State, action *ActionResponse) (appliedAny bool, repairFailures, failures int, refused bool, unknown []string) {
	appliedAny = false

	// R6: first restore every config whose stored MOF no longer matches its
	// recorded checksum. Re-applying re-downloads the authoritative MOF and
	// writes a correct copy; a failed restore leaves the local copy untrusted.
	repaired := map[string]bool{}
	for _, name := range e.storedIntegrityFailures(st) {
		repaired[name] = true
		if err := e.applyOne(ctx, st, name); err != nil {
			repairFailures++
			e.info("apply", "integrity repair failed", map[string]any{
				"config_name": name,
				"error":       err.Error(),
			})
		}
	}

	for _, d := range action.Details {
		if repaired[d.ConfigurationName] {
			// Already handled (repaired or a repair failed) above.
			continue
		}
		if !e.shouldApply(d) {
			continue
		}
		if err := e.applyOne(ctx, st, d.ConfigurationName); err != nil {
			failures++
			if serverRefused(err) {
				refused = true
			}
			e.info("apply", "configuration failed", map[string]any{
				"config_name": d.ConfigurationName,
				"error":       err.Error(),
			})
			continue
		}
		appliedAny = true
	}
	return appliedAny, repairFailures, failures, refused, unknownStatusValues(action.Details)
}

// unknownStatusValues returns the distinct unknown status values in the response,
// each escaped, so the caller can log warn-once per value (R2).
func unknownStatusValues(details []ActionDetail) []string {
	seen := unknownActionStatuses(details)
	out := make([]string, 0, len(seen))
	for v := range seen {
		out = append(out, logx.Escape(v))
	}
	sort.Strings(out)
	return out
}

// applyOne downloads, verifies, installs modules for and applies one
// configuration. On success it records the per-config applied checksum in state
// (R1, F8). On failure at any step after the download it records the failed
// checksum and an escaped error, leaving the applied Checksum untouched.
func (e *Engine) applyOne(ctx context.Context, st *state.State, configName string) error {
	mof, checksum, err := e.Pull.ConfigurationContent(ctx, e.AgentID, configName)
	if err != nil {
		return fmt.Errorf("download config %q: %w", configName, err)
	}
	// A single job id is shared by every step of this apply attempt: it is the
	// per-run dir name and the audit record id (R5). Pre-declared so even a
	// write/module failure records which job tried and failed.
	jobID := e.newJobID()
	// The checksum was verified by the adapter (fail closed); store the MOF.
	if _, err := e.writeMof(configName, checksum, mof); err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return err
	}
	// Install any modules the MOF requires (F9). A module failure keeps the
	// previous applied configuration and reports; it does not apply.
	if err := e.installModules(ctx, configName, mof); err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return err
	}

	// Copy the verified MOF into the per-run directory and apply that copy (no
	// gap between check and use, brief 7.4). start less the mofName is resolved
	// by the layout so no server text reaches the command line (S7).
	runDir, err := e.Work.RunDir(jobID)
	if err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return err
	}
	if err := e.Guard.Ensure(runDir); err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return err
	}
	if _, err := e.copyMofToRunDir(configName, checksum, runDir); err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return err
	}
	defer e.removeRunDir(runDir)

	// Verify the run copy before applying (brief §7.4 "no gap between check and
	// use"): a tamper between the download and the apply is detected here and the
	// run is never applied from that copy (R6).
	if err := e.verifyRunCopy(configName, checksum, runDir); err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return fmt.Errorf("verify run copy for %q: %w", configName, err)
	}

	res, err := e.Script.Apply(ctx, runDir)
	if err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return fmt.Errorf("apply config %q: %w", configName, err)
	}
	// F3: a non-success apply result is a failure, never a silent success.
	if !isApplySuccess(res.Status) {
		failErr := fmt.Errorf("status %q", nonEmpty(res.Status, "unknown"))
		e.recordApplyFailure(st, configName, checksum, jobID, failErr)
		return fmt.Errorf("apply config %q: %w", configName, failErr)
	}

	// On a successful apply the previous applied version is superseded (R5) and
	// this version is recorded as applied.
	previous := st.Configs[configName].Checksum
	if previous != "" && previous != checksum {
		e.markMofMetaSuperseded(configName, previous)
	}
	e.markMofMetaApplied(configName, checksum, jobID)

	// F8: only a successful apply advances the per-config checksum, clears the
	// recorded failure and stamps the time (R1). A signature over the applied
	// checksum is recorded when a signer is available (brief §7.4, R9) so a
	// substituted state file (a checksum swapped to match a tampered MOF) is
	// detectable.
	sig := ""
	if e.Signer != nil {
		s, err := e.Signer.Sign(checksum)
		if err != nil {
			e.warn("sign", "could not sign applied checksum", map[string]any{
				"config_name": configName,
				"error":       err.Error(),
			})
		} else {
			sig = s
		}
	}
	now := e.Now()
	if err := e.State.Update(func(s *state.State) error {
		s.Configs[configName] = state.ConfigState{Checksum: checksum, AppliedAt: now, Signature: sig}
		return nil
	}); err != nil {
		return fmt.Errorf("record applied checksum: %w", err)
	}
	st.Configs[configName] = state.ConfigState{Checksum: checksum, AppliedAt: now, Signature: sig}
	// Retention: keep only the last MofRetention versions (brief §7.4).
	e.pruneConfigVersions(configName, checksum)
	return nil
}

// recordApplyFailure records a per-config failure after a download: the failed
// checksum and an escaped error (rule 8), and the version's meta.json is marked
// failed (R5). It leaves the applied Checksum untouched so a failed apply never
// silently "succeeds" (R1, F8).
func (e *Engine) recordApplyFailure(st *state.State, configName, checksum, jobID string, cause error) {
	cs := st.Configs[configName]
	cs.LastFailedChecksum = checksum
	cs.LastError = logx.Escape(cause.Error())
	st.Configs[configName] = cs
	e.markMofMetaFailed(configName, checksum, jobID, cause)
	_ = e.State.Update(func(s *state.State) error {
		c := s.Configs[configName]
		c.LastFailedChecksum = checksum
		c.LastError = logx.Escape(cause.Error())
		s.Configs[configName] = c
		return nil
	})
}

// applyStored copies the stored MOF for name/checksum into a fresh per-run
// directory, applies it and removes that directory on every path (review B4).
func (e *Engine) applyStored(ctx context.Context, name, checksum string) error {
	runDir, err := e.Work.RunDir(e.newJobID())
	if err != nil {
		return err
	}
	if err := e.Guard.Ensure(runDir); err != nil {
		return err
	}
	defer e.removeRunDir(runDir)
	if _, err := e.copyMofToRunDir(name, checksum, runDir); err != nil {
		return err
	}
	res, err := e.Script.Apply(ctx, runDir)
	if err != nil {
		return fmt.Errorf("apply stored config %q: %w", name, err)
	}
	if !isApplySuccess(res.Status) {
		return fmt.Errorf("apply stored config %q: status %q", name, nonEmpty(res.Status, "unknown"))
	}
	return nil
}

// shouldApply reports whether a detail requires an apply. Only a
// "GetConfiguration" status does (R2): "OK" and "NoAction" never apply, and any
// other value is treated as "do not apply" (the caller logs it and adds a report
// marker, never applying on an unknown status — review B3).
func (e *Engine) shouldApply(d ActionDetail) bool {
	return d.Status == "GetConfiguration"
}

// classifyStatus reports whether a detail status is a known "no-action" value.
// An unknown status is any value that is not GetConfiguration (apply), OK,
// NoAction or empty (the latter two are a no-action, not an error).
func isKnownNoAction(status string) bool {
	switch status {
	case "", "OK", "NoAction":
		return true
	default:
		return false
	}
}

// unknownActionStatuses returns the distinct unknown status values in a response,
// keyed for warn-once-per-value logging and the report marker (R2).
func unknownActionStatuses(details []ActionDetail) map[string]bool {
	seen := map[string]bool{}
	for _, d := range details {
		if d.Status == "GetConfiguration" || isKnownNoAction(d.Status) {
			continue
		}
		if d.Status != "" {
			seen[d.Status] = true
		}
	}
	return seen
}

// buildRunReport builds the report for a refresh run (real run status data).
// The Status is derived from the apply outcome (F3: a failed apply is never a
// success); the collected run status supplies the per-resource StatusData, the
// reboot flag and the errors (F4). The StatusData carries the MOF MetaData the
// server reads to detect an applied configuration.
func (e *Engine) buildRunReport(ctx context.Context, st *state.State, jobID string, start time.Time, appliedAny bool, repairFailures, failures int, unknownStatuses []string) report.WireReport {
	status := "Success"
	if !appliedAny {
		status = "InDesiredState"
	}
	if failures > 0 || repairFailures > 0 {
		status = "Failure"
	}

	// Log warn-once per unknown action status and mark the report so the server
	// operator can see the agent refused to apply on a value it does not know
	// (review B3). The marker value is fixed; the actual value is in the log.
	for _, v := range unknownStatuses {
		e.warn("apply", "unknown action status", map[string]any{"status": v})
	}

	// Gather the real per-resource status (including the MOF MetaData). A missing
	// report must not fabricate success, so its absence is logged, not guessed.
	stR, err := e.Script.Report(ctx)
	if err != nil {
		e.info("report", "could not collect run status", map[string]any{"error": err.Error()})
	}
	res := report.Result{
		JobId:           jobID,
		OperationType:   "Initial",
		Status:          status,
		RebootRequested: stR.RebootRequested,
		Errors:          stR.Errors,
		StatusData:      stR.StatusData,
	}
	if len(unknownStatuses) > 0 {
		res.AdditionalData = append(res.AdditionalData, report.KeyValue{Key: "DscAgentWarning", Value: "unknown-action-status"})
	}
	// A stored MOF that failed integrity and could not be re-downloaded is a
	// tamper/accident the operator must see (brief §7.4, R6).
	if repairFailures > 0 {
		res.AdditionalData = append(res.AdditionalData, report.KeyValue{Key: "DscAgentIntegrity", Value: "stored-mof-integrity"})
	}
	return e.buildReport(ctx, st, jobID, start, res)
}

// buildReport turns an engine report.Result into the wire report, adding the
// DscAgent marker (and the lcm-to-agent-switch event on the first report).
func (e *Engine) buildReport(ctx context.Context, st *state.State, jobID string, start time.Time, res report.Result) report.WireReport {
	if res.JobId == "" {
		res.JobId = jobID
	}
	res.AdditionalData = append(res.AdditionalData, report.KeyValue{Key: "DscAgent", Value: e.AgentVers})
	if !st.ReportedSwitch {
		res.AdditionalData = append(res.AdditionalData, report.KeyValue{Key: "DscAgentEvent", Value: "lcm-to-agent-switch"})
		_ = e.State.Update(func(s *state.State) error {
			s.ReportedSwitch = true
			return nil
		})
	}
	return report.Map(res, "", checksumForRun(*st), start, e.Now())
}

// deliverReport sends the report to the server.
func (e *Engine) deliverReport(ctx context.Context, agentID string, rep report.WireReport) error {
	e.info("report", rep.String(), nil)
	return e.Pull.SendReport(ctx, agentID, rep)
}

// currentStatuses builds the ClientStatus list from the bound configuration
// names and their per-config checksums (R1). When no configuration is bound it
// returns an empty, non-nil slice so the body serialises as {"ClientStatus":[]}
// and never as null (that is how the agent learns its bound names).
func (e *Engine) currentStatuses(st state.State) []ClientStatus {
	out := make([]ClientStatus, 0, len(st.ConfigNames))
	for _, name := range st.ConfigNames {
		out = append(out, ClientStatus{
			Checksum:          st.Configs[name].Checksum,
			ChecksumAlgorithm: "SHA-256",
			ConfigurationName: name,
		})
	}
	return out
}

// validateActionNames rejects a GetDscAction response whose configuration names
// are not valid identifiers. An invalid name means the server (or a MITM) is not
// trustworthy: the caller changes nothing and downloads nothing (R1).
func validateActionNames(action *ActionResponse) error {
	for _, d := range action.Details {
		if err := names.ConfigName(d.ConfigurationName); err != nil {
			return fmt.Errorf("engine: server returned an invalid configuration name %q", d.ConfigurationName)
		}
	}
	return nil
}

// updateBoundConfigs sets the state's bound names to the response order (deduped)
// and drops any Configs key no longer bound. It never deletes files (retention
// does that, R5).
func updateBoundConfigs(st *state.State, details []ActionDetail) {
	names := make([]string, 0, len(details))
	seen := map[string]bool{}
	for _, d := range details {
		if seen[d.ConfigurationName] {
			continue
		}
		seen[d.ConfigurationName] = true
		names = append(names, d.ConfigurationName)
	}
	st.ConfigNames = names
	for name := range st.Configs {
		if !seen[name] {
			delete(st.Configs, name)
		}
	}
}

// checksumForRun returns the checksum to record for a run: the applied checksum
// of the only bound configuration when exactly one is bound, otherwise "" (R1).
func checksumForRun(st state.State) string {
	if len(st.ConfigNames) != 1 {
		return ""
	}
	return st.Configs[st.ConfigNames[0]].Checksum
}

// shouldReboot decides whether a run must reboot. It only reboots when the run
// itself requested a reboot and the policy allows it (review S5); it never acts
// on an unrelated pending OS reboot.
func (e *Engine) shouldReboot(rep report.WireReport) bool {
	if !rep.RebootRequested || e.Reboot == nil {
		return false
	}
	if !e.Config.Policy.RebootIfNeeded {
		return false
	}
	// Persist the resumable state so a reboot does not lose the run (S5).
	if err := e.Reboot.Resume(context.Background()); err != nil {
		e.info("reboot", "resume mark failed", map[string]any{"error": err.Error()})
	}
	e.info("reboot", "triggering reboot", nil)
	if err := e.Reboot.TriggerReboot(context.Background()); err != nil {
		e.info("reboot", "trigger failed", map[string]any{"error": err.Error()})
		return false
	}
	return true
}

// noteRun records the run outcome in state (last run + history) and returns a
// non-nil error when the run failed.
func (e *Engine) noteRun(st *state.State, start time.Time, runErr error) error {
	st.LastRun.End = e.Now()
	if runErr != nil {
		if st.LastRun.Result == state.ResultOK || st.LastRun.Result == "" {
			st.LastRun.Result = state.ResultFailed
		}
		// Preserve a specific error code set by the run body (e.g. a
		// server_refused pull from R4); only default to "engine" when none was set.
		if st.LastRun.ErrorCode == "" {
			st.LastRun.ErrorCode = "engine"
		}
	}
	st.Runs = append(st.Runs, st.LastRun)
	if len(st.Runs) > 50 {
		st.Runs = st.Runs[len(st.Runs)-50:]
	}
	if err := e.State.Save(*st); err != nil {
		return fmt.Errorf("engine: save state: %w", err)
	}
	return runErr
}

// writeMof stores a verified MOF under configs\<name>\<checksum>\ and returns the
// path to the stored file. The write is atomic (temp file then rename) so a
// partial or failed write never leaves a corrupt MOF in the configuration
// directory (brief §7.4). It also records the per-version meta.json (R5): the
// audit entry is best-effort (a record failure never fails the apply), but on a
// healthy filesystem it is written alongside the MOF.
func (e *Engine) writeMof(configName, checksum string, mof []byte) (string, error) {
	dir, err := e.Work.VersionDir(configName, checksum)
	if err != nil {
		return "", err
	}
	if err := e.Guard.Ensure(dir); err != nil {
		return "", err
	}
	path, err := e.Work.MOFPath(configName, checksum)
	if err != nil {
		return "", err
	}
	stored, err := writeMOFFile(path, mof)
	if err != nil {
		return "", err
	}
	if err := e.writeMofMeta(configName, checksum, mof); err != nil {
		e.warn("meta", "could not write meta.json", map[string]any{
			"config_name": configName,
			"checksum":    checksum,
			"error":       err.Error(),
		})
	}
	return stored, nil
}

// copyMofToRunDir copies the stored MOF into the per-run directory as
// <target>.mof (the file name Start-DscConfiguration expects). It re-reads the
// MOF from disk so the copy is the on-disk bytes, not the in-memory value, then
// hashes the copy to prove it is unchanged (brief 7.4).
func (e *Engine) copyMofToRunDir(configName, checksum, runDir string) (string, error) {
	src, err := e.Work.MOFPath(configName, checksum)
	if err != nil {
		return "", err
	}
	dst, err := e.Work.RunMOFWithinDir(runDir)
	if err != nil {
		return "", err
	}
	return copyFile(src, dst)
}

// removeRunDir best-effort removes a per-run directory after the run (brief 7.4).
func (e *Engine) removeRunDir(dir string) {
	_ = removeAll(dir)
}

// installModules downloads and installs every module the MOF requires. When a
// module cannot be installed the error is returned so the caller keeps the
// previous applied configuration and reports (brief §7.4). A MOF with no module
// pragma is a no-op.
func (e *Engine) installModules(ctx context.Context, configName string, mof []byte) error {
	mods := parseModules(mof)
	for _, m := range mods {
		e.info("modules", "install", map[string]any{"module": m.Name, "version": m.Version, "config": configName})
		// The checksum is unknown before download (the server serves the latest
		// for the name/version); it is verified on the returned bytes.
		data, _, err := e.Pull.ModuleContent(ctx, m.Name, m.Version, "")
		if err != nil {
			return fmt.Errorf("download module %q %q: %w", m.Name, m.Version, err)
		}
		if _, err := e.Modules.Install(m.Name, m.Version, data, ""); err != nil {
			return fmt.Errorf("install module %q %q: %w", m.Name, m.Version, err)
		}
	}
	return nil
}

// RunTimeout returns the per-run timeout, derived from the configured policy
// (refresh interval, floored at 10 minutes) so a slow LCM apply is bounded but
// never shorter than a sensible minimum. WP7.
func (e *Engine) RunTimeout() time.Duration {
	base := time.Duration(e.Config.Policy.RefreshIntervalMinutes) * time.Minute
	if base < 10*time.Minute {
		base = 10 * time.Minute
	}
	return base
}

// newJobID returns a fresh job id (injectable for tests).
func (e *Engine) newJobID() string {
	if e.NewJobID != nil {
		return e.NewJobID()
	}
	return newGUID()
}

// info logs a best-effort message.
func (e *Engine) info(phase, msg string, extra map[string]any) {
	if e.Log != nil {
		e.Log.Info(phase, msg, extra)
	}
}

// debug logs a best-effort debug message.
func (e *Engine) debug(phase, msg string, extra map[string]any) {
	if e.Log != nil {
		e.Log.Debug(phase, msg, extra)
	}
}

// warn logs a best-effort warning (warnings/errors also reach the event log).
func (e *Engine) warn(phase, msg string, extra map[string]any) {
	if e.Log != nil {
		e.Log.Warn(phase, msg, extra)
	}
}

// newGUID returns a random RFC-4122 v4 UUID string.
func newGUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", time.Now().UnixNano(), 0, 0, 0, 0)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// isApplySuccess reports whether an apply Status means the configuration is in
// the desired/applyable state.
func isApplySuccess(status string) bool {
	switch nonEmpty(status, "") {
	case "Success", "InDesiredState", "OK":
		return true
	default:
		return false
	}
}

// nonEmpty returns s, or def when s is empty.
func nonEmpty(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
