package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/modules"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/paths"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// --- fakes ---

type fakePuller struct {
	action       *ActionResponse
	actionErr    error
	mof          []byte
	mofChecksum  string
	contentErr   error
	moduleZip    []byte
	moduleErr    error
	report       *Report
	reportErr    error
	sentStatuses []ClientStatus
}

func (f *fakePuller) GetDscAction(ctx context.Context, agentID string, statuses []ClientStatus) (*ActionResponse, error) {
	f.sentStatuses = statuses
	if f.actionErr != nil {
		return nil, f.actionErr
	}
	return f.action, nil
}
func (f *fakePuller) ConfigurationContent(ctx context.Context, agentID, configName string) ([]byte, string, error) {
	if f.contentErr != nil {
		return nil, "", f.contentErr
	}
	if f.mofChecksum == "" {
		f.mofChecksum = "abcdef"
	}
	return f.mof, f.mofChecksum, nil
}
func (f *fakePuller) ModuleContent(ctx context.Context, moduleName, moduleVersion, checksum string) ([]byte, string, error) {
	if f.moduleErr != nil {
		return nil, "", f.moduleErr
	}
	return f.moduleZip, "abcdef", nil
}
func (f *fakePuller) SendReport(ctx context.Context, agentID string, report Report) error {
	f.report = &report
	return f.reportErr
}

type fakeScripter struct {
	applyErr    error
	applyCalled bool
	lcmStatus   map[string]any
	lcmErr      error
}

func (f *fakeScripter) Apply(ctx context.Context, mofPath string) (scriptResult, error) {
	f.applyCalled = true
	if f.applyErr != nil {
		return scriptResult{}, f.applyErr
	}
	return scriptResult{Value: map[string]any{"Status": "InDesiredState"}}, nil
}
func (f *fakeScripter) GetLcmStatus(ctx context.Context) (scriptResult, error) {
	if f.lcmErr != nil {
		return scriptResult{}, f.lcmErr
	}
	if f.lcmStatus == nil {
		f.lcmStatus = map[string]any{"ConfigurationMode": "ApplyAndMonitor"}
	}
	return scriptResult{Value: f.lcmStatus}, nil
}

type fakeModules struct {
	installed []modules.Installed
	err       error
}

func (f *fakeModules) Install(name, version string, zipBytes []byte, expectedChecksum string) (modules.Installed, error) {
	if f.err != nil {
		return modules.Installed{}, f.err
	}
	inst := modules.Installed{Name: name, Version: version, Dir: filepath.Join("mods", name)}
	f.installed = append(f.installed, inst)
	return inst, nil
}

type fakeState struct {
	st  state.State
	err error
}

func (f *fakeState) Load() (state.State, error) { return f.st, f.err }
func (f *fakeState) Save(st state.State) error  { f.st = st; return f.err }
func (f *fakeState) Update(fn func(*state.State) error) error {
	fn(&f.st)
	return f.err
}

// --- helpers ---

func newTestEngine(t *testing.T, pull *fakePuller) (*Engine, *fakeScripter, *fakeState) {
	t.Helper()
	script := &fakeScripter{}
	var st state.State
	st.Enrolled = true
	st.AppliedChecksum = ""
	stState := &fakeState{st: st}
	cfg := config.Default()
	cfg.ServerURL = "https://pull.example.com"
	layout, err := paths.New(filepath.Join(t.TempDir(), "work"), "localhost")
	if err != nil {
		t.Fatalf("paths.New: %v", err)
	}
	e := New("agent-1", cfg, []string{"web"}, layout, pull, script, &fakeModules{}, stState, nil)
	return e, script, stState
}

func testActionApply() *ActionResponse {
	return &ActionResponse{
		NodeStatus: "Apply",
		Details:    []ActionDetail{{ConfigurationName: "web", Status: "Apply"}},
	}
}

// --- tests ---

func TestRunNotEnrolled(t *testing.T) {
	pull := &fakePuller{action: &ActionResponse{NodeStatus: "OK"}}
	script := &fakeScripter{}
	st := &fakeState{st: state.Default()} // not enrolled
	cfg := config.Default()
	cfg.ServerURL = "https://pull.example.com"
	layout, _ := paths.New(t.TempDir(), "localhost")
	e := New("agent-1", cfg, nil, layout, pull, script, &fakeModules{}, st, nil)
	if err := e.Run(context.Background()); !errors.Is(err, ErrNotEnrolled) {
		t.Fatalf("Run = %v, want ErrNotEnrolled", err)
	}
}

func TestRunAppliesAndReports(t *testing.T) {
	pull := &fakePuller{action: testActionApply(), mof: []byte("// mof")}
	e, script, st := newTestEngine(t, pull)
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !script.applyCalled {
		t.Fatalf("apply script not called")
	}
	if pull.report == nil {
		t.Fatalf("report not sent")
	}
	if pull.report.Status != "Success" {
		t.Fatalf("report status = %q", pull.report.Status)
	}
	if st.st.LastRun.Result != state.ResultOK {
		t.Fatalf("last run result = %q", st.st.LastRun.Result)
	}
	if st.st.LastRun.Type != state.RunTypeRefresh {
		t.Fatalf("last run type = %q", st.st.LastRun.Type)
	}
	// The MOF must have been written to work dir.
	if len(pull.sentStatuses) != 1 || pull.sentStatuses[0].ConfigurationName != "web" {
		t.Fatalf("statuses = %+v", pull.sentStatuses)
	}
	// Verify the MOF file exists on disk under configs\<name>\<checksum>\.
	found := false
	entries, _ := os.ReadDir(e.Work.Root())
	for _, ent := range entries {
		if ent.Name() == "configs" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no configs dir written under work dir")
	}
}

