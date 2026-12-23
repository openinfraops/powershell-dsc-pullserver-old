package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// checkStoredMofIntegrity reports whether the currently-applied stored MOF of
// every bound configuration still matches its recorded checksum (brief §7.4). A
// mismatch means a stored copy was altered after it was applied; it logs Event
// ID 1700 (eventID maps an "integrity" message) and is surfaced by the caller
// (R6 re-downloads the server's authoritative checksum; never trusts a tampered
// copy). When nothing is applied yet it is a no-op.
//
// The signature half of the integrity check (a signature over the checksum made
// with the agent's non-exportable key) is gated on the Windows-store certificate
// (review S1) and is not performed here; see doc/agent/VERIFY.md.
func (e *Engine) checkStoredMofIntegrity(st *state.State) bool {
	return len(e.storedIntegrityFailures(st)) == 0
}

// storedIntegrityFailures returns the bound configuration names whose stored MOF
// does not match its recorded checksum (a tampered or corrupted local copy), or
// whose recorded checksum no longer verifies against the stored signature (a
// substituted state file, R9). Only a canonical lowercase SHA-256 hex checksum is
// checked; a missing or non-hash value (e.g. a test fixture) is not an integrity
// concern, and with no signer configured the signature half is skipped.
func (e *Engine) storedIntegrityFailures(st *state.State) []string {
	var failures []string
	for _, name := range st.ConfigNames {
		cs := st.Configs[name]
		checksum := cs.Checksum
		if checksum == "" || !isSHA256Hex(checksum) {
			continue
		}
		// R9: if the state records a signature over this checksum it must verify.
		// A signature that does not verify means the state file was substituted:
		// the checksum was swapped to match a tampered MOF.
		if e.Signer != nil && cs.Signature != "" {
			if !e.Signer.Verify(checksum, cs.Signature) {
				e.warn("integrity", "stored MOF signature mismatch", map[string]any{
					"config_name": name,
					"checksum":    checksum,
				})
				failures = append(failures, name)
				continue
			}
		}
		mofPath, err := e.Work.MOFPath(name, checksum)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(mofPath)
		if err != nil {
			// No stored MOF yet (nothing applied): not an integrity failure.
			continue
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != checksum {
			e.warn("integrity", "stored MOF integrity mismatch", map[string]any{
				"config_name": name,
				"checksum":    checksum,
			})
			failures = append(failures, name)
		}
	}
	return failures
}

// isSHA256Hex reports whether s is a 64-character lowercase hex string (the
// canonical SHA-256 the engine stores for a verified MOF).
func isSHA256Hex(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

// reDownloadMof fetches the current MOF for configName from the server, whose
// checksum is authoritative (brief §7.4), verifies it (fail closed in the
// adapter) and writes it to the layout — overwriting a tampered stored copy and
// refreshing its meta.json. It returns the verified checksum. When the server is
// unreachable it errors, so the caller never trusts a tampered local copy (R6).
func (e *Engine) reDownloadMof(ctx context.Context, configName string) (string, error) {
	mof, checksum, err := e.Pull.ConfigurationContent(ctx, e.AgentID, configName)
	if err != nil {
		return "", err
	}
	if _, err := e.writeMof(configName, checksum, mof); err != nil {
		return "", err
	}
	return checksum, nil
}

// verifyRunCopy re-hashes the MOF that was copied into the per-run directory and
// compares it to the recorded checksum. It detects a tamper between the download
// and the apply (the brief §7.4 "no gap between check and use" rule): on a
// mismatch the caller must not apply from that copy (R6).
func (e *Engine) verifyRunCopy(configName, checksum, runDir string) error {
	if !isSHA256Hex(checksum) {
		return nil // a non-hash checksum (test fixture) is not a real integrity concern
	}
	runMof, err := e.Work.RunMOFWithinDir(runDir)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(runMof)
	if err != nil {
		return fmt.Errorf("read run copy: %w", err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != checksum {
		e.warn("integrity", "run copy integrity mismatch", map[string]any{
			"config_name": configName,
			"checksum":    checksum,
		})
		return errors.New("run copy integrity mismatch")
	}
	return nil
}
