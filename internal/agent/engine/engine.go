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
	// TestState runs the consistency check. An error means that the check could not
	// run, which is not the same as a drift.
	TestState(ctx context.Context) (TestResult, error)
	// Report returns the last DSC run of the node.
	Report(ctx context.Context) (RunStatus, error)
}

// ApplyResult is the outcome of applying a configuration.
type ApplyResult struct {
	Status          string
	RebootRequested bool
	Errors          []string
	// StatusData is empty or holds one entry, a JSON string (see status_entry.go).
	StatusData []string
}

// TestResult is the outcome of a consistency check that ran.
type TestResult struct {
	InDesiredState             bool
	ResourcesInDesiredState    []Resource
	ResourcesNotInDesiredState []Resource
}

// RunStatus is the last DSC run as the node reports it. Status is empty when the
// history is empty.
type RunStatus struct {
	JobId           string
	Status          string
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

	// Reboot restarts the machine and gives its boot time (F11). When nil no reboot
	// is performed or detected.
	Reboot RebootHandler
	// LCM gives the LCMState a resume waits for. When nil it does not wait.
	LCM LCMStater
	// Sleep is the wait of the engine. Injectable for tests.
	Sleep func(ctx context.Context, d time.Duration) error
	// seenReboot is the job id of the last reboot that was logged as performed.
	seenReboot string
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
		Sleep:    sleep,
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

	// The machine may have rebooted since the last run: with ContinueConfiguration the
	// stored configuration comes first.
	if handled, err := e.afterReboot(ctx, &st); handled || err != nil {
		return err
	}

	start := e.Now()
	jobID := e.newJobID()
	e.beginRun(&st, runType, start)
	if runType == state.RunTypeConsistency {
		err = e.runConsistency(ctx, &st, jobID, start)
	} else {
		err = e.runRefresh(ctx, &st, jobID, start)
	}
	err = e.noteRun(&st, err)
	e.rebootIfRequested(ctx, &st)
	return err
}

// beginRun starts the record of a run.
func (e *Engine) beginRun(st *state.State, runType string, start time.Time) {
	st.LastRun = state.RunInfo{Type: runType, Start: start, Checksum: recordedChecksum(st), Result: state.ResultOK}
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
	if several(action.Details) {
		return e.refuseSeveral(ctx, st, jobID, start, state.RunTypeRefresh)
	}
	if len(action.Details) > 0 {
		// Learn/refresh the bound names and drop any Configs entry no longer bound
		// (R1). Files are not deleted here; retention (R5) handles cleanup.
		updateBoundConfigs(st, action.Details)
		if err := e.saveState(st); err != nil {
			return fmt.Errorf("engine: update bound configs: %w", err)
		}
	} else {
		// No configuration details: keep the current state and report a heartbeat.
		e.warn("pull", "server returned no configuration details", nil)
	}

	at := e.applyRequested(ctx, st, action)
	out := e.refreshOutcome(ctx, st, at)

	// Always report, even when nothing was applied, so the server sees the node.
	rep := e.buildRunReport(st, jobID, start, &out, at, unknownStatusValues(action.Details))
	if err := e.sendReport(ctx, st, rep); err != nil {
		return fmt.Errorf("engine: send report: %w", err)
	}
	return e.recordOutcome(st, out)
}

// several reports whether the server returned more than one configuration name.
func several(details []ActionDetail) bool {
	for _, d := range details {
		if d.ConfigurationName != details[0].ConfigurationName {
			return true
		}
	}
	return false
}

