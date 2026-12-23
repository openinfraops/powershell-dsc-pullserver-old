// Package engine orchestrates a run: pull, download, install modules, apply,
// collect, report, and the consistency check (WP7).
package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/logx"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/modules"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/paths"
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
	SendReport(ctx context.Context, agentID string, report Report) error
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

// Report is the report posted to the server.
type Report struct {
	JobId               string
	OperationType       string
	RefreshMode         string
	Status              string
	ReportFormatVersion string
	StartTime           string
	EndTime             string
	RebootRequested     bool
	Errors              []string
	StatusData          []string
	AdditionalData      []KeyValue
}

// KeyValue is a report AdditionalData entry.
type KeyValue struct {
	Key   string
	Value string
}

// Scripter runs the embedded PowerShell scripts (satisfied by *psrun.Runner).
type Scripter interface {
	// Apply applies a downloaded MOF and returns the LCM status and a reboot hint.
	Apply(ctx context.Context, mofPath string) (scriptResult, error)
	// GetLcmStatus reads the local configuration manager status.
	GetLcmStatus(ctx context.Context) (scriptResult, error)
}

// scriptResult is the JSON result of a script invocation.
type scriptResult struct {
	Value map[string]any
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
	// ConfigNames are the configurations the node is bound to (from the pull
	// server at registration). Used to build the GetDscAction ClientStatus list.
	ConfigNames []string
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

	// Reboot handles pending/requested reboot detection and triggering (WP9). It
	// is optional; when nil no reboot is performed.
	Reboot RebootHandler
}

// RebootHandler detects and triggers a reboot. It is satisfied by the reboot
// package's Detector plus a trigger.
type RebootHandler interface {
	// Pending reports whether the OS currently has a reboot pending.
	Pending(ctx context.Context) (bool, error)
	// TriggerReboot reboots the machine.
	TriggerReboot(ctx context.Context) error
	// Resume marks the run as resumable after reboot.
	Resume(ctx context.Context) error
}

// New returns an Engine bound to agentID with the given dependencies.
func New(agentID string, cfg config.Config, configNames []string, work *paths.Layout, pull Puller, script Scripter, mods ModuleInstaller, st StateStore, log *logx.Logger) *Engine {
	return &Engine{
		AgentID:     agentID,
		Config:      cfg,
		ConfigNames: configNames,
		Work:        work,
		Guard:       paths.NoopGuard(),
		Pull:        pull,
		Script:      script,
		Modules:     mods,
		State:       st,
		Log:         log,
		Now:         time.Now,
	}
}

// ErrNotEnrolled is returned when Run is called before the agent is enrolled.
var ErrNotEnrolled = errors.New("engine: agent is not enrolled")

// Run performs one refresh: query the pull server, download and apply any
// changed configuration, then report. It records the outcome in state.
func (e *Engine) Run(ctx context.Context) error {
	e.info("run", "refresh: start", map[string]any{"agent": e.AgentID})
	defer e.info("run", "refresh: end", map[string]any{"agent": e.AgentID})

	st, err := e.State.Load()
	if err != nil {
		return fmt.Errorf("engine: load state: %w", err)
	}
	if !st.Enrolled {
		return ErrNotEnrolled
	}

	start := e.Now()
	st.LastRun.Type = state.RunTypeRefresh
	st.LastRun.Start = start

	// 1. Pull: ask the server what to do.
	statuses := e.currentStatuses(st)
	action, err := e.Pull.GetDscAction(ctx, e.AgentID, statuses)
	if err != nil {
		return e.noteRun(&st, state.ResultFailed, "pull", err)
	}
	if action == nil {
		return e.noteRun(&st, state.ResultOK, "pull", errors.New("engine: nil action response"))
	}

	// 2. For each configuration, download and apply when the server asks for it.
	applied, err := e.applyConfigurations(ctx, st, action)
	if err != nil {
		return e.noteRun(&st, state.ResultFailed, "apply", err)
	}

	// 2b. Reboot handling (WP9): if a reboot is pending or the applied config
	// requested one and the policy allows it, resume after reboot and trigger it.
	if e.handleReboot(ctx, &st, applied) {
		return e.noteRun(&st, state.ResultReboot, "reboot", nil)
	}

	// 3. Collect the LCM status and report.
	result, err := e.collectAndReport(ctx, st, applied)
	if err != nil {
		return e.noteRun(&st, state.ResultFailed, "report", err)
	}

	return e.noteRun(&st, result, "refresh", nil)
}

