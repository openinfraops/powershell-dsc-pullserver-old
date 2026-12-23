package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/modules"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// --- fakes ---

type fakePuller struct {
	action       *ActionResponse
	actionErr    error
	mof          []byte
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
func (f *fakePuller) ConfigurationContent(ctx context.Context, agentID, configName string) ([]byte, error) {
	if f.contentErr != nil {
		return nil, f.contentErr
	}
	return f.mof, nil
}
func (f *fakePuller) ModuleContent(ctx context.Context, moduleName, moduleVersion, checksum string) ([]byte, error) {
	if f.moduleErr != nil {
		return nil, f.moduleErr
	}
	return f.moduleZip, nil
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
	dir := t.TempDir()
	script := &fakeScripter{}
	var st state.State
	st.Enrolled = true
	st.AppliedChecksum = ""
	stState := &fakeState{st: st}
	cfg := config.Default()
	cfg.ServerURL = "https://pull.example.com"
	e := New("agent-1", cfg, []string{"web"}, filepath.Join(dir, "work"), pull, script, &fakeModules{}, stState, nil)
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
	e := New("agent-1", cfg, nil, t.TempDir(), pull, script, &fakeModules{}, st, nil)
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
	// Verify the MOF file exists on disk.
	found := false
	entries, _ := os.ReadDir(e.WorkDir)
	for _, ent := range entries {
		if filepath.Ext(ent.Name()) == ".mof" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no .mof written to work dir")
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

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		"web":       "web",
		"my config": "my config",
		"a/b\\c:d":  "a_b_c_d",
		"...":       "...", // dots are not stripped; only separators are replaced
		"<web>|x":   "_web__x",
	}
	for in, want := range cases {
		if got := sanitizeName(in); got != want {
			t.Fatalf("sanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
	// Empty and "." fall back to a digest.
	for _, in := range []string{"", ".", ".."} {
		got := sanitizeName(in)
		if got != "config-"+sha8(in) {
			t.Fatalf("sanitizeName(%q) = %q, want config digest", in, got)
		}
	}
}

// sha8 returns the first 8 hex bytes of the SHA-256 of s (matches sanitizeName's
// fallback during tests to avoid importing crypto in the test body twice).
func sha8(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
