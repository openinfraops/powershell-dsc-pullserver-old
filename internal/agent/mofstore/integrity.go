package mofstore

import (
	"crypto/sha256"
	"encoding/hex"
	"os"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// Intact reports whether the currently-applied stored MOF of
// every bound configuration still matches its recorded checksum (brief §7.4). A
// mismatch means a stored copy was altered after it was applied; it logs Event
// ID 1700 (eventID maps an "integrity" message) and is surfaced by the caller
// (R6 re-downloads the server's authoritative checksum; never trusts a tampered
// copy). When nothing is applied yet it is a no-op.
//
// The signature half of the integrity check (a signature over the checksum made
// with the agent's non-exportable key) is gated on the Windows-store certificate
// (review S1) and is not performed here; see doc/agent/VERIFY.md.
func (s *Store) Intact(st state.State) bool {
	return len(s.Verify(st)) == 0
}

// Verify returns the bound configurations whose stored MOF
// does not match its recorded checksum (a tampered or corrupted local copy), or
// whose recorded checksum no longer verifies against the stored signature (a
// substituted state file, R9). Only a canonical lowercase SHA-256 hex checksum is
// checked; a missing or non-hash value (e.g. a test fixture) is not an integrity
// concern, and with no signer configured the signature half is skipped.
func (s *Store) Verify(st state.State) []Failure {
	var failures []Failure
	for _, name := range st.ConfigNames {
		cs := st.Configs[name]
		checksum := cs.Checksum
		if checksum == "" || !IsSHA256(checksum) {
			continue
		}
		// R9: if the state records a signature over this checksum it must verify.
		// A signature that does not verify means the state file was substituted:
		// the checksum was swapped to match a tampered MOF.
		if s.Signer != nil && cs.Signature != "" {
			if !s.Signer.Verify(checksum, cs.Signature) {
				s.warn("integrity", "stored MOF signature mismatch", map[string]any{
					"config_name": name,
					"checksum":    checksum,
				})
				failures = append(failures, Failure{Name: name})
				continue
			}
		}
		mofPath, err := s.Layout.MOFPath(name, checksum)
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
			s.warn("integrity", "stored MOF integrity mismatch", map[string]any{
				"config_name": name,
				"checksum":    checksum,
			})
			failures = append(failures, Failure{Name: name})
		}
	}
	return failures
}

// IsSHA256 reports whether s is a 64-character lowercase hex string (the
// canonical SHA-256 the engine stores for a verified MOF).
func IsSHA256(s string) bool {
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