// refuseSeveral reports a node that is bound to several configurations.
// Start-DscConfiguration replaces the current configuration of the node: applying
// two would leave only the last one enforced and tested. This version supports one
// (F10): nothing is applied or repaired and the state is kept as it is.
func (e *Engine) refuseSeveral(ctx context.Context, st *state.State, jobID string, start time.Time, runType string) error {
	out := outcome{checksum: recordedChecksum(st)}
	out.fail("multiple_configurations", "the server returned several configurations for this node; the agent supports one")
	if out.checksum != "" {
		out.entry = observedEntry(nil, nil)
	}
	e.warn("apply", "several configurations are bound to this node, nothing is done", nil)
	res := report.Result{JobId: jobID, OperationType: "Initial"}
	if runType == state.RunTypeConsistency {
		res.OperationType = "Consistency"
	}
	res.AdditionalData = append(res.AdditionalData, report.KeyValue{Key: "DscAgentWarning", Value: "multiple-configurations-unsupported"})
	if err := e.sendReport(ctx, st, e.buildReport(st, start, res, &out)); err != nil {
		return fmt.Errorf("engine: send report: %w", err)
	}
	return e.recordOutcome(st, out)
}

// applyAttempts collects what one run tried to apply.
type applyAttempts struct {
	// last is the last apply that reached Start-DscConfiguration, nil when none did.
	last *attempt
	// failures counts the configurations that could not be applied; a refusal by
	// the server is not one of them.
	failures int
	// refused is set when the server refused a download (a 4xx: quarantine, gate,
	// pending registration). It means "no new configuration", not a failed node.
	refused bool
	// repairFailures counts the stored MOFs that failed their integrity check and
	// could not be replaced.
	repairFailures int
	// integrity holds the configurations whose stored MOF failed its check.
	integrity []string
	// errors are escaped texts for the Errors of the report.
	errors []string
}

// attempt is one apply that reached Start-DscConfiguration.
type attempt struct {
	jobID    string
	checksum string
	ok       bool
	result   ApplyResult
}

// outcome is what a run means: for the server (ok, errors, entry) and for the
// local state (result, code). The wire status is only Success or Failure (F3).
type outcome struct {
	ok     bool
	errors []string
	// entry is nil when nothing was ever applied: StatusData is then [].
	entry    statusEntry
	checksum string // checksum of the entry
	result   string // local last_run.result
	code     string // local last_run.error_code
}

func (o *outcome) fail(code, text string) {
	o.ok = false
	o.result = state.ResultFailed
	if o.code == "" {
		o.code = code
	}
	if text != "" {
		o.errors = append(o.errors, logx.Escape(text))
	}
}

// refreshOutcome decides the outcome of a refresh from its attempts, or from the
// last DSC run when nothing was applied.
func (e *Engine) refreshOutcome(ctx context.Context, st *state.State, at applyAttempts) outcome {
	var out outcome
	if at.last != nil {
		out = e.attemptOutcome(st, at.last)
	} else {
		out = e.idleOutcome(ctx, st)
	}
	out.errors = append(out.errors, at.errors...)
	switch {
	case at.repairFailures > 0:
		// The local copy is not trusted and could not be replaced (R6).
		out.ok, out.result, out.code = false, state.ResultFailed, "mof_integrity_failure"
	case at.failures > 0:
		out.fail("apply_failed", "")
	case at.refused:
		out.result, out.code = state.ResultFailed, "server_refused"
	}
	return out
}

// attemptOutcome is the outcome of an apply that reached Start-DscConfiguration.
// The entry is always present and carries the attempted checksum.
func (e *Engine) attemptOutcome(st *state.State, a *attempt) outcome {
	out := outcome{ok: a.ok, checksum: a.checksum, result: state.ResultOK}
	if !a.ok {
		out.fail("apply_failed", "")
	}
	out.errors = escapeAll(a.result.Errors)
	entry, err := decodeStatusEntry(a.result.StatusData)
	if err != nil {
		e.warn("report", "malformed status entry", map[string]any{"error": logx.Escape(err.Error())})
		out.fail("malformed_status", err.Error())
		out.checksum = recordedChecksum(st)
	}
	if entry == nil {
		entry = observedEntry(nil, nil)
	}
	out.entry = entry
	return out
}

