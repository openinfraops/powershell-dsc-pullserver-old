package store

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/platform/utils"
)

// agentIDCarrierTables lists every table that carries an agent_id column and must
// therefore be canonicalised together with agents when the agent_id is rewritten.
var agentIDCarrierTables = []string{
	"agents",
	"agent_configurations",
	"agent_group_assignments",
	"agent_ips",
	"agent_tags",
	"drift_events",
	"drift_state",
	"reports",
}

// canonicalAgentID normalises an agent_id value for the SEC2/F13 case-insensitive
// unique key: a well-formed GUID becomes its canonical lower-case dashed form,
// otherwise the value is trimmed, braces stripped and lower-cased. This mirrors
// the boundary canonicalisation in internal/platform/utils (canonicalOrTrimmed).
func canonicalAgentID(s string) string {
	if canon, ok := utils.CanonicalAgentID(s); ok {
		return canon
	}
	s = strings.NewReplacer("{", "", "}", "").Replace(strings.TrimSpace(s))
	return strings.ToLower(s)
}

// preflightAgentIDCanonicalisation is the 0002 preflight (SEC2/F13 / F13). It runs
// in Go because the 0002 migration creates a UNIQUE index on agents(agent_id):
//
//   - on SQLite the column is case-sensitive, so a database holding ABC… and abc…
//     as two rows would make the migration fail halfway (and the runner would not
//     know what to do), and
//   - the migration cannot canonicalise existing values by itself (the boundary
//     canonicalisation lives in Go).
//
// The preflight therefore:
//  1. refuses (without changing anything) when two distinct agent_id values map to
//     the same canonical form — the operator must keep the most recent row and
//     delete/merge the others before re-running migrate;
//  2. otherwise canonicalises agent_id across all eight agent_id carrier tables in
//     ONE transaction BEFORE the index is created, recording an agent.id_canonicalised
//     audit entry for every row whose value changed.
//
// It is wired only to the pending 0002 migration, so a second migrate (or a later
// start-up) is a no-op.
func preflightAgentIDCanonicalisation(database *sql.DB, drv string) error {
	rows, err := database.Query(`SELECT agent_id, node_name FROM agents WHERE agent_id IS NOT NULL AND agent_id <> ''`)
	if err != nil {
		return err
	}
	defer rows.Close()

	type entry struct {
		orig string
		name string
	}
	groups := map[string][]entry{}
	var order []string
	for rows.Next() {
		var id, name sql.NullString
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		if !id.Valid || strings.TrimSpace(id.String) == "" {
			continue
		}
		canon := canonicalAgentID(id.String)
		if _, ok := groups[canon]; !ok {
			order = append(order, canon)
		}
		groups[canon] = append(groups[canon], entry{orig: id.String, name: name.String})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	// Refuse on a collision: two distinct stored values map to one canonical id.
	// Because agent_id is the primary key, two identical originals cannot exist, so
	// a group with more than one entry is always a case/brace-insensitive duplicate.
	var collisions []string
	for _, canon := range order {
		if len(groups[canon]) > 1 {
			collisions = append(collisions, canon)
		}
	}
	if len(collisions) > 0 {
		return fmt.Errorf("the database holds agents whose agent_id differs only by case or braces; refusing to create the case-insensitive unique index. Colliding canonical agent_ids: %s. Keep the most recently seen row and delete or merge the others, then re-run migrate.", strings.Join(collisions, ", "))
	}

	// Canonicalise in one transaction so a failure leaves the database untouched.
	tx, err := database.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	changed := false
	for _, canon := range order {
		ents := groups[canon]
		if len(ents) != 1 {
			continue // collisions already refused above
		}
		if ents[0].orig == canon {
			continue
		}
		if err := canonicaliseAgentIDRow(tx, drv, ents[0].orig, canon, ents[0].name); err != nil {
			return err
		}
		changed = true
	}
	if !changed {
		return nil
	}
	return tx.Commit()
}

// canonicaliseAgentIDRow rewrites agent_id from orig to canon across every carrier
// table and writes an agent.id_canonicalised audit entry for the change.
//
// On a pre-2.0 (v1.16.0) database the progressive-rollout table
// agent_group_assignments does not exist until the 0002 migration creates it, and
// the preflight runs BEFORE the migration's SQL. There is nothing to rewrite there
// on such a database, so tables that do not exist are skipped rather than erroring
// with an invalid-object-name.
func canonicaliseAgentIDRow(tx *sql.Tx, drv, orig, canon, nodeName string) error {
	for _, table := range agentIDCarrierTables {
		if !tableExistsInTx(tx, drv, table) {
			continue
		}
		if _, err := tx.Exec(`UPDATE `+table+` SET agent_id = ? WHERE agent_id = ?`, canon, orig); err != nil {
			return fmt.Errorf("canonicalise agent_id in %s: %w", table, err)
		}
	}
	_, err := tx.Exec(`INSERT INTO audit (user_email, action, target, details, before_value, after_value, ip_address, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		"", "agent.id_canonicalised", "agent",
		fmt.Sprintf("canonicalised agent_id (node_name=%s)", nodeName), orig, canon, "", NowValue(drv))
	return err
}

// tableExistsInTx reports whether a table already exists, checking inside the
// given transaction so a preflight can skip tables that a later migration creates.
func tableExistsInTx(tx *sql.Tx, drv, table string) bool {
	if drv == "mssql" || drv == "sqlserver" {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM sysobjects WHERE name = ? AND xtype = 'U'`, table).Scan(&n); err != nil {
			return false
		}
		return n > 0
	}
	var name string
	return tx.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name) == nil
}
