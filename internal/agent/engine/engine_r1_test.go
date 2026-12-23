package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/paths"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// newTestEngineState builds an engine on a caller-supplied state, so multi-
// configuration scenarios can be set up directly (R1).
func newTestEngineState(t *testing.T, pull *fakePuller, st state.State) (*Engine, *fakeScripter, *fakeState) {
	t.Helper()
	script := &fakeScripter{}
	if st.Configs == nil {
		st.Configs = map[string]state.ConfigState{}
	}
	stState := &fakeState{st: st}
	cfg := config.Default()
	cfg.ServerURL = "https://pull.example.com"
	layout, err := paths.New(filepath.Join(t.TempDir(), "work"), "localhost")
	if err != nil {
		t.Fatalf("paths.New: %v", err)
	}
	e := New("agent-1", cfg, layout, pull, script, &fakeModules{}, stState, nil)
	e.Now = func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
	e.NewJobID = func() string { return testJobID }
	return e, script, stState
}

// actionGet returns a GetDscAction response that wants the named configurations
// applied (Status GetConfiguration, as a fresh/unchanged node receives).
func actionGet(names ...string) *ActionResponse {
	details := make([]ActionDetail, 0, len(names))
	for _, n := range names {
		details = append(details, ActionDetail{ConfigurationName: n, Status: "GetConfiguration"})
	}
	return &ActionResponse{NodeStatus: "Apply", Details: details}
}

// actionOK returns a GetDscAction response that says every named configuration
// is already correct (Status OK).
func actionOK(names ...string) *ActionResponse {
	details := make([]ActionDetail, 0, len(names))
	for _, n := range names {
		details = append(details, ActionDetail{ConfigurationName: n, Status: "OK"})
	}
	return &ActionResponse{NodeStatus: "OK", Details: details}
}

func TestFirstCycleLearnsNamesFromServer(t *testing.T) {
	pull := &fakePuller{
		action:      actionGet("a", "b"),
		mof:         []byte("// mof"),
		mofByConfig: map[string]string{"a": "aa11", "b": "bb22"},
	}
	e, _, stState := newTestEngineState(t, pull, state.State{
		Enrolled: true,
		AgentID:  "agent-1",
		Configs:  map[string]state.ConfigState{},
	})
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(stState.st.ConfigNames) != 2 || stState.st.ConfigNames[0] != "a" || stState.st.ConfigNames[1] != "b" {
		t.Fatalf("config names = %v, want [a b]", stState.st.ConfigNames)
	}
	if stState.st.Configs["a"].Checksum != "aa11" {
		t.Fatalf("config a checksum = %q, want aa11", stState.st.Configs["a"].Checksum)
	}
	if stState.st.Configs["b"].Checksum != "bb22" {
		t.Fatalf("config b checksum = %q, want bb22", stState.st.Configs["b"].Checksum)
	}
	if stState.st.Configs["a"].Checksum == stState.st.Configs["b"].Checksum {
		t.Fatalf("the two configurations must have different checksums")
	}
	if stState.st.LastRun.Result != state.ResultOK {
		t.Fatalf("last run result = %q, want ok", stState.st.LastRun.Result)
	}
}

func TestSecondCycleSendsPerConfigChecksums(t *testing.T) {
	pull := &fakePuller{
		actionQueue: []*ActionResponse{actionGet("a", "b"), actionOK("a", "b")},
		mof:         []byte("// mof"),
		mofByConfig: map[string]string{"a": "aa11", "b": "bb22"},
	}
	e, _, _ := newTestEngineState(t, pull, state.State{
		Enrolled: true,
		AgentID:  "agent-1",
		Configs:  map[string]state.ConfigState{},
	})
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run#1: %v", err)
	}
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run#2: %v", err)
	}
	// The second cycle's GetDscAction must carry one entry per bound config with
	// that config's own checksum.
	if len(pull.sentStatuses) != 2 {
		t.Fatalf("sent statuses = %+v, want 2 entries", pull.sentStatuses)
	}
	if pull.sentStatuses[0].ConfigurationName != "a" || pull.sentStatuses[0].Checksum != "aa11" {
		t.Fatalf("status[0] = %+v, want {a aa11}", pull.sentStatuses[0])
	}
	if pull.sentStatuses[1].ConfigurationName != "b" || pull.sentStatuses[1].Checksum != "bb22" {
		t.Fatalf("status[1] = %+v, want {b bb22}", pull.sentStatuses[1])
	}
	for _, s := range pull.sentStatuses {
		if s.ChecksumAlgorithm != "SHA-256" {
			t.Fatalf("checksum algorithm = %q, want SHA-256", s.ChecksumAlgorithm)
		}
	}
}