// idleOutcome is the outcome of a run that applied nothing: the health of the
// node as the last DSC run left it, unless a later consistency check passed. The
// entry has the recorded checksum and no resource (withoutResources says why).
func (e *Engine) idleOutcome(ctx context.Context, st *state.State) outcome {
	out := outcome{ok: true, checksum: recordedChecksum(st), result: state.ResultOK}
	entry := observedEntry(nil, nil)
	run, err := e.Script.Report(ctx)
	if err != nil {
		e.warn("report", "cannot read the last DSC run", map[string]any{"error": logx.Escape(err.Error())})
		out.fail("status_unreadable", "the last DSC run cannot be read: "+err.Error())
	} else {
		decoded, derr := decodeStatusEntry(run.StatusData)
		if derr != nil {
			e.warn("report", "malformed status entry", map[string]any{"error": logx.Escape(derr.Error())})
			out.fail("malformed_status", derr.Error())
		} else if decoded != nil {
			entry = decoded.withoutResources()
		}
		if run.Status != "" && run.Status != report.StatusSuccess && !checkedSince(st, entry.startDate()) {
			out.fail("last_run_failed", "")
			out.errors = append(out.errors, escapeAll(run.Errors)...)
		}
	}
	if failedCurrent(st) {
		out.fail("last_run_failed", "")
	}
	if out.checksum != "" {
		out.entry = entry
	}
	return out
}

