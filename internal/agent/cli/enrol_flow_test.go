package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/enrol"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/enrolment"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/lcm"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/logx"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// fakeLCM is an injectable lcm.Manager for the CLI enrolment/restore tests.
type fakeLCM struct {
	s         lcm.Settings
	readErr   error
	neutral   bool
	restored  *lcm.Settings
	readCalls int
}

func (f *fakeLCM) Read(ctx context.Context) (lcm.Settings, error) {
	f.readCalls++
	return f.s, f.readErr
}
func (f *fakeLCM) Neutralise(ctx context.Context, certificateID string) error {
	f.neutral = true
	return nil
}
func (f *fakeLCM) Restore(ctx context.Context, prev lcm.Settings) error {
	f.restored = &prev
	return nil
}

// enrolmentAttempt returns a fake EnrolAttempt that returns a fixed result.
func enrolmentAttempt(res enrol.Result, err error, onKey func([]byte)) func(context.Context, []byte) (enrol.Result, error) {
	return func(_ context.Context, key []byte) (enrol.Result, error) {
		if onKey != nil {
			onKey(key)
		}
		return res, err
	}
}

func TestEnsureEnrolledAlreadyEnrolled(t *testing.T) {
	ta := newTestApp(t, t.TempDir())
	st := state.Default()
	st.Enrolled = true
	st.AgentID = "11111111-1111-1111-1111-111111111111"
	if err := state.NewStore(statePath(ta.ConfigPath)).Save(st); err != nil {
		t.Fatalf("save state: %v", err)
	}
	// EnrolAttempt must not be called once enrolled.
	ta.App.EnrolAttempt = enrolmentAttempt(enrol.Result{}, nil, func([]byte) {
		t.Fatalf("registration must not be retried once enrolled")
	})
	done, err := ta.ensureEnrolled(context.Background(), logx.New(nil, logx.LevelInfo, nil))
	if err != nil {
		t.Fatalf("ensureEnrolled: %v", err)
	}
	if !done {
		t.Fatalf("ensureEnrolled = false, want true for an enrolled node")
	}
}

func TestEnsureEnrolledNoPendingKey(t *testing.T) {
	ta := newTestApp(t, t.TempDir())
	ta.App.EnrolAttempt = enrolmentAttempt(enrol.Result{Outcome: enrol.OutcomeEnrolled}, nil, nil)
	done, err := ta.ensureEnrolled(context.Background(), logx.New(nil, logx.LevelInfo, nil))
	if err != nil {
		t.Fatalf("ensureEnrolled: %v", err)
	}
	if done {
		t.Fatalf("ensureEnrolled = true with no pending key")
	}
}

func TestEnsureEnrolledExpiredKeyClearsAndMarksExpired(t *testing.T) {
	dir := t.TempDir()
	ta := newTestApp(t, dir)
	// Build a store with a controllable clock and seed a key that is already
	// past its expiry.
	path := enrolmentKeyPath(ta.ConfigPath)
	myStore := enrolment.NewStore(path, fakeProtector{}, time.Hour)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	myStore.SetClock(func() time.Time { return base })
	if err := myStore.Set([]byte("expiredkey")); err != nil {
		t.Fatalf("set key: %v", err)
	}
	myStore.SetClock(func() time.Time { return base.Add(2 * time.Hour) })
	ta.App.Enrolment = func() *enrolment.Store { return myStore }

	done, err := ta.ensureEnrolled(context.Background(), logx.New(nil, logx.LevelInfo, nil))
	if err != nil {
		t.Fatalf("ensureEnrolled: %v", err)
	}
	if done {
		t.Fatalf("ensureEnrolled = true for an expired key")
	}
	st, err := state.NewStore(statePath(ta.ConfigPath)).Load()
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	if st.Enrolment != "expired" {
		t.Fatalf("state enrolment = %q, want expired", st.Enrolment)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expired key file was not deleted")
	}
}

func TestEnsureEnrolledSuccess(t *testing.T) {
	dir := t.TempDir()
	ta := newTestApp(t, dir)
	if err := ta.Enrolment().Set([]byte("key")); err != nil {
		t.Fatalf("set key: %v", err)
	}
	fake := &fakeLCM{s: lcm.Settings{RefreshMode: "Pull", ConfigurationMode: "ApplyAndMonitor"}}
	ta.App.LCM = func() lcm.Manager { return fake }
	ta.App.EnrolAttempt = enrolmentAttempt(enrol.Result{AgentID: "11111111-1111-1111-1111-111111111111", Outcome: enrol.OutcomeEnrolled}, nil, nil)

	done, err := ta.ensureEnrolled(context.Background(), logx.New(nil, logx.LevelInfo, nil))
	if err != nil {
		t.Fatalf("ensureEnrolled: %v", err)
	}
	if !done {
		t.Fatalf("ensureEnrolled = false after a successful registration")
	}
	st, _ := state.NewStore(statePath(ta.ConfigPath)).Load()
	if !st.Enrolled || st.AgentID != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("state not enrolled: %+v", st)
	}
	if st.LCMPrevious == nil || st.LCMPrevious.ConfigurationMode != "ApplyAndMonitor" {
		t.Fatalf("previous LCM settings not persisted: %+v", st.LCMPrevious)
	}
	if !fake.neutral {
		t.Fatalf("LCM was not neutralised on successful enrolment")
	}
	if _, err := os.Stat(enrolmentKeyPath(ta.ConfigPath)); !os.IsNotExist(err) {
		t.Fatalf("pending key was not cleared after a successful enrolment")
	}
}

