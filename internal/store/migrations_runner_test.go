package db

import (
	"database/sql"
	"strings"
	"testing"
)

// openTestSQLite opens a single-connection in-memory SQLite database. A
// single connection is required: a connection pool would give each connection
// its own private :memory: database (a modernc/sqlite gotcha).
func openTestSQLite(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open in-memory sqlite: %v", err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestComputeChecksum_Stable(t *testing.T) {
	a := computeChecksum("CREATE TABLE foo (id INTEGER)")
	b := computeChecksum("CREATE TABLE foo (id INTEGER)")
	if a != b {
		t.Fatalf("checksum not stable: %q != %q", a, b)
	}
	if a == computeChecksum("CREATE TABLE bar (id INTEGER)") {
		t.Fatalf("distinct inputs produced the same checksum")
	}
	if len(a) != 64 {
		t.Fatalf("expected a 64-hex SHA-256, got %d chars", len(a))
	}
}

func TestNormalizeDriver(t *testing.T) {
	cases := map[string]string{
		"sqlite":    "sqlite",
		"mssql":     "mssql",
		"sqlserver": "mssql",
		"mysql":     "sqlite",
		"postgres":  "sqlite",
	}
	for in, want := range cases {
		if got := normalizeDriver(in); got != want {
			t.Fatalf("normalizeDriver(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDialect(t *testing.T) {
	if dialect("sqlite") != "sqlite" || dialect("mssql") != "mssql" || dialect("sqlserver") != "mssql" {
		t.Fatalf("dialect mapping wrong")
	}
}

func TestMigrateSet_AppliesAndRecords(t *testing.T) {
	conn := openTestSQLite(t)
	ms := []migrationSQL{
		{Migration: Migration{Version: 1, Name: "t1"}, SQLText: "CREATE TABLE IF NOT EXISTS foo (id INTEGER PRIMARY KEY, name TEXT)"},
	}

	if err := migrateSet(conn, "sqlite", ms); err != nil {
		t.Fatalf("migrateSet: %v", err)
	}

	// The table should exist.
	if _, err := conn.Exec(`INSERT INTO foo (name) VALUES ('a')`); err != nil {
		t.Fatalf("insert after migration failed: %v", err)
	}

	// Exactly one applied row.
	applied, err := appliedMigrations(conn)
	if err != nil {
		t.Fatalf("appliedMigrations: %v", err)
	}
	if len(applied) != 1 {
		t.Fatalf("expected 1 applied migration, got %d", len(applied))
	}
	if _, ok := applied[1]; !ok {
		t.Fatalf("migration version 1 not recorded")
	}
}

// TestMigrate_FreshInstallAppliesBaseline verifies that Migrate on an empty
// database builds the whole schema (including the ensure-only columns) and
// records the baseline migration.
func TestMigrate_FreshInstallAppliesBaseline(t *testing.T) {
	conn := openTestSQLite(t)
	if err := Migrate(conn, "sqlite"); err != nil {
		t.Fatalf("Migrate(fresh): %v", err)
	}
	// The ensure-only column must exist now that the baseline folded it in.
	var one int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='effective_group_id'`).Scan(&one); err != nil {
		t.Fatalf("query agents columns: %v", err)
	}
	if one != 1 {
		t.Fatalf("baseline did not add agents.effective_group_id")
	}
	applied, err := appliedMigrations(conn)
	if err != nil {
		t.Fatalf("appliedMigrations: %v", err)
	}
	if len(applied) != 2 {
		t.Fatalf("expected 2 applied migrations (initial + v2_0_0), got %d", len(applied))
	}
}

// TestMigrate_LegacyDatabaseStampsBaseline verifies that a database created by the
// old schema+ensure code (core tables present, schema_migrations empty) is stamped
// at the baseline version without re-running the guarded ALTER statements (which
// would error on an existing SQLite column).
func TestMigrate_LegacyDatabaseStampsBaseline(t *testing.T) {
	conn := openTestSQLite(t)
	schemaSQL, err := ReadSchemaFile("schema_sqlite.sql")
	if err != nil {
		t.Fatalf("ReadSchemaFile: %v", err)
	}
	if _, err := conn.Exec(string(schemaSQL)); err != nil {
		t.Fatalf("apply legacy schema: %v", err)
	}
	for _, fn := range []func(*sql.DB, string) error{
		EnsureAuditSchema, EnsureSecurityNotificationsSchema, EnsureInfraSchema,
		EnsureAgentSchema, EnsureConfigurationRepoSettingsSchema, EnsureDscSettingsSchema,
		EnsureAPITokenSchema, EnsureRolloutSchema, EnsureSAMLUsersSchema,
		EnsureDriftSchema, EnsureErrorGroupsSchema,
	} {
		if err := fn(conn, "sqlite"); err != nil {
			t.Fatalf("legacy ensure: %v", err)
		}
	}

	if err := Migrate(conn, "sqlite"); err != nil {
		t.Fatalf("Migrate(legacy): %v", err)
	}
	applied, err := appliedMigrations(conn)
	if err != nil {
		t.Fatalf("appliedMigrations: %v", err)
	}
	if len(applied) != 2 {
		t.Fatalf("expected the legacy DB to be stamped at version 1 and then apply v2_0_0, got %d rows", len(applied))
	}
	// The ensure-only column must still be present (the baseline was not re-run).
	var one int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='effective_group_id'`).Scan(&one); err != nil {
		t.Fatalf("query agents columns: %v", err)
	}
	if one != 1 {
		t.Fatalf("legacy DB lost the ensure-only column")
	}
}

func TestMigrateSet_IdempotentRerun(t *testing.T) {
	conn := openTestSQLite(t)
	ms := []migrationSQL{
		{Migration: Migration{Version: 1, Name: "t1"}, SQLText: "CREATE TABLE IF NOT EXISTS foo (id INTEGER PRIMARY KEY, name TEXT)"},
	}
	if err := migrateSet(conn, "sqlite", ms); err != nil {
		t.Fatalf("first run: %v", err)
	}
	// Second run with identical content must be a no-op, not an error.
	if err := migrateSet(conn, "sqlite", ms); err != nil {
		t.Fatalf("second run should be a no-op, got: %v", err)
	}
}

func TestMigrateSet_RefusesModifiedMigration(t *testing.T) {
	conn := openTestSQLite(t)
	if err := migrateSet(conn, "sqlite", []migrationSQL{
		{Migration: Migration{Version: 1, Name: "t1"}, SQLText: "CREATE TABLE foo (id INTEGER PRIMARY KEY)"},
	}); err != nil {
		t.Fatalf("first run: %v", err)
	}
	// Same version but different SQL text = a modified migration.
	err := migrateSet(conn, "sqlite", []migrationSQL{
		{Migration: Migration{Version: 1, Name: "t1"}, SQLText: "CREATE TABLE foo (id INTEGER PRIMARY KEY, other TEXT)"},
	})
	if err == nil {
		t.Fatalf("expected a refusal for a modified migration")
	}
	if !strings.Contains(err.Error(), "modified after being applied") {
		t.Fatalf("wrong error text: %v", err)
	}
}

func TestMigrateSet_RefusesNewerDatabase(t *testing.T) {
	conn := openTestSQLite(t)
	// Create the bookkeeping table and stamp a version this binary does not know.
	if err := ensureMigrationsTable(conn, "sqlite"); err != nil {
		t.Fatalf("ensureMigrationsTable: %v", err)
	}
	if _, err := conn.Exec(`INSERT INTO schema_migrations (version, name, checksum, applied_at) VALUES (99, 'future', 'abc', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatalf("seed a future migration: %v", err)
	}
	err := migrateSet(conn, "sqlite", []migrationSQL{
		{Migration: Migration{Version: 1, Name: "t1"}, SQLText: "CREATE TABLE foo (id INTEGER PRIMARY KEY)"},
	})
	if err == nil {
		t.Fatalf("expected a refusal for a database newer than the binary")
	}
	if !strings.Contains(err.Error(), "newer than this binary") {
		t.Fatalf("wrong error text: %v", err)
	}
}

func TestMigrateSet_RollsBackOnFailure(t *testing.T) {
	conn := openTestSQLite(t)
	// The second statement is invalid, so the whole migration must be rolled back
	// (no foo table left behind).
	err := migrateSet(conn, "sqlite", []migrationSQL{
		{Migration: Migration{Version: 1, Name: "t1"}, SQLText: "CREATE TABLE foo (id INTEGER PRIMARY KEY); THIS IS NOT SQL"},
	})
	if err == nil {
		t.Fatalf("expected an error for invalid SQL")
	}
	// A failed migration must not leave a partially-applied schema behind.
	var name string
	row := conn.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='foo'`)
	if scanErr := row.Scan(&name); scanErr == nil {
		t.Fatalf("expected the failed migration to be rolled back, but foo exists")
	}
}

// TestMigrate_SafeUpgradeDefaults verifies the FN3/F12 (and FN1/F2) safe upgrade
// defaults: a fresh install keeps the secure defaults, an upgrade to a database
// that already holds agents falls back to the pre-2.0.0 behaviour.
func TestMigrate_SafeUpgradeDefaults(t *testing.T) {
	// Fresh install: no agents → quarantine on, strict validation.
	fresh := openTestSQLite(t)
	if err := Migrate(fresh, "sqlite"); err != nil {
		t.Fatalf("Migrate(fresh): %v", err)
	}
	if got := dscSettingInt(t, fresh, "quarantine_enabled"); got != 1 {
		t.Fatalf("fresh quarantine_enabled = %d, want 1", got)
	}
	if got := dscSettingStr(t, fresh, "registration_validation_mode"); got != "strict" {
		t.Fatalf("fresh registration_validation_mode = %q, want strict", got)
	}

	// Upgrade: an agent already exists → quarantine off, lax validation.
	legacy := openTestSQLite(t)
	schemaSQL, err := ReadSchemaFile("schema_sqlite.sql")
	if err != nil {
		t.Fatalf("ReadSchemaFile: %v", err)
	}
	if _, err := legacy.Exec(string(schemaSQL)); err != nil {
		t.Fatalf("apply legacy schema: %v", err)
	}
	for _, fn := range []func(*sql.DB, string) error{
		EnsureAuditSchema, EnsureSecurityNotificationsSchema, EnsureInfraSchema,
		EnsureAgentSchema, EnsureConfigurationRepoSettingsSchema, EnsureDscSettingsSchema,
		EnsureAPITokenSchema, EnsureRolloutSchema, EnsureSAMLUsersSchema,
		EnsureDriftSchema, EnsureErrorGroupsSchema,
	} {
		if err := fn(legacy, "sqlite"); err != nil {
			t.Fatalf("legacy ensure: %v", err)
		}
	}
	if _, err := legacy.Exec(`INSERT INTO agents (agent_id, node_name) VALUES ('a1', 'node1')`); err != nil {
		t.Fatalf("insert an agent: %v", err)
	}
	if err := Migrate(legacy, "sqlite"); err != nil {
		t.Fatalf("Migrate(upgrade): %v", err)
	}
	if got := dscSettingInt(t, legacy, "quarantine_enabled"); got != 0 {
		t.Fatalf("upgrade quarantine_enabled = %d, want 0", got)
	}
	if got := dscSettingStr(t, legacy, "registration_validation_mode"); got != "lax" {
		t.Fatalf("upgrade registration_validation_mode = %q, want lax", got)
	}
}

func dscSettingInt(t *testing.T, conn *sql.DB, column string) int {
	t.Helper()
	var v int
	if err := conn.QueryRow(`SELECT ` + column + ` FROM dsc_settings WHERE id = 1`).Scan(&v); err != nil {
		t.Fatalf("read dsc_settings.%s: %v", column, err)
	}
	return v
}

func dscSettingStr(t *testing.T, conn *sql.DB, column string) string {
	t.Helper()
	var v string
	if err := conn.QueryRow(`SELECT ` + column + ` FROM dsc_settings WHERE id = 1`).Scan(&v); err != nil {
		t.Fatalf("read dsc_settings.%s: %v", column, err)
	}
	return v
}

// TestMigrate_SamlMutableNameIDUpgradeDefault verifies the SEC4/F15 upgrade
// default for dsc_settings.saml_allow_mutable_nameid: a fresh install stays 0
// (refuse mutable NameID formats); an upgrade to a database that already holds a
// SAML binding using a mutable format (emailAddress/unspecified/empty) sets it
// to 1 so those accounts keep working; an upgrade with only persistent bindings
// keeps it 0.
func TestMigrate_SamlMutableNameIDUpgradeDefault(t *testing.T) {
	// Fresh install: no SAML users → the escape hatch stays off.
	fresh := openTestSQLite(t)
	if err := Migrate(fresh, "sqlite"); err != nil {
		t.Fatalf("Migrate(fresh): %v", err)
	}
	if got := dscSettingInt(t, fresh, "saml_allow_mutable_nameid"); got != 0 {
		t.Fatalf("fresh saml_allow_mutable_nameid = %d, want 0", got)
	}

	// Upgrade with an e-mail (mutable) binding → column set to 1.
	emailUpgrade := openTestSQLite(t)
	applyLegacySchema(t, emailUpgrade)
	if _, err := emailUpgrade.Exec(`INSERT INTO users (first_name, last_name, email, password_hash, role, source, saml_issuer, saml_subject, saml_subject_format) VALUES ('A','B','a@example.test','x','user','saml','https://idp','bound-1','urn:oasis:names:tc:saml:2.0:nameid-format:emailaddress')`); err != nil {
		t.Fatalf("insert email-bound user: %v", err)
	}
	if err := Migrate(emailUpgrade, "sqlite"); err != nil {
		t.Fatalf("Migrate(email upgrade): %v", err)
	}
	if got := dscSettingInt(t, emailUpgrade, "saml_allow_mutable_nameid"); got != 1 {
		t.Fatalf("email upgrade saml_allow_mutable_nameid = %d, want 1", got)
	}

	// Upgrade with only a persistent binding → column stays 0.
	persistentUpgrade := openTestSQLite(t)
	applyLegacySchema(t, persistentUpgrade)
	if _, err := persistentUpgrade.Exec(`INSERT INTO users (first_name, last_name, email, password_hash, role, source, saml_issuer, saml_subject, saml_subject_format) VALUES ('C','D','c@example.test','x','user','saml','https://idp','bound-2','urn:oasis:names:tc:saml:2.0:nameid-format:persistent')`); err != nil {
		t.Fatalf("insert persistent-bound user: %v", err)
	}
	if err := Migrate(persistentUpgrade, "sqlite"); err != nil {
		t.Fatalf("Migrate(persistent upgrade): %v", err)
	}
	if got := dscSettingInt(t, persistentUpgrade, "saml_allow_mutable_nameid"); got != 0 {
		t.Fatalf("persistent upgrade saml_allow_mutable_nameid = %d, want 0", got)
	}
}

// applyLegacySchema builds a database the way the old code did (schema_sqlite.sql
// + every start-up *_schema_ensure.go function), for the upgrade tests.
func applyLegacySchema(t *testing.T, conn *sql.DB) {
	t.Helper()
	schemaSQL, err := ReadSchemaFile("schema_sqlite.sql")
	if err != nil {
		t.Fatalf("ReadSchemaFile: %v", err)
	}
	if _, err := conn.Exec(string(schemaSQL)); err != nil {
		t.Fatalf("apply legacy schema: %v", err)
	}
	for _, fn := range []func(*sql.DB, string) error{
		EnsureAuditSchema, EnsureSecurityNotificationsSchema, EnsureInfraSchema,
		EnsureAgentSchema, EnsureConfigurationRepoSettingsSchema, EnsureDscSettingsSchema,
		EnsureAPITokenSchema, EnsureRolloutSchema, EnsureSAMLUsersSchema,
		EnsureDriftSchema, EnsureErrorGroupsSchema,
	} {
		if err := fn(conn, "sqlite"); err != nil {
			t.Fatalf("legacy ensure: %v", err)
		}
	}
}

// TestMigrate_AgentIdNoCaseIndex verifies the SEC2/F13 case-insensitive unique
// index on agents.agent_id (COLLATE NOCASE): it exists after a fresh migration and
// rejects a duplicate that differs only by case, matching SQL Server's
// case-insensitive unique key.
func TestMigrate_AgentIdNoCaseIndex(t *testing.T) {
	conn := openTestSQLite(t)
	if err := Migrate(conn, "sqlite"); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	// The index must be present.
	var idx string
	if err := conn.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name='idx_agents_agent_id_nocase'`).Scan(&idx); err != nil {
		t.Fatalf("expected idx_agents_agent_id_nocase to exist: %v", err)
	}
	// Insert one agent, then a case-variant duplicate → rejected by the NOCASE
	// unique index (the case-sensitive PRIMARY KEY would allow it).
	if _, err := conn.Exec(`INSERT INTO agents (agent_id, node_name) VALUES ('agent-1', 'n1')`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := conn.Exec(`INSERT INTO agents (agent_id, node_name) VALUES ('AGENT-1', 'n2')`); err == nil {
		t.Fatalf("expected a case-variant duplicate to be rejected by the NOCASE unique index")
	}
}
