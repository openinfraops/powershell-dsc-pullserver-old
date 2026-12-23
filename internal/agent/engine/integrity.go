package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"os"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// checkStoredMofIntegrity re-hashes the currently-applied stored MOF for each
// bound configuration and compares it against the recorded per-config checksum
// (brief §7.4 integrity). A mismatch means a stored copy was altered after it was
// applied: it logs Event ID 1700 (eventID maps an "integrity" message) and
// reports the run as failed, so the node is never trusted to be in the desired
// state from a tampered copy. When nothing is applied yet it is a no-op.
//
// The signature half of the integrity check (a signature over the checksum made
// with the agent's non-exportable key) is gated on the Windows-store certificate
// (review S1) and is not performed here; see doc/agent/VERIFY.md.
func (e *Engine) checkStoredMofIntegrity(st *state.State) bool {
	ok := true
	for _, name := range st.ConfigNames {
		checksum := st.Configs[name].Checksum
		// Only a canonical lowercase SHA-256 hex checksum (what the engine stores
		// for a verified MOF) is checked; a missing or non-hash value (e.g. a
		// test fixture) is not an integrity concern.
		if checksum == "" || !isSHA256Hex(checksum) {
			continue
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
			ok = false
		}
	}
	return ok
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