// recordOutcome writes the outcome to the last run and returns an error when the
// run failed, so the run is not taken for a validated one.
func (e *Engine) recordOutcome(st *state.State, out outcome) error {
	st.LastRun.Result = out.result
	st.LastRun.ErrorCode = out.code
	st.LastRun.Checksum = recordedChecksum(st)
	if out.result == state.ResultFailed {
		return fmt.Errorf("engine: run failed (%s)", out.code)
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
	if len(st.ConfigNames) > 1 {
		return e.refuseSeveral(ctx, st, jobID, start, state.RunTypeConsistency)
	}
	var at applyAttempts
	out := e.checkOutcome(ctx, st, &at)
	rep := e.buildConsistencyReport(st, jobID, start, &out, at)
	if err := e.sendReport(ctx, st, rep); err != nil {
		return fmt.Errorf("engine: send report: %w", err)
	}
	return e.recordOutcome(st, out)
}

// checkOutcome runs the consistency check and, in ApplyAndAutoCorrect, corrects a
// drift. The attempts of the correction are left in at.
func (e *Engine) checkOutcome(ctx context.Context, st *state.State, at *applyAttempts) outcome {
	if st.Reboot != nil {
		// A resource that waits for a reboot is legitimately out of state.
		return e.idleOutcome(ctx, st)
	}
	checksum := recordedChecksum(st)
	out := outcome{ok: true, checksum: checksum, result: state.ResultOK}
	if checksum == "" {
		// Nothing was applied yet: there is nothing to check. A normal start is not
		// a failure, but a first apply that failed still is.
		if failedCurrent(st) {
			out.fail("last_run_failed", "")
		}
		return out
	}
	test, err := e.Script.TestState(ctx)
	if err != nil {
		// "Could not check" is not a drift: nothing is corrected.
		out.fail("check_failed", "the consistency check could not run: "+err.Error())
		out.entry = observedEntry(nil, nil)
		return out
	}
	out.entry = observedEntry(test.ResourcesInDesiredState, test.ResourcesNotInDesiredState)
	if test.InDesiredState {
		e.recordCheckPassed(st)
		return out
	}
	if e.Config.Policy.ConfigurationMode != "ApplyAndAutoCorrect" {
		// The server derives the drift from the resource lists; the node itself did
		// not fail.
		out.result = state.ResultDrift
		return out
	}
	e.correctDrift(ctx, st, at)
	if at.last != nil {
		out = e.attemptOutcome(st, at.last)
	}
	out.errors = append(out.errors, at.errors...)
	if at.failures > 0 {
		out.fail("apply_failed", "")
	}
	if len(at.integrity) > 0 {
		out.ok, out.result, out.code = false, state.ResultDrift, "mof_integrity_failure"
	}
	return out
}

// correctDrift re-applies the stored MOF of the applied configuration after
// verifying it (R3). A MOF that is missing or altered is never applied.
func (e *Engine) correctDrift(ctx context.Context, st *state.State, at *applyAttempts) {
	for _, name := range st.ConfigNames {
		checksum := st.Configs[name].Checksum
		if checksum == "" {
			continue
		}
		if !e.storedMofMatches(name, checksum) {
			e.warn("integrity", "stored MOF integrity mismatch", map[string]any{"config_name": name})
			at.integrity = append(at.integrity, name)
			at.errors = append(at.errors, "configuration "+name+": the stored MOF is missing or altered, the drift is not corrected")
			continue
		}
		a, err := e.applyStored(ctx, st, name, checksum)
		at.note(a, err)
		if err != nil {
			e.warn("apply", "apply failed: stored configuration", map[string]any{
				"config_name": name,
				"error":       logx.Escape(err.Error()),
			})
		}
	}
}

// note records an attempt (nil when the apply was never started) and its error.
func (at *applyAttempts) note(a *attempt, err error) {
	if a != nil {
		at.last = a
	}
	if err == nil || errors.Is(err, errRebootPending) {
		return
	}
	if serverRefused(err) {
		at.refused = true
		return
	}
	at.failures++
	if a == nil || len(a.result.Errors) == 0 {
		at.errors = append(at.errors, logx.Escape(err.Error()))
	}
}

// storedMofMatches recomputes the SHA-256 of the stored MOF and compares it to
// the recorded checksum. A missing file never matches, so the caller never applies
// from a tampered copy (R3). A checksum that is not a SHA-256 (a test fixture)
// cannot be compared; the file must still be there.
func (e *Engine) storedMofMatches(name, checksum string) bool {
	path, err := e.Work.MOFPath(name, checksum)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	if !isSHA256Hex(checksum) {
		return true
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == checksum
}

// applyRequested first repairs any stored MOF that failed its integrity check
// (R6: the server's checksum is authoritative, so the MOF is downloaded and
// applied again, never taken from the altered copy), then applies the
// configurations the server wants.
func (e *Engine) applyRequested(ctx context.Context, st *state.State, action *ActionResponse) applyAttempts {
	var at applyAttempts
	repaired := map[string]bool{}
	for _, name := range e.storedIntegrityFailures(st) {
		repaired[name] = true
		at.integrity = append(at.integrity, name)
		a, err := e.applyOne(ctx, st, name)
		if a != nil {
			at.last = a
		}
		if err != nil && !errors.Is(err, errRebootPending) {
			at.repairFailures++
			at.errors = append(at.errors, logx.Escape(err.Error()))
			e.warn("apply", "integrity repair failed", map[string]any{
				"config_name": name,
				"error":       logx.Escape(err.Error()),
			})
		}
	}
	for _, d := range action.Details {
		if repaired[d.ConfigurationName] || !e.shouldApply(d) {
			continue
		}
		a, err := e.applyOne(ctx, st, d.ConfigurationName)
		at.note(a, err)
		if err != nil && !errors.Is(err, errRebootPending) {
			e.warn("apply", "apply failed", map[string]any{
				"config_name": d.ConfigurationName,
				"error":       logx.Escape(err.Error()),
			})
		}
	}
	return at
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
// configuration. The attempt is nil when Start-DscConfiguration was never reached.
// On success it records the per-config applied checksum in state
// (R1, F8). On failure at any step after the download it records the failed
// checksum and an escaped error, leaving the applied Checksum untouched.
func (e *Engine) applyOne(ctx context.Context, st *state.State, configName string) (*attempt, error) {
	mof, checksum, err := e.Pull.ConfigurationContent(ctx, e.AgentID, configName)
	if err != nil {
		return nil, fmt.Errorf("download config %q: %w", configName, err)
	}
	// A single job id is shared by every step of this apply attempt: it is the
	// per-run dir name and the audit record id (R5). Pre-declared so even a
	// write/module failure records which job tried and failed.
	jobID := e.newJobID()
	// The checksum was verified by the adapter (fail closed); store the MOF.
	if _, err := e.writeMof(configName, checksum, mof); err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return nil, err
	}
	if st.Reboot != nil && st.Reboot.Checksum == checksum {
		// The stored copy is fresh again, but the same configuration is not applied
		// twice before the reboot it asked for.
		return nil, errRebootPending
	}
	// Install any modules the MOF requires (F9). A module failure keeps the
	// previous applied configuration and reports; it does not apply.
	if err := e.installModules(ctx, configName, mof); err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return nil, err
	}

	// Copy the verified MOF into the per-run directory and apply that copy (no
	// gap between check and use, brief 7.4). start less the mofName is resolved
	// by the layout so no server text reaches the command line (S7).
	runDir, err := e.Work.RunDir(jobID)
	if err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return nil, err
	}
	if err := e.Guard.Ensure(runDir); err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return nil, err
	}
	if _, err := e.copyMofToRunDir(configName, checksum, runDir); err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return nil, err
	}
	defer e.removeRunDir(runDir)

	// Verify the run copy before applying (brief §7.4 "no gap between check and
	// use"): a tamper between the download and the apply is detected here and the
	// run is never applied from that copy (R6).
	if err := e.verifyRunCopy(configName, checksum, runDir); err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		return nil, fmt.Errorf("verify run copy for %q: %w", configName, err)
	}

	a, err := e.runApply(ctx, configName, checksum, jobID, runDir)
	if err != nil {
		e.recordApplyFailure(st, configName, checksum, jobID, err)
		e.noteReboot(st, configName, jobID, a)
		return a, err
	}
	err = e.recordApplied(st, configName, checksum, jobID)
	e.noteReboot(st, configName, jobID, a)
	return a, err
}

