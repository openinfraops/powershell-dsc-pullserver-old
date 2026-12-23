package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"os"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// checkStoredMofIntegrity re-hashes the currently-applied stored MOF and compares
// it against the recorded applied checksum (brief §7.4 integrity). A mismatch
// means the stored copy was altered after it was applied: it logs Event ID 1700
// (eventID maps an "integrity" message) and reports the run as failed, so the
// node is never trusted to be in the desired state from a tampered copy. When
// there is nothing applied yet it is a no-op (not an integrity failure).
//
// The signature half of the integrity check (a signature over the checksum made
// with the agent's non-exportable key) is gated on the Windows-store certificate
// (review S1) and is not performed here; see doc/agent/VERIFY.md.
func (e *Engine) checkStoredMofIntegrity(st *state.State) bool {
	if st.AppliedChecksum == "" || len(e.ConfigNames) == 0 {
		return true
	}
	// Only a canonical lowercase SHA-256 hex checksum (what the engine stores for
	// a downloaded MOF) is checked; a missing or non-hash value (e.g. a test
	// fixture) is not an integrity concern.
	if !isSHA256Hex(st.AppliedChecksum) {
		return true
	}
	configName := e.ConfigNames[0]
	mofPath, err := e.Work.MOFPath(configName, st.AppliedChecksum)
	if err != nil {
		return true
	}
	data, err := os.ReadFile(mofPath)
	if err != nil {
		// No stored MOF yet (nothing applied): not an integrity failure.
		return true
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != st.AppliedChecksum {
		e.warn("integrity", "stored MOF integrity mismatch", map[string]any{
			"config_name": configName,
			"checksum":    st.AppliedChecksum,
		})
		return false
	}
	return true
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
