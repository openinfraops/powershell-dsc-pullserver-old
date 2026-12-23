// Package agent_e2e holds end-to-end tests that mount the real server handlers
// in memory (SQLite) and exercise the agent's MS-DSCPM client against them.
// This package (and only this one) may import both agent and server packages.
//
// seed.go holds the shared seeding helpers: it inserts the agents /
// agent_configurations / configuration_model / modules rows the server handlers
// read, and builds the MetaData StatusData entry the server uses to mark a
// configuration applied (sendreport.go reads the top-level "MetaData" key).
package agent_e2e

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"testing"
)

// mustExecDB runs one SQL statement against the migrated DB and fails the test
// on error.
func mustExecDB(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

// seedAgent inserts an agents row that is (optionally) bound to configName via
// agent_configurations. certificate_notafter is populated so the server's
// best-effort certificate-rotation decision (certificate_rotation.go) does not
// log a NULL-scan error for a directly-seeded node.
func seedAgent(t *testing.T, db *sql.DB, agentID, nodeName, state, configName string) {
	t.Helper()
	mustExecDB(t, db, `INSERT INTO agents (agent_id, node_name, state, certificate_notafter) VALUES (?, ?, ?, ?)`, agentID, nodeName, state, "2099-01-01T00:00:00Z")
	if configName != "" {
		mustExecDB(t, db, `INSERT INTO agent_configurations (agent_id, configuration_name) VALUES (?, ?)`, agentID, configName)
	}
}

// seedConfig inserts a configuration_model row and returns the lowercase hex
// SHA-256 of the MOF (the canonical checksum the agent stores).
func seedConfig(t *testing.T, db *sql.DB, name string, mof []byte) string {
	t.Helper()
	mustExecDB(t, db, `INSERT INTO configuration_model (name, uploaded_by, mof_file) VALUES (?, 'e2e', ?)`, name, mof)
	sum := sha256.Sum256(mof)
	return hex.EncodeToString(sum[:])
}

// seedModule inserts a modules row with the given checksum.
func seedModule(t *testing.T, db *sql.DB, name, version, checksum string, zip []byte) {
	t.Helper()
	mustExecDB(t, db, `INSERT INTO modules (name, version, checksum, zip_blob) VALUES (?, ?, ?, ?)`, name, version, checksum, zip)
}

// metaDataEntry builds the StatusData JSON blob the DSC LCM produces for a
// MOF-bearing status entry. It carries a top-level "MetaData" key (which
// sendreport.go reads to set mofApplied) and the "CurrentChecksum" the server
// records as the applied checksum (store.ReportChecksum).
func metaDataEntry(configName, checksum string) string {
	m := map[string]any{
		"MetaData": map[string]any{
			"ConfigurationName": configName,
			"ConfigurationId":   "00000000-0000-0000-0000-000000000000",
			"Checksum":          checksum,
			"ModuleName":        "",
			"ModuleVersion":     "0.0.0.0",
			"ResourceId":        "[x]main",
		},
		"CurrentChecksum":         checksum,
		"ResourcesInDesiredState": []any{},
		"RebootRequested":         false,
	}
	b, _ := json.Marshal(m)
	return string(b)
}