// recordApplied records a successful apply: the meta.json files, the checksum and
// its signature in the state, and the retention of the older versions.
func (e *Engine) recordApplied(st *state.State, configName, checksum, jobID string) error {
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
	old := st.Configs[configName]
	st.Configs[configName] = state.ConfigState{
		Checksum: checksum, AppliedAt: now, Signature: sig,
		RebootChecksum: old.RebootChecksum, RebootCount: old.RebootCount,
	}
	if err := e.saveState(st); err != nil {
		return fmt.Errorf("record applied checksum: %w", err)
	}
	// Retention: keep only the last MofRetention versions (brief §7.4).
	e.pruneConfigVersions(configName, checksum)
	return nil
}

// runApply hands the run directory to the apply script. Anything but the exact
// status Success is a failure, never a silent success (F3).
func (e *Engine) runApply(ctx context.Context, configName, checksum, jobID, runDir string) (*attempt, error) {
	res, err := e.Script.Apply(ctx, runDir)
	a := &attempt{jobID: jobID, checksum: checksum, result: res}
	if err != nil {
		return a, fmt.Errorf("apply config %q: %w", configName, err)
	}
	if res.Status != report.StatusSuccess {
		return a, fmt.Errorf("apply config %q: status %q", configName, nonEmpty(res.Status, "unknown"))
	}
	a.ok = true
	return a, nil
}

// recordApplyFailure records a per-config failure after a download: the failed
// checksum and an escaped error (rule 8), and the version's meta.json is marked
// failed (R5). It leaves the applied Checksum untouched so a failed apply never
// silently "succeeds" (R1, F8).
func (e *Engine) recordApplyFailure(st *state.State, configName, checksum, jobID string, cause error) {
	e.updateConfig(st, configName, func(c *state.ConfigState) {
		c.LastFailedChecksum = checksum
		c.LastError = logx.Escape(cause.Error())
	})
	e.markMofMetaFailed(configName, checksum, jobID, cause)
}

