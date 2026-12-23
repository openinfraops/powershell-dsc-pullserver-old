package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/lcm"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

func TestRestoreLCMBestEffortRestoresWhenPreviousRecorded(t *testing.T) {
	dir := t.TempDir()
	app := &App{ConfigPath: dir + "/config.json"}
	fake := &fakeLCM{}
	app.LCM = func() lcm.Manager { return fake }

	// Persist previous LCM settings.
	prev := lcm.Settings{RefreshMode: "Pull", ConfigurationMode: "ApplyAndMonitor"}
	if err := app.stateStore().Update(func(s *state.State) error {
		s.LCMPrevious = &prev
		return nil
	}); err != nil {
		t.Fatalf("update state: %v", err)
	}

	if err := app.restoreLCMBestEffort(); err != nil {
		t.Fatalf("restoreLCMBestEffort: %v", err)
	}
	if fake.restored == nil || fake.restored.RefreshMode != "Pull" {
		t.Fatalf("Restore not called with the persisted settings: %+v", fake.restored)
	}
	// The recorded previous settings must be cleared after a successful restore.
	st, err := app.stateStore().Load()
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	if st.LCMPrevious != nil {
		t.Fatalf("LCMPrevious not cleared after restore: %+v", st.LCMPrevious)
	}
}

func TestRestoreLCMBestEffortNoOpWhenNothingRecorded(t *testing.T) {
	dir := t.TempDir()
	app := &App{ConfigPath: dir + "/config.json"}
	fake := &fakeLCM{}
	app.LCM = func() lcm.Manager { return fake }

	if err := app.restoreLCMBestEffort(); err != nil {
		t.Fatalf("restoreLCMBestEffort with no previous must be a no-op: %v", err)
	}
	if fake.restored != nil {
		t.Fatalf("Restore should not be called when nothing is recorded: %+v", fake.restored)
	}
}

func TestRestoreLCMBestEffortPropagatesRestoreError(t *testing.T) {
	dir := t.TempDir()
	app := &App{ConfigPath: dir + "/config.json"}
	prev := lcm.Settings{RefreshMode: "Pull"}
	if err := app.stateStore().Update(func(s *state.State) error {
		s.LCMPrevious = &prev
		return nil
	}); err != nil {
		t.Fatalf("update state: %v", err)
	}
	app.LCM = func() lcm.Manager { return &errLCM{} }

	if err := app.restoreLCMBestEffort(); err == nil {
		t.Fatalf("expected an error when restore fails")
	}
}

// errLCM fails Restore to exercise the error path of restoreLCMBestEffort.
type errLCM struct{}

func (e *errLCM) Read(ctx context.Context) (lcm.Settings, error)             { return lcm.Settings{}, nil }
func (e *errLCM) Neutralise(ctx context.Context, certificateID string) error { return nil }
func (e *errLCM) Restore(ctx context.Context, prev lcm.Settings) error {
	return errors.New("restore failed")
}

var _ lcm.Manager = (*errLCM)(nil)