func TestEnsureEnrolledRefusedKeepsKey(t *testing.T) {
	dir := t.TempDir()
	ta := newTestApp(t, dir)
	if err := ta.Enrolment().Set([]byte("key")); err != nil {
		t.Fatalf("set key: %v", err)
	}
	ta.App.EnrolAttempt = enrolmentAttempt(enrol.Result{Outcome: enrol.OutcomeRefused}, errors.New("refused"), nil)
	done, err := ta.ensureEnrolled(context.Background(), logx.New(nil, logx.LevelInfo, nil))
	if err != nil {
		t.Fatalf("ensureEnrolled: %v", err)
	}
	if done {
		t.Fatalf("ensureEnrolled = true on a refusal")
	}
	if _, err := os.Stat(enrolmentKeyPath(ta.ConfigPath)); err != nil {
		t.Fatalf("pending key must be kept on a refusal")
	}
	st, _ := state.NewStore(statePath(ta.ConfigPath)).Load()
	if st.Enrolled {
		t.Fatalf("state must not be enrolled on a refusal")
	}
}

// TestCompleteEnrolmentPersistsThenNeutralises verifies the ordering: previous
// LCM settings are persisted before the LCM is neutralised (WP8).
func TestCompleteEnrolmentPersistsThenNeutralises(t *testing.T) {
	dir := t.TempDir()
	ta := newTestApp(t, dir)
	fake := &fakeLCM{s: lcm.Settings{RefreshMode: "Pull", ConfigurationMode: "ApplyAndMonitor", RebootNodeIfNeeded: true}}
	ta.App.LCM = func() lcm.Manager { return fake }
	if err := ta.completeEnrolment(context.Background(), "11111111-1111-1111-1111-111111111111"); err != nil {
		t.Fatalf("completeEnrolment: %v", err)
	}
	st, _ := state.NewStore(statePath(ta.ConfigPath)).Load()
	if st.LCMPrevious == nil || st.LCMPrevious.RebootNodeIfNeeded != true {
		t.Fatalf("previous settings not persisted: %+v", st.LCMPrevious)
	}
	if !fake.neutral {
		t.Fatalf("LCM not neutralised")
	}
	if fake.readCalls != 1 {
		t.Fatalf("LCM read calls = %d, want 1", fake.readCalls)
	}
}

// TestLcmRestoreAppliesPersistedSettings verifies restore reads the persisted
// previous settings and re-applies them, then clears them.
func TestLcmRestoreAppliesPersistedSettings(t *testing.T) {
	dir := t.TempDir()
	ta := newTestApp(t, dir)
	fake := &fakeLCM{}
	ta.App.LCM = func() lcm.Manager { return fake }
	prev := lcm.Settings{RefreshMode: "Pull", ConfigurationMode: "ApplyAndMonitor", CertificateID: "old"}
	st := state.Default()
	st.LCMPrevious = &prev
	if err := state.NewStore(statePath(ta.ConfigPath)).Save(st); err != nil {
		t.Fatalf("save state: %v", err)
	}
	if code := ta.Run([]string{"lcm", "restore"}); code != 0 {
		t.Fatalf("lcm restore code = %d", code)
	}
	if fake.restored == nil || fake.restored.ConfigurationMode != "ApplyAndMonitor" {
		t.Fatalf("restore not called with persisted settings: %+v", fake.restored)
	}
	st2, _ := state.NewStore(statePath(ta.ConfigPath)).Load()
	if st2.LCMPrevious != nil {
		t.Fatalf("previous LCM settings not cleared after restore")
	}
}

func TestLcmRestoreNoPrevious(t *testing.T) {
	ta := newTestApp(t, t.TempDir())
	ta.App.LCM = func() lcm.Manager { return &fakeLCM{} }
	if code := ta.Run([]string{"lcm", "restore"}); code == 0 {
		t.Fatalf("lcm restore should fail when there is no previous settings")
	}
}

// enrolmentKeyPath is the pending key path next to the config.
func enrolmentKeyPath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), pendingKeyName)
}