func TestSecondCycleNoDownloadWhenServerSaysOK(t *testing.T) {
	pull := &fakePuller{
		actionQueue: []*ActionResponse{actionGet("a", "b"), actionOK("a", "b")},
		mof:         []byte("// mof"),
		mofByConfig: map[string]string{"a": "aa11", "b": "bb22"},
	}
	e, script, _ := newTestEngineState(t, pull, state.State{
		Enrolled: true,
		AgentID:  "agent-1",
		Configs:  map[string]state.ConfigState{},
	})
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run#1: %v", err)
	}
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run#2: %v", err)
	}
	// Only the first cycle downloads/applies both configs; the second says OK.
	if pull.contentCalls != 2 {
		t.Fatalf("content calls = %d, want 2 (no re-download on OK)", pull.contentCalls)
	}
	if script.applyCount != 2 {
		t.Fatalf("apply count = %d, want 2", script.applyCount)
	}
}

func TestServerChangesOneConfig(t *testing.T) {
	pull := &fakePuller{
		actionQueue: []*ActionResponse{actionGet("a", "b"), {
			NodeStatus: "Apply",
			Details:    []ActionDetail{{ConfigurationName: "a", Status: "OK"}, {ConfigurationName: "b", Status: "GetConfiguration"}},
		}},
		mof:         []byte("// mof"),
		mofByConfig: map[string]string{"a": "aa11", "b": "bb22"},
	}
	e, _, stState := newTestEngineState(t, pull, state.State{
		Enrolled: true,
		AgentID:  "agent-1",
		Configs:  map[string]state.ConfigState{},
	})
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run#1: %v", err)
	}
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run#2: %v", err)
	}
	// Only b is downloaded again; a's applied checksum is untouched.
	if pull.contentCalls != 3 {
		t.Fatalf("content calls = %d, want 3 (a,b first cycle + b second)", pull.contentCalls)
	}
	if stState.st.Configs["a"].Checksum != "aa11" {
		t.Fatalf("config a checksum changed to %q, want aa11", stState.st.Configs["a"].Checksum)
	}
	if stState.st.Configs["b"].Checksum != "bb22" {
		t.Fatalf("config b checksum = %q, want bb22", stState.st.Configs["b"].Checksum)
	}
}

func TestFailureOfOneConfigKeepsOther(t *testing.T) {
	pull := &fakePuller{
		action:      actionGet("a", "b"),
		mof:         []byte("// mof"),
		mofByConfig: map[string]string{"a": "aa11", "b": "bb22"},
	}
	e, script, stState := newTestEngineState(t, pull, state.State{
		Enrolled:    true,
		AgentID:     "agent-1",
		ConfigNames: []string{"a", "b"},
		Configs: map[string]state.ConfigState{
			"a": {Checksum: "cc33"},
			"b": {Checksum: "dd44"},
		},
	})
	// The first apply (config a) fails; the second (config b) succeeds.
	script.applyErrs = []error{errors.New("apply a failed"), nil}

	if err := e.Run(context.Background()); err == nil {
		t.Fatalf("Run must fail when a configuration failed to apply")
	}
	// a keeps its old applied checksum and records the failed one; b is updated.
	if stState.st.Configs["a"].Checksum != "cc33" {
		t.Fatalf("config a checksum = %q, want old cc33", stState.st.Configs["a"].Checksum)
	}
	if stState.st.Configs["a"].LastFailedChecksum != "aa11" {
		t.Fatalf("config a last-failed checksum = %q, want aa11", stState.st.Configs["a"].LastFailedChecksum)
	}
	if stState.st.Configs["a"].LastError == "" {
		t.Fatalf("config a must record a last error")
	}
	if stState.st.Configs["b"].Checksum != "bb22" {
		t.Fatalf("config b checksum = %q, want bb22", stState.st.Configs["b"].Checksum)
	}
	if stState.st.LastRun.Result != state.ResultFailed {
		t.Fatalf("last run result = %q, want failed", stState.st.LastRun.Result)
	}
	if pull.report == nil || pull.report.Status != "Failure" {
		t.Fatalf("report must be Failure, got %+v", pull.report)
	}
}

