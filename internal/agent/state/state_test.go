package state

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestDefault(t *testing.T) {
	st := Default()
	if st.SchemaVersion != SchemaVersion {
		t.Fatalf("SchemaVersion = %d, want %d", st.SchemaVersion, SchemaVersion)
	}
	if st.Enrolment != "pending" {
		t.Fatalf("Enrolment = %q, want pending", st.Enrolment)
	}
}

func TestLoadMissingReturnsDefault(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "state.json"))
	st, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if st.SchemaVersion != SchemaVersion {
		t.Fatalf("SchemaVersion = %d", st.SchemaVersion)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := NewStore(path)
	want := Default()
	want.Enrolled = true
	want.Enrolment = "enrolled"
	want.AgentID = "550e8400-e29b-41d4-a716-446655440000"
	want.AppliedChecksum = "abc123"
	want.LastRun = RunInfo{Type: RunTypeRefresh, Result: ResultOK, Checksum: "abc123"}
	if err := s.Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !got.Enrolled || got.AgentID != want.AgentID || got.AppliedChecksum != "abc123" {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
	if got.LastRun.Type != RunTypeRefresh || got.LastRun.Result != ResultOK {
		t.Fatalf("last run mismatch: %+v", got.LastRun)
	}
}

func TestUpdatePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := NewStore(path)
	if err := s.Update(func(st *State) error {
		st.Enrolled = true
		st.Enrolment = "enrolled"
		return nil
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !got.Enrolled || got.Enrolment != "enrolled" {
		t.Fatalf("Update not persisted: %+v", got)
	}
}

func TestSaveReplacesExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := NewStore(path)
	_ = s.Save(Default())
	second := Default()
	second.AgentID = "replaced"
	second.Enrolled = true
	if err := s.Save(second); err != nil {
		t.Fatalf("Save#2: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.AgentID != "replaced" {
		t.Fatalf("AgentID = %q, want replaced", got.AgentID)
	}
}

func TestUpdateErrorAbortsSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := NewStore(path)
	if err := s.Update(func(st *State) error {
		return errors.New("boom")
	}); err == nil {
		t.Fatalf("Update with error should not persist")
	}
	if _, err := s.Load(); err != nil {
		// state file should not exist after a failed update
		t.Fatalf("unexpected: %v", err)
	}
}
