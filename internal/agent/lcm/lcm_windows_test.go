//go:build windows

package lcm

import (
	"context"
	"testing"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/psrun"
)

// fakeScriptRunner records script invocations and returns configured results.
type fakeScriptRunner struct {
	results map[string]psrun.Result
	errs    map[string]error
	calls   []psrun.Script
}

func (f *fakeScriptRunner) Run(ctx context.Context, s psrun.Script) (psrun.Result, error) {
	f.calls = append(f.calls, s)
	if e := f.errs[s.Name]; e != nil {
		return psrun.Result{}, e
	}
	if r, ok := f.results[s.Name]; ok {
		return r, nil
	}
	return psrun.Result{}, nil
}

func (f *fakeScriptRunner) arg(script, flag string) string {
	for _, c := range f.calls {
		if c.Name != script {
			continue
		}
		for i, a := range c.Args {
			if a == flag && i+1 < len(c.Args) {
				return c.Args[i+1]
			}
		}
	}
	return ""
}

func settingsMap() map[string]any {
	return map[string]any{
		"RefreshMode":                "Pull",
		"ConfigurationMode":          "ApplyAndMonitor",
		"RefreshIntervalMinutes":     float64(30),
		"ConsistencyIntervalMinutes": float64(15),
		"RebootNodeIfNeeded":         false,
		"ConfigurationRepositoryWeb": "",
		"ReportServerWeb":            "",
		"StatusRetentionTimeInDays":  float64(10),
	}
}

func TestReadParsesSettings(t *testing.T) {
	val := settingsMap()
	val["AgentId"] = "11111111-1111-1111-1111-111111111111"
	val["LCMVersion"] = "2.0"
	val["CertificateID"] = "ab12cd34"
	fake := &fakeScriptRunner{results: map[string]psrun.Result{getLcmSettingsScript: {Value: val}}}
	m := &platformManager{run: fake}
	got, err := m.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got.AgentId != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("AgentId = %q", got.AgentId)
	}
	if got.ConfigurationMode != "ApplyAndMonitor" || got.RefreshMode != "Pull" {
		t.Fatalf("settings = %+v", got)
	}
	if got.RefreshIntervalMinutes != 30 || got.ConsistencyIntervalMinutes != 15 {
		t.Fatalf("intervals = %d/%d", got.RefreshIntervalMinutes, got.ConsistencyIntervalMinutes)
	}
}

func TestNeutraliseAppliesNeutral(t *testing.T) {
	fake := &fakeScriptRunner{results: map[string]psrun.Result{getLcmSettingsScript: {Value: settingsMap()}}}
	m := &platformManager{run: fake}
	if err := m.Neutralise(context.Background(), "thumb"); err != nil {
		t.Fatalf("Neutralise: %v", err)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("expected read + set script, got %d calls", len(fake.calls))
	}
	if fake.calls[1].Name != setLcmAgentModeScript {
		t.Fatalf("second call = %q, want set-lcm-agent-mode", fake.calls[1].Name)
	}
	if got := fake.arg(setLcmAgentModeScript, "-RefreshMode"); got != "Push" {
		t.Fatalf("-RefreshMode = %q", got)
	}
	if got := fake.arg(setLcmAgentModeScript, "-ConfigurationMode"); got != "ApplyOnly" {
		t.Fatalf("-ConfigurationMode = %q", got)
	}
	if got := fake.arg(setLcmAgentModeScript, "-CertificateID"); got != "thumb" {
		t.Fatalf("-CertificateID = %q", got)
	}
}

func TestNeutraliseIdempotentWhenAlreadyNeutral(t *testing.T) {
	val := map[string]any{"RefreshMode": "Push", "ConfigurationMode": "ApplyOnly", "CertificateID": "thumb"}
	fake := &fakeScriptRunner{results: map[string]psrun.Result{getLcmSettingsScript: {Value: val}}}
	m := &platformManager{run: fake}
	if err := m.Neutralise(context.Background(), "thumb"); err != nil {
		t.Fatalf("Neutralise: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("already-neutral LCM must only be read, got %d calls", len(fake.calls))
	}
}

func TestRestorePassesPreviousSettings(t *testing.T) {
	fake := &fakeScriptRunner{}
	m := &platformManager{run: fake}
	prev := Settings{
		RefreshMode:                "Pull",
		ConfigurationMode:          "ApplyAndMonitor",
		RebootNodeIfNeeded:         false,
		CertificateID:              "cid",
		ConfigurationRepositoryWeb: "repo",
		ReportServerWeb:            "report",
	}
	if err := m.Restore(context.Background(), prev); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0].Name != restoreLcmModeScript {
		t.Fatalf("expected a single restore-lcm-mode call, got %+v", fake.calls)
	}
	if got := fake.arg(restoreLcmModeScript, "-RefreshMode"); got != "Pull" {
		t.Fatalf("-RefreshMode = %q", got)
	}
	if got := fake.arg(restoreLcmModeScript, "-ConfigurationMode"); got != "ApplyAndMonitor" {
		t.Fatalf("-ConfigurationMode = %q", got)
	}
	if got := fake.arg(restoreLcmModeScript, "-ConfigurationRepositoryWeb"); got != "repo" {
		t.Fatalf("-ConfigurationRepositoryWeb = %q", got)
	}
}

// TestNeutraliseIgnoredWhenReadFails ensures a failed read does not run the
// neutralise script (fail closed rather than half-applying).
func TestNeutraliseIgnoredWhenReadFails(t *testing.T) {
	fake := &fakeScriptRunner{errs: map[string]error{getLcmSettingsScript: context.DeadlineExceeded}}
	m := &platformManager{run: fake}
	if err := m.Neutralise(context.Background(), "thumb"); err == nil {
		t.Fatalf("Neutralise should fail when the LCM cannot be read")
	}
	if len(fake.calls) != 1 {
		t.Fatalf("neutralise script must not run after a read failure")
	}
}