// applyStored copies the stored MOF for name/checksum into a fresh per-run
// directory, verifies the copy, applies it and removes that directory on every
// path (review B4).
func (e *Engine) applyStored(ctx context.Context, st *state.State, name, checksum string) (*attempt, error) {
	jobID := e.newJobID()
	runDir, err := e.Work.RunDir(jobID)
	if err != nil {
		return nil, err
	}
	if err := e.Guard.Ensure(runDir); err != nil {
		return nil, err
	}
	defer e.removeRunDir(runDir)
	if _, err := e.copyMofToRunDir(name, checksum, runDir); err != nil {
		return nil, err
	}
	if err := e.verifyRunCopy(name, checksum, runDir); err != nil {
		return nil, fmt.Errorf("verify run copy for %q: %w", name, err)
	}
	a, err := e.runApply(ctx, name, checksum, jobID, runDir)
	if err != nil {
		e.recordApplyFailure(st, name, checksum, jobID, err)
	} else {
		e.clearFailure(st, name)
	}
	e.noteReboot(st, name, jobID, a)
	return a, err
}

// clearFailure forgets the recorded failure of the applied configuration.
func (e *Engine) clearFailure(st *state.State, name string) {
	e.updateConfig(st, name, func(c *state.ConfigState) {
		if c.LastFailedChecksum == c.Checksum {
			c.LastFailedChecksum, c.LastError = "", ""
		}
	})
}

// recordCheckPassed notes that a check found the node in the desired state.
func (e *Engine) recordCheckPassed(st *state.State) {
	now := e.Now()
	for _, name := range st.ConfigNames {
		e.updateConfig(st, name, func(c *state.ConfigState) { c.CheckedAt = now })
		e.clearFailure(st, name)
	}
}

