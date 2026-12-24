package cli

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/lcm"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

func TestRestoreLCMForUninstallRestoresWhenPreviousRecorded(t *testing.T) {
	dir := t.TempDir()
	app := &App{ConfigPath: dir + "/config.json", Stdout: io.Discard, Stderr: io.Discard}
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

	if err := app.restoreLCMForUninstall(); err != nil {
		t.Fatalf("restoreLCMForUninstall: %v", err)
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

func TestRestoreLCMForUninstallNoOpWhenNothingRecorded(t *testing.T) {
	dir := t.TempDir()
	app := &App{ConfigPath: dir + "/config.json", Stdout: io.Discard, Stderr: io.Discard}
	fake := &fakeLCM{}
	app.LCM = func() lcm.Manager { return fake }

	if err := app.restoreLCMForUninstall(); err != nil {
		t.Fatalf("restoreLCMForUninstall with no previous must be a no-op: %v", err)
	}
	if fake.restored != nil {
		t.Fatalf("Restore should not be called when nothing is recorded: %+v", fake.restored)
	}
}

func TestRestoreLCMForUninstallPropagatesRestoreError(t *testing.T) {
	dir := t.TempDir()
	app := &App{ConfigPath: dir + "/config.json", Stdout: io.Discard, Stderr: io.Discard}
	prev := lcm.Settings{RefreshMode: "Pull"}
	if err := app.stateStore().Update(func(s *state.State) error {
		s.LCMPrevious = &prev
		return nil
	}); err != nil {
		t.Fatalf("update state: %v", err)
	}
	app.LCM = func() lcm.Manager { return &errLCM{} }

	if err := app.restoreLCMForUninstall(); err == nil {
		t.Fatalf("expected an error when restore fails")
	}
}

// errLCM fails Restore to exercise the error path of restoreLCMForUninstall.
type errLCM struct{}

func (e *errLCM) Read(ctx context.Context) (lcm.Settings, error) { return lcm.Settings{}, nil }
func (e *errLCM) Neutralise(ctx context.Context) error           { return nil }
func (e *errLCM) Restore(ctx context.Context, prev lcm.Settings) error {
	return errors.New("restore failed")
}

var _ lcm.Manager = (*errLCM)(nil)