func TestServerDropsAConfig(t *testing.T) {
	pull := &fakePuller{
		actionQueue: []*ActionResponse{actionGet("a", "b"), actionGet("a")},
		mof:         []byte("// mof"),
		mofByConfig: map[string]string{"a": "aa11", "b": "bb22"},
	}
	e, _, stState := newTestEngineState(t, pull, state.State{
		Enrolled: true,
		AgentID:  "agent-1",
		Configs:  map[string]state.ConfigState{},
	})
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run#1: %v", err)
	}
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("Run#2: %v", err)
	}
	if len(stState.st.ConfigNames) != 1 || stState.st.ConfigNames[0] != "a" {
		t.Fatalf("config names = %v, want [a]", stState.st.ConfigNames)
	}
	if _, ok := stState.st.Configs["b"]; ok {
		t.Fatalf("config b must be dropped from Configs when the server stops listing it")
	}
	if stState.st.Configs["a"].Checksum != "aa11" {
		t.Fatalf("config a checksum = %q, want aa11", stState.st.Configs["a"].Checksum)
	}
}

func TestInvalidConfigNameFromServerChangesNothing(t *testing.T) {
	pull := &fakePuller{
		action: &ActionResponse{
			NodeStatus: "Apply",
			Details:    []ActionDetail{{ConfigurationName: "CON", Status: "GetConfiguration"}},
		},
		mof: []byte("// mof"),
	}
	e, _, stState := newTestEngineState(t, pull, state.State{
		Enrolled:    true,
		AgentID:     "agent-1",
		ConfigNames: []string{"x"},
		Configs:     map[string]state.ConfigState{"x": {Checksum: "aa11"}},
	})
	if err := e.Run(context.Background()); err == nil {
		t.Fatalf("Run must fail on an invalid configuration name from the server")
	}
	if pull.contentCalls != 0 {
		t.Fatalf("ConfigurationContent must never be called for an invalid name")
	}
	if len(stState.st.ConfigNames) != 1 || stState.st.ConfigNames[0] != "x" {
		t.Fatalf("config names changed to %v, want [x]", stState.st.ConfigNames)
	}
	if stState.st.Configs["x"].Checksum != "aa11" {
		t.Fatalf("config x checksum changed to %q", stState.st.Configs["x"].Checksum)
	}
}

func TestReapplyCurrentRemovesEveryRunDir(t *testing.T) {
	pull := &fakePuller{action: &ActionResponse{NodeStatus: "OK"}}
	e, script, _ := newTestEngineState(t, pull, state.State{
		Enrolled:    true,
		AgentID:     "agent-1",
		ConfigNames: []string{"a", "b"},
		Configs: map[string]state.ConfigState{
			"a": {Checksum: "aa11"},
			"b": {Checksum: "bb22"},
		},
	})
	e.Config.Policy.ConfigurationMode = "ApplyAndAutoCorrect"
	script.testResult = TestResult{InDesiredState: false}

	// Place the stored MOFs so the drift path can copy them (each under its own
	// checksum so the layout paths resolve).
	if _, err := writeMOFFilePath(t, e, "a", "aa11", []byte("// mof a")); err != nil {
		t.Fatalf("write mof a: %v", err)
	}
	if _, err := writeMOFFilePath(t, e, "b", "bb22", []byte("// mof b")); err != nil {
		t.Fatalf("write mof b: %v", err)
	}
	if err := e.RunConsistency(context.Background()); err != nil {
		t.Fatalf("RunConsistency: %v", err)
	}

	runParent := filepath.Join(e.Work.Root(), "run")
	entries, err := os.ReadDir(runParent)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatalf("read run dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("run directories leaked: %v", entries)
	}
}
