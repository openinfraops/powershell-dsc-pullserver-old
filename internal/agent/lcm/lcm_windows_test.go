//go:build windows

package lcm

import (
	"context"
	"strings"
	"testing"
)

// fakeRun returns the given stdout and records each script.
func fakeRun(stdout string) (runFunc, *[]string) {
	var scripts []string
	return func(ctx context.Context, ps, script string) ([]byte, error) {
		scripts = append(scripts, script)
		return []byte(stdout), nil
	}, &scripts
}

func TestNeutraliseCapturesAndRestores(t *testing.T) {
	readOut := `{"ConfigurationMode":"ApplyAndMonitor","RefreshMode":"Pull","RefreshIntervalMinutes":30,"ConsistencyIntervalMinutes":15,"RebootNodeIfNeeded":false,"ConfigurationRepositoryWeb":"","ReportServerWeb":"","StatusRetentionTimeInDays":10}`
	fake, scripts := fakeRun(readOut)
	m := &platformManager{ps: "powershell.exe", run: fake}

	// Read
	got, err := m.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got.ConfigurationMode != "ApplyAndMonitor" || got.RefreshMode != "Pull" {
		t.Fatalf("Read = %+v", got)
	}

	// Neutralise: captures prior settings and forces Push/ApplyOnly.
	if err := m.Neutralise(context.Background()); err != nil {
		t.Fatalf("Neutralise: %v", err)
	}
	neutraliseScript := (*scripts)[len(*scripts)-1]
	if !strings.Contains(neutraliseScript, "-RefreshMode Push") {
		t.Fatalf("neutralise script missing RefreshMode Push: %s", neutraliseScript)
	}
	if !strings.Contains(neutraliseScript, "-ConfigurationMode ApplyOnly") {
		t.Fatalf("neutralise script missing ConfigurationMode ApplyOnly: %s", neutraliseScript)
	}

	// Restore reapplies the captured settings.
	if err := m.Restore(context.Background()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	restoreScript := (*scripts)[len(*scripts)-1]
	if !strings.Contains(restoreScript, "-RefreshMode Pull") {
		t.Fatalf("restore script missing RefreshMode Pull: %s", restoreScript)
	}
	if !strings.Contains(restoreScript, "-ConfigurationMode ApplyAndMonitor") {
		t.Fatalf("restore script missing ConfigurationMode ApplyAndMonitor: %s", restoreScript)
	}
}

func TestRestoreWithoutCaptureIsNoop(t *testing.T) {
	fake, scripts := fakeRun(`{}`)
	m := &platformManager{ps: "powershell.exe", run: fake}
	before := len(*scripts)
	if err := m.Restore(context.Background()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if len(*scripts) != before {
		t.Fatalf("Restore should not run PowerShell when nothing was captured")
	}
}
