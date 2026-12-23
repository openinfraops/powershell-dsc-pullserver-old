package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

func TestCheckStoredMofIntegrityOKWhenMatches(t *testing.T) {
	pull := &fakePuller{action: &ActionResponse{NodeStatus: "OK"}}
	e, _, stState := newTestEngine(t, pull)
	mof := []byte("// mof for the applied config")
	sum := sha256.Sum256(mof)
	checksum := hex.EncodeToString(sum[:])

	dir, _ := e.Work.VersionDir("web", checksum)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := writeMOFFilePath(t, e, "web", checksum, mof); err != nil {
		t.Fatalf("write mof: %v", err)
	}
	stState.st.Configs["web"] = state.ConfigState{Checksum: checksum}
	if !e.checkStoredMofIntegrity(&stState.st) {
		t.Fatalf("integrity check must pass for a matching stored MOF")
	}
}

func TestCheckStoredMofIntegrityFailsOnTamper(t *testing.T) {
	pull := &fakePuller{action: &ActionResponse{NodeStatus: "OK"}}
	e, _, stState := newTestEngine(t, pull)
	mof := []byte("// mof for the applied config")
	sum := sha256.Sum256(mof)
	checksum := hex.EncodeToString(sum[:])

	dir, _ := e.Work.VersionDir("web", checksum)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Tamper: write different bytes than the recorded checksum describes.
	if _, err := writeMOFFilePath(t, e, "web", checksum, []byte("// tampered")); err != nil {
		t.Fatalf("write mof: %v", err)
	}
	stState.st.Configs["web"] = state.ConfigState{Checksum: checksum}
	if e.checkStoredMofIntegrity(&stState.st) {
		t.Fatalf("integrity check must fail when the stored MOF does not match")
	}
}

func TestCheckStoredMofIntegritySkipsNonHashChecksum(t *testing.T) {
	pull := &fakePuller{action: &ActionResponse{NodeStatus: "OK"}}
	e, _, stState := newTestEngine(t, pull)
	// A non-hash checksum (test fixture) is not an integrity concern.
	stState.st.Configs["web"] = state.ConfigState{Checksum: "abcdef"}
	if !e.checkStoredMofIntegrity(&stState.st) {
		t.Fatalf("integrity check must be a no-op for a non-hash checksum")
	}
}

// writeMOFFilePath writes a MOF for configName/checksum using the layout paths.
func writeMOFFilePath(t *testing.T, e *Engine, configName, checksum string, mof []byte) (string, error) {
	t.Helper()
	mofPath, err := e.Work.MOFPath(configName, checksum)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(mofPath), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(mofPath, mof, 0o600); err != nil {
		return "", err
	}
	return mofPath, nil
}

// TestIntegrityMismatchMarksRunFailed exercises the wiring in performRun: a
// tampered stored MOF for a real checksum marks the run failed.
func TestIntegrityMismatchMarksRunFailed(t *testing.T) {
	pull := &fakePuller{action: &ActionResponse{NodeStatus: "OK"}}
	e, _, stState := newTestEngine(t, pull)
	mof := []byte("// mof")
	sum := sha256.Sum256(mof)
	checksum := hex.EncodeToString(sum[:])
	dir, _ := e.Work.VersionDir("web", checksum)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := writeMOFFilePath(t, e, "web", checksum, []byte("// tampered")); err != nil {
		t.Fatalf("write mof: %v", err)
	}
	stState.st.Configs["web"] = state.ConfigState{Checksum: checksum}

	if err := e.Run(context.Background()); err != nil {
		// The refresh may or may not surface an error depending on GetDscAction;
		// the point here is the run is recorded as failed, not that it errors.
		t.Logf("Run returned err: %v", err)
	}
	var st state.State
	st = stState.st
	if st.LastRun.Result != state.ResultFailed {
		t.Fatalf("last run result = %q, want failed", st.LastRun.Result)
	}
	if st.LastRun.ErrorCode != "mof_integrity_failure" {
		t.Fatalf("last run error code = %q", st.LastRun.ErrorCode)
	}
}