// handleReboot decides whether to reboot. It returns true when a reboot was
// triggered (the run ends with a reboot result). Reboot detection is best-effort
// and only runs when a RebootHandler is wired in (WP9).
func (e *Engine) handleReboot(ctx context.Context, st *state.State, applied bool) bool {
	if e.Reboot == nil {
		return false
	}
	// Honour a reboot requested by the applied configuration. This is surfaced
	// by the LCM status report; we conservatively treat a requested reboot as
	// pending so the policy decides.
	pending, err := e.Reboot.Pending(ctx)
	if err != nil {
		e.info("reboot", "detect failed", map[string]any{"error": err.Error()})
		return false
	}
	if !pending && !st.IndicatesReboot {
		return false
	}
	if !e.Config.Policy.RebootIfNeeded {
		// Policy says do not reboot; mark the run as drift/ok so it continues.
		return false
	}
	// Mark that the run should resume after reboot, then trigger it (best-effort).
	if err := e.Reboot.Resume(ctx); err != nil {
		e.info("reboot", "resume mark failed", map[string]any{"error": err.Error()})
	}
	e.info("reboot", "triggering reboot", nil)
	if err := e.Reboot.TriggerReboot(ctx); err != nil {
		e.info("reboot", "trigger failed", map[string]any{"error": err.Error()})
		return false
	}
	return true
}

// currentStatuses builds the ClientStatus list from the applied config names and
// their checksums. Without a per-config checksum we report the applied checksum
// for each bound configuration so the server can decide whether to re-apply.
func (e *Engine) currentStatuses(st state.State) []ClientStatus {
	if len(e.ConfigNames) == 0 {
		return nil
	}
	out := make([]ClientStatus, 0, len(e.ConfigNames))
	for _, name := range e.ConfigNames {
		out = append(out, ClientStatus{
			Checksum:          st.AppliedChecksum,
			ChecksumAlgorithm: "SHA-256",
			ConfigurationName: name,
		})
	}
	return out
}

// applyConfigurations downloads and applies each configuration the server wants.
// It returns whether anything was applied.
func (e *Engine) applyConfigurations(ctx context.Context, st state.State, action *ActionResponse) (bool, error) {
	applied := false
	for _, d := range action.Details {
		if !e.shouldApply(d) {
			continue
		}
		mof, checksum, err := e.Pull.ConfigurationContent(ctx, e.AgentID, d.ConfigurationName)
		if err != nil {
			return applied, fmt.Errorf("engine: download config %q: %w", d.ConfigurationName, err)
		}
		// The checksum was verified by the adapter (fail closed); store the MOF
		// under configs\<name>\<checksum>\ and apply that copy.
		mofPath, err := e.writeMof(d.ConfigurationName, checksum, mof)
		if err != nil {
			return applied, err
		}
		res, err := e.Script.Apply(ctx, mofPath)
		if err != nil {
			return applied, fmt.Errorf("engine: apply config %q: %w", d.ConfigurationName, err)
		}
		_ = res
		applied = true
	}
	return applied, nil
}

// shouldApply reports whether a detail requires an apply.
func (e *Engine) shouldApply(d ActionDetail) bool {
	// NodeStatus "Apply" (or a per-config Status that is not "OK"/"NoAction")
	// means the server wants us to apply.
	switch d.Status {
	case "", "OK", "NoAction":
		return false
	default:
		return true
	}
}

// collectAndReport gathers the LCM status and posts a report.
func (e *Engine) collectAndReport(ctx context.Context, st state.State, applied bool) (string, error) {
	res, err := e.Script.GetLcmStatus(ctx)
	if err != nil {
		return state.ResultFailed, fmt.Errorf("engine: collect LCM status: %w", err)
	}
	_ = res

	report := e.buildReport(applied)
	if err := e.Pull.SendReport(ctx, e.AgentID, report); err != nil {
		return state.ResultFailed, fmt.Errorf("engine: send report: %w", err)
	}
	return state.ResultOK, nil
}

// buildReport constructs the SendReport payload.
func (e *Engine) buildReport(applied bool) Report {
	now := e.Now().UTC().Format(time.RFC3339)
	status := "Success"
	if !applied {
		status = "InDesiredState"
	}
	return Report{
		RefreshMode:         "Pull",
		Status:              status,
		ReportFormatVersion: "2.0",
		StartTime:           now,
		EndTime:             now,
		RebootRequested:     false,
		AdditionalData:      nil,
	}
}

// writeMof stores a verified MOF under configs\<name>\<checksum>\ and returns the
// path to the stored file. The write is atomic (temp file then rename) so a
// partial or failed write never leaves a corrupt MOF in the configuration
// directory (brief §7.4).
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
	return writeMOFFile(path, mof)
}

// noteRun records the run result and error in state, then returns a non-nil
// error when the run failed.
func (e *Engine) noteRun(st *state.State, result, phase string, runErr error) error {
	st.LastRun.End = e.Now()
	st.LastRun.Result = result
	if runErr != nil {
		st.LastRun.ErrorCode = phase
	}
	if err := e.State.Save(*st); err != nil {
		return fmt.Errorf("engine: save state: %w", err)
	}
	return runErr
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

// info logs a best-effort message.
func (e *Engine) info(phase, msg string, extra map[string]any) {
	if e.Log != nil {
		e.Log.Info(phase, msg, extra)
	}
}
