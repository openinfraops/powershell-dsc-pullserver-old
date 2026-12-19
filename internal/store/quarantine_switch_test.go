package db

import (
	"database/sql"
	"testing"
)

// TestQuarantineEnabled_ClosedDB_ReturnsError verifies that quarantineEnabled
// surfaces a real runtime error (a closed connection) rather than silently
// reporting "off": callers that gate serving on it can fail closed.
func TestQuarantineEnabled_ClosedDB_ReturnsError(t *testing.T) {
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	// Establish a live connection and then close it so the next query fails.
	if _, err := database.Exec(`CREATE TABLE t (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := quarantineEnabled(database); err == nil {
		t.Fatalf("expected an error on a closed DB, got nil")
	}
}

// TestQuarantineEnabled_MissingSettingsTable_Off verifies that a legacy database
// with no dsc_settings table reads the switch as OFF (feature not provisioned),
// not as a hard error.
func TestQuarantineEnabled_MissingSettingsTable_Off(t *testing.T) {
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	on, err := quarantineEnabled(database)
	if err != nil {
		t.Fatalf("expected nil error for missing settings table, got %v", err)
	}
	if on {
		t.Fatalf("expected quarantine OFF when the dsc_settings table is missing")
	}
}

// TestResolveAgentMembership_SwitchOn_Quarantined verifies that, with the F2
// switch ON, a tagless node with no forced assignment and no matching rule is
// quarantined (never served).
func TestResolveAgentMembership_SwitchOn_Quarantined(t *testing.T) {
	database := setupRolloutDB(t)
	// setupRolloutDB runs EnsureDscSettingsSchema with no agents, so the switch
	// defaults ON (fresh install secure default).
	if _, err := database.Exec(`INSERT INTO agents (agent_id, node_name, deleted_at) VALUES ('a1', 'NODE', NULL)`); err != nil {
		t.Fatal(err)
	}
	_, q, err := resolveAgentMembership(database, "a1")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if !q {
		t.Fatalf("expected a tagless node to be quarantined when the switch is ON")
	}
}

// TestResolveAgentMembership_SwitchOff_Orphan verifies that, with the F2 switch
// OFF, a tagless node is NOT quarantined: it is treated as an Orphan (served
// last), exactly as before 2.0.0.
func TestResolveAgentMembership_SwitchOff_Orphan(t *testing.T) {
	database := setupRolloutDB(t)
	if _, err := database.Exec(`UPDATE dsc_settings SET quarantine_enabled = 0 WHERE id = 1`); err != nil {
		t.Fatalf("set switch off: %v", err)
	}
	if _, err := database.Exec(`INSERT INTO agents (agent_id, node_name, deleted_at) VALUES ('a1', 'NODE', NULL)`); err != nil {
		t.Fatal(err)
	}
	_, q, err := resolveAgentMembership(database, "a1")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if q {
		t.Fatalf("expected a tagless node NOT to be quarantined when the switch is OFF")
	}
}

// TestEnsureDscSettingsSchema_QuarantineDefault_NoAgents verifies that adding the
// quarantine_enabled column to a database with no agents defaults it ON (fresh
// install secure default).
func TestEnsureDscSettingsSchema_QuarantineDefault_NoAgents(t *testing.T) {
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	if _, err := database.Exec(`CREATE TABLE dsc_settings (id INTEGER PRIMARY KEY CHECK (id = 1))`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO dsc_settings (id) VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDscSettingsSchema(database, "sqlite"); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	var v int
	if err := database.QueryRow(`SELECT quarantine_enabled FROM dsc_settings WHERE id = 1`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != 1 {
		t.Fatalf("expected quarantine_enabled=1 (fresh/secure) with no agents, got %d", v)
	}
}

// TestEnsureDscSettingsSchema_QuarantineDefault_AgentsPresent verifies that adding
// the quarantine_enabled column to a database that already holds agents defaults
// it OFF, preserving the pre-2.0.0 behaviour (tagless nodes served as Orphans).
func TestEnsureDscSettingsSchema_QuarantineDefault_AgentsPresent(t *testing.T) {
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	if _, err := database.Exec(`CREATE TABLE agents (agent_id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO agents (agent_id) VALUES ('a1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`CREATE TABLE dsc_settings (id INTEGER PRIMARY KEY CHECK (id = 1))`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO dsc_settings (id) VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDscSettingsSchema(database, "sqlite"); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	var v int
	if err := database.QueryRow(`SELECT quarantine_enabled FROM dsc_settings WHERE id = 1`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != 0 {
		t.Fatalf("expected quarantine_enabled=0 (upgrade with existing agents) got %d", v)
	}
}

// TestCountWouldQuarantineAgents verifies that the helper used by the settings API
// only counts active nodes that would be quarantined when the switch is enabled:
// tagless nodes with no forced assignment / no matching rule. A tagged node that
// resolves to a ring is not counted.
func TestCountWouldQuarantineAgents(t *testing.T) {
	database := setupRolloutDB(t)
	if _, err := database.Exec(`UPDATE dsc_settings SET quarantine_enabled = 0 WHERE id = 1`); err != nil {
		t.Fatalf("set switch off: %v", err)
	}
	if _, err := database.Exec(`INSERT INTO deployment_groups (id, name, position) VALUES (1, 'RingA', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO group_rules (group_id, match_on, tag_key, tag_value, priority, enabled) VALUES (1, 'tag', 'env', 'prod', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	// Tagless agent: would be quarantined.
	if _, err := database.Exec(`INSERT INTO agents (agent_id, node_name, deleted_at) VALUES ('a1', 'NODE', NULL)`); err != nil {
		t.Fatal(err)
	}
	// Tagged agent matching the rule: resolves to ring 1, not quarantined.
	if _, err := database.Exec(`INSERT INTO agents (agent_id, node_name, deleted_at) VALUES ('a2', 'NODE', NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO agent_tags (agent_id, tag_key, tag_value) VALUES ('a2', 'env', 'prod')`); err != nil {
		t.Fatal(err)
	}

	n, err := CountWouldQuarantineAgents(database)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected 1 would-quarantine agent (the tagless one), got %d", n)
	}
}
