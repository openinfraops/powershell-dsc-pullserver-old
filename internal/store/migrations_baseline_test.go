package db

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"testing"
)

// TestBaselineSQLite_MatchesEnsurePath is the FN3 "fresh install equals replay"
// invariant for the SQLite dialect: applying the 0001_initial baseline migration
// to an empty database must produce exactly the same schema (tables, columns,
// indexes, triggers) as running the old schema_sqlite.sql plus every start-up
// *_schema_ensure.go function. Once the ensure functions are folded away, this
// test pins the baseline to the behaviour they used to provide.
func TestBaselineSQLite_MatchesEnsurePath(t *testing.T) {
	// Old path: schema + all ensure functions.
	oldConn := openTestSQLite(t)
	schemaSQL, err := ReadSchemaFile("schema_sqlite.sql")
	if err != nil {
		t.Fatalf("ReadSchemaFile: %v", err)
	}
	if _, err := oldConn.Exec(string(schemaSQL)); err != nil {
		t.Fatalf("apply schema_sqlite.sql: %v", err)
	}
	for _, fn := range []func(*sql.DB, string) error{
		EnsureAuditSchema,
		EnsureSecurityNotificationsSchema,
		EnsureInfraSchema,
		EnsureAgentSchema,
		EnsureConfigurationRepoSettingsSchema,
		EnsureDscSettingsSchema,
		EnsureAPITokenSchema,
		EnsureRolloutSchema,
		EnsureSAMLUsersSchema,
		EnsureDriftSchema,
		EnsureErrorGroupsSchema,
	} {
		if err := fn(oldConn, "sqlite"); err != nil {
			t.Fatalf("ensure %T: %v", fn, err)
		}
	}

	// New path: replay the baseline migration on an empty database.
	newConn := openTestSQLite(t)
	base, err := readMigrationSQL(Migration{Version: 1, Name: "initial"}, "sqlite")
	if err != nil {
		t.Fatalf("readMigrationSQL baseline: %v", err)
	}
	if err := migrateSet(newConn, "sqlite", []migrationSQL{
		{Migration: Migration{Version: 1, Name: "initial"}, SQLText: string(base)},
	}); err != nil {
		t.Fatalf("apply baseline migration: %v", err)
	}

	oldSchema := extractSQLiteSchema(t, oldConn)
	newSchema := extractSQLiteSchema(t, newConn)

	// The runner adds the schema_migrations bookkeeping table; it is not part of
	// the application schema.
	delete(newSchema.tables, "schema_migrations")

	if diff := diffSchema(oldSchema, newSchema); diff != "" {
		t.Fatalf("baseline does not reproduce the old ensure path:\n%s", diff)
	}
}

// sqliteSchema is a canonical description of a SQLite schema, sufficient to
// compare a baseline migration against the old schema+ensure path.
type sqliteSchema struct {
	tables   map[string][]column
	indexes  map[string]string
	triggers map[string]string
}

type column struct {
	name    string
	decl    string
	notnull int
	dflt    string
	pk      int
}

func extractSQLiteSchema(t *testing.T, db *sql.DB) sqliteSchema {
	t.Helper()
	s := sqliteSchema{
		tables:   map[string][]column{},
		indexes:  map[string]string{},
		triggers: map[string]string{},
	}

	rows, err := db.Query(`SELECT type, name, sql FROM sqlite_master WHERE type IN ('table','index','trigger') AND name NOT LIKE 'sqlite_%' ORDER BY type, name`)
	if err != nil {
		t.Fatalf("sqlite_master query: %v", err)
	}
	type row struct {
		typ, name, sqlText string
	}
	var rowsData []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.typ, &r.name, &r.sqlText); err != nil {
			rows.Close()
			t.Fatalf("scan sqlite_master: %v", err)
		}
		rowsData = append(rowsData, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatalf("rows.Err: %v", err)
	}
	rows.Close() // close before running the per-table PRAGMA queries below

	for _, r := range rowsData {
		switch r.typ {
		case "table":
			s.tables[r.name] = tableColumns(t, db, r.name)
		case "index":
			s.indexes[r.name] = r.sqlText
		case "trigger":
			s.triggers[r.name] = r.sqlText
		}
	}
	return s
}

func tableColumns(t *testing.T, db *sql.DB, table string) []column {
	t.Helper()
	rows, err := db.Query(`PRAGMA table_info("` + table + `")`)
	if err != nil {
		t.Fatalf("PRAGMA table_info(%s): %v", table, err)
	}
	defer rows.Close()
	var cols []column
	for rows.Next() {
		var cid int
		var c column
		var ctype, cdflt sql.NullString
		if err := rows.Scan(&cid, &c.name, &ctype, &c.notnull, &cdflt, &c.pk); err != nil {
			t.Fatalf("scan table_info(%s): %v", table, err)
		}
		c.decl = ctype.String
		c.dflt = cdflt.String
		cols = append(cols, c)
	}
	return cols
}

func diffSchema(a, b sqliteSchema) string {
	var out []string

	tables := sortedKeys(a.tables)
	for _, tbl := range tables {
		if _, ok := b.tables[tbl]; !ok {
			out = append(out, "missing table in new: "+tbl)
			continue
		}
		ac, bc := a.tables[tbl], b.tables[tbl]
		if !columnsEqual(ac, bc) {
			out = append(out, fmt.Sprintf("table %s differs:\n  old: %s\n  new: %s", tbl, columnsString(ac), columnsString(bc)))
		}
	}
	for tbl := range b.tables {
		if _, ok := a.tables[tbl]; !ok {
			out = append(out, "extra table in new: "+tbl)
		}
	}

	for name, sqlText := range a.indexes {
		if b.indexes[name] != sqlText {
			out = append(out, fmt.Sprintf("index %s differs:\n  old: %s\n  new: %s", name, sqlText, b.indexes[name]))
		}
	}
	for name := range b.indexes {
		if _, ok := a.indexes[name]; !ok {
			out = append(out, "extra index in new: "+name)
		}
	}

	for name, sqlText := range a.triggers {
		if b.triggers[name] != sqlText {
			out = append(out, fmt.Sprintf("trigger %s differs:\n  old: %s\n  new: %s", name, sqlText, b.triggers[name]))
		}
	}
	for name := range b.triggers {
		if _, ok := a.triggers[name]; !ok {
			out = append(out, "extra trigger in new: "+name)
		}
	}

	return strings.Join(out, "\n")
}

func columnsEqual(a, b []column) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.name != y.name || x.decl != y.decl || x.notnull != y.notnull || x.pk != y.pk {
			return false
		}
		// dflt_value: compare after normalising NULL vs "".
		if (x.dflt == "") != (y.dflt == "") {
			return false
		}
		if x.dflt != "" && x.dflt != y.dflt {
			return false
		}
	}
	return true
}

func columnsString(cols []column) string {
	parts := make([]string, 0, len(cols))
	for _, c := range cols {
		parts = append(parts, fmt.Sprintf("%s %s (nn=%d pk=%d dflt=%q)", c.name, c.decl, c.notnull, c.pk, c.dflt))
	}
	return strings.Join(parts, ", ")
}

func sortedKeys(m map[string][]column) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