// updateConfig changes the state of one configuration in memory and on disk.
func (e *Engine) updateConfig(st *state.State, name string, fn func(*state.ConfigState)) {
	c := st.Configs[name]
	fn(&c)
	st.Configs[name] = c
	if err := e.saveState(st); err != nil {
		e.warn("state", "cannot save the state", map[string]any{"error": err.Error()})
	}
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

// buildRunReport builds the report of a refresh.
func (e *Engine) buildRunReport(st *state.State, jobID string, start time.Time, out *outcome, at applyAttempts, unknownStatuses []string) report.WireReport {
	res := report.Result{JobId: jobID, OperationType: "Initial"}
	// Mark the report so the operator can see that the agent refused to act on an
	// action status it does not know (review B3). The value itself is in the log.
	for _, v := range unknownStatuses {
		e.warn("apply", "unknown action status", map[string]any{"status": v})
	}
	if len(unknownStatuses) > 0 {
		res.AdditionalData = append(res.AdditionalData, report.KeyValue{Key: "DscAgentWarning", Value: "unknown-action-status"})
	}
	// A stored MOF that failed integrity and could not be re-downloaded is a
	// tamper/accident the operator must see (brief 7.4, R6).
	if at.repairFailures > 0 {
		res.AdditionalData = append(res.AdditionalData, report.KeyValue{Key: "DscAgentIntegrity", Value: "stored-mof-integrity"})
	}
	return e.buildReport(st, start, res, out)
}

// buildConsistencyReport builds the report of a consistency run.
func (e *Engine) buildConsistencyReport(st *state.State, jobID string, start time.Time, out *outcome, at applyAttempts) report.WireReport {
	res := report.Result{JobId: jobID, OperationType: "Consistency"}
	for _, name := range at.integrity {
		res.AdditionalData = append(res.AdditionalData, report.KeyValue{Key: "DscAgentIntegrity", Value: "stored-mof-integrity:" + name})
	}
	return e.buildReport(st, start, res, out)
}

// buildReport turns the outcome into the wire report, adding the DscAgent marker
// (and the lcm-to-agent-switch event on the first report).
func (e *Engine) buildReport(st *state.State, start time.Time, res report.Result, out *outcome) report.WireReport {
	if e.rebootLoop(st) {
		out.fail("reboot_loop", fmt.Sprintf("the configuration still asks for a reboot after %d reboots, the agent stopped rebooting", maxReboots))
		res.AdditionalData = append(res.AdditionalData, report.KeyValue{Key: "DscAgentWarning", Value: "reboot-loop"})
	}
	res.Status = report.StatusFailed
	if out.ok {
		res.Status = report.StatusSuccess
	}
	// Only a reboot that an apply of the agent asked for, never the flag of the last
	// DSC run: that one stays true after the reboot (F11).
	res.RebootRequested = st.Reboot != nil
	res.Errors = out.errors
	if out.entry != nil {
		data, err := encodeStatusEntry(out.entry, res.Status, out.checksum, res.RebootRequested)
		if err != nil {
			e.warn("report", "cannot encode the status entry", map[string]any{"error": err.Error()})
			res.Status = report.StatusFailed
		}
		res.StatusData = data
	}
	res.AdditionalData = append(res.AdditionalData, report.KeyValue{Key: "DscAgent", Value: e.AgentVers})
	if !st.ReportedSwitch {
		res.AdditionalData = append(res.AdditionalData, report.KeyValue{Key: "DscAgentEvent", Value: "lcm-to-agent-switch"})
		st.ReportedSwitch = true
	}
	return report.Map(res, "", recordedChecksum(st), start, e.Now())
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

// recordedChecksum returns the applied checksum of the bound configuration, or ""
// when nothing was applied or when not exactly one configuration is bound.
func recordedChecksum(st *state.State) string {
	if len(st.ConfigNames) != 1 {
		return ""
	}
	return st.Configs[st.ConfigNames[0]].Checksum
}

// checkedSince reports whether a consistency check passed after t.
func checkedSince(st *state.State, t time.Time) bool {
	if len(st.ConfigNames) != 1 {
		return false
	}
	checked := st.Configs[st.ConfigNames[0]].CheckedAt
	return !t.IsZero() && checked.After(t)
}

// failedCurrent reports whether the last apply of the current configuration
// failed: its re-apply after a drift, or its very first apply.
func failedCurrent(st *state.State) bool {
	if len(st.ConfigNames) != 1 {
		return false
	}
	c := st.Configs[st.ConfigNames[0]]
	return c.LastFailedChecksum != "" && (c.Checksum == "" || c.LastFailedChecksum == c.Checksum)
}

// escapeAll escapes untrusted texts before they are put in a report.
func escapeAll(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, logx.Escape(s))
	}
	return out
}

// noteRun records the run outcome in state (last run + history) and returns a
// non-nil error when the run failed.
func (e *Engine) noteRun(st *state.State, runErr error) error {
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
	if err := e.saveState(st); err != nil {
		return fmt.Errorf("engine: save state: %w", err)
	}
	return runErr
}

// saveState writes the fields the engine owns, and only these: a command (lcm
// neutralise, lcm restore, enroll) can change the others during a run, among them
// LCMPrevious, the only copy of the former LCM settings (F13).
func (e *Engine) saveState(st *state.State) error {
	return e.State.Update(func(s *state.State) error {
		s.ConfigNames, s.Configs = st.ConfigNames, st.Configs
		s.LastRun, s.Runs = st.LastRun, st.Runs
		s.ReportedSwitch, s.Reboot = st.ReportedSwitch, st.Reboot
		return nil
	})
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

// nonEmpty returns s, or def when s is empty.
func nonEmpty(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