func TestRunNoActionSkipsApply(t *testing.T) {
	pull := &fakePuller{action: &ActionResponse{NodeStatus: "OK", Details: []ActionDetail{{ConfigurationName: "web", Status: "OK"}}}}
	e, script, st := newTestEngine(t, pull)
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if script.applyCalled {
		t.Fatalf("apply should not be called when server says OK")
	}
	if pull.report == nil {
		t.Fatalf("report not sent on OK run")
	}
	if st.st.LastRun.Result != state.ResultOK {
		t.Fatalf("result = %q", st.st.LastRun.Result)
	}
}

func TestRunPullErrorRecordsFailed(t *testing.T) {
	pull := &fakePuller{actionErr: errors.New("boom")}
	e, _, st := newTestEngine(t, pull)
	if err := e.Run(context.Background()); err == nil {
		t.Fatalf("Run should fail on pull error")
	}
	if st.st.LastRun.Result != state.ResultFailed {
		t.Fatalf("result = %q, want failed", st.st.LastRun.Result)
	}
	if st.st.LastRun.ErrorCode != "pull" {
		t.Fatalf("error code = %q, want pull", st.st.LastRun.ErrorCode)
	}
}

func TestRunApplyErrorRecordsFailed(t *testing.T) {
	pull := &fakePuller{action: testActionApply(), mof: []byte("// mof")}
	e, script, st := newTestEngine(t, pull)
	script.applyErr = errors.New("apply failed")
	if err := e.Run(context.Background()); err == nil {
		t.Fatalf("Run should fail on apply error")
	}
	if st.st.LastRun.Result != state.ResultFailed {
		t.Fatalf("result = %q, want failed", st.st.LastRun.Result)
	}
}

// fakeReboot reports a requested reboot and records the trigger.
type fakeReboot struct {
	pending   bool
	triggered bool
}

func (f *fakeReboot) Pending(ctx context.Context) (bool, error) { return f.pending, nil }
func (f *fakeReboot) TriggerReboot(ctx context.Context) error   { f.triggered = true; return nil }
func (f *fakeReboot) Resume(ctx context.Context) error          { return nil }

func TestRunRebootsWhenRequested(t *testing.T) {
	pull := &fakePuller{action: testActionApply(), mof: []byte("// mof")}
	e, _, st := newTestEngine(t, pull)
	rb := &fakeReboot{pending: true}
	e.Reboot = rb
	e.Config.Policy.RebootIfNeeded = true
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !rb.triggered {
		t.Fatalf("reboot not triggered")
	}
	if st.st.LastRun.Result != state.ResultReboot {
		t.Fatalf("result = %q, want reboot", st.st.LastRun.Result)
	}
}

func TestRunNoRebootWhenPolicyRefuses(t *testing.T) {
	pull := &fakePuller{action: testActionApply(), mof: []byte("// mof")}
	e, _, st := newTestEngine(t, pull)
	rb := &fakeReboot{pending: true}
	e.Reboot = rb
	e.Config.Policy.RebootIfNeeded = false
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rb.triggered {
		t.Fatalf("reboot should not be triggered when policy refuses")
	}
	if st.st.LastRun.Result != state.ResultOK {
		t.Fatalf("result = %q, want ok", st.st.LastRun.Result)
	}
}

// TestRunDownloadErrorDoesNotReachWorkDir verifies that a download/checksum
// failure (fail closed) leaves no MOF in the work directory and does not advance
// the applied checksum (review F9, task T3).
func TestRunDownloadErrorDoesNotReachWorkDir(t *testing.T) {
	pull := &fakePuller{action: testActionApply(), mof: []byte("// mof"), contentErr: errors.New("checksum mismatch (fail closed)")}
	e, script, st := newTestEngine(t, pull)
	if err := e.Run(context.Background()); err == nil {
		t.Fatalf("Run should fail on a download/checksum error")
	}
	if script.applyCalled {
		t.Fatalf("apply must not be called when the MOF failed verification")
	}
	if st.st.LastRun.Result != state.ResultFailed {
		t.Fatalf("result = %q, want failed", st.st.LastRun.Result)
	}
	if st.st.AppliedChecksum != "" {
		t.Fatalf("applied checksum advanced to %q on a failed download", st.st.AppliedChecksum)
	}
	// No MOF may have reached the work directory.
	found := false
	entries, _ := os.ReadDir(e.Work.Root())
	for _, ent := range entries {
		if ent.Name() != "" {
			// Only the guard-created dirs (if any) may exist; there must be no
			// configs dir with a stored MOF.
			if ent.Name() == "configs" {
				found = true
			}
		}
	}
	if found {
		t.Fatalf("a configs dir was created despite a failed download")
	}
}
