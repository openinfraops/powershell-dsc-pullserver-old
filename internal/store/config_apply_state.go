package store

import (
	"database/sql"
	"strings"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/platform/logs"
)

// currentDBDriver returns the active database driver for timestamp binding. A
// store function without a driver parameter (e.g. the repository sync write
// path) falls back to "sqlite" when the global config is not set (unit tests).
func currentDBDriver() string {
	if config.Current != nil {
		return config.Current.Database.Driver
	}
	return "sqlite"
}

// config_apply_state values (agents.config_apply_state). This is the
// deployment-status notion introduced in migration 0003, kept SEPARATE from
// agents.state (the last report result). See the 0003 migration header for the
// rationale.
const (
	// ConfigApplyStateApplied means the last report for the current target
	// checksum was a Success.
	ConfigApplyStateApplied = "applied"
	// ConfigApplyStatePending means a target exists but the node has not yet
	// reported it applied (not served, served but not applied, or still
	// reporting the previous checksum). This includes nodes held by a closed
	// gate or by quarantine.
	ConfigApplyStatePending = "pending"
	// ConfigApplyStateFailed means the last report for the target checksum was a
	// Failure.
	ConfigApplyStateFailed = "failed"
	// ConfigApplyStateUnknown means no configuration is linked, or the node
	// never reported a checksum (e.g. pre-enrolled).
	ConfigApplyStateUnknown = "unknown"
)

// BackfillConfigApplyState derives agents.config_apply_state for every row that
// has never been transitioned (config_apply_checked_at IS NULL). It is the
// startup step that runs right after Migrate (see the 0003 migration header);
// the current checksum cannot be computed in pure SQL (SQLite has no SHA-256),
// so it is done in Go and is idempotent (a second run finds no row with a NULL
// config_apply_checked_at and changes nothing).
//
// Rules (same as configApplyState):
//   - applied   : applied_config_checksum equals the current target checksum
//   - pending   : a configuration is linked and the checksum differs / is empty
//   - unknown   : no configuration linked, or the node never reported a checksum
//
// A row whose backfill fails is logged and skipped; it never blocks startup (the
// report/publish write path repairs it on the first transition).
func BackfillConfigApplyState(database *sql.DB, driver string) error {
	checksums, err := configurationChecksums(database)
	if err != nil {
		return err
	}

	rows, err := database.Query(`SELECT agent_id, applied_config_checksum FROM agents WHERE config_apply_checked_at IS NULL`)
	if err != nil {
		return err
	}
	type target struct {
		id      string
		applied sql.NullString
	}
	var todo []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.applied); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	now := NowValue(driver)
	updated := 0
	for _, t := range todo {
		state := ConfigApplyStateUnknown
		if configName := agentConfigName(database, t.id); configName != "" {
			if targetChecksum, ok := checksums[strings.ToLower(configName)]; ok && targetChecksum != "" {
				if t.applied.Valid && t.applied.String == targetChecksum {
					state = ConfigApplyStateApplied
				} else {
					state = ConfigApplyStatePending
				}
			}
		}
		if _, err := database.Exec(`UPDATE agents SET config_apply_state = ?, config_apply_checked_at = ? WHERE agent_id = ? AND config_apply_checked_at IS NULL`, state, now, t.id); err != nil {
			logs.Errorf("backfill config_apply_state for agent %s: %v", t.id, err)
			continue
		}
		updated++
	}
	if updated > 0 {
		logs.Infof("backfilled config_apply_state for %d agent(s)", updated)
	}
	return nil
}

// configurationChecksums returns a map of lowercase configuration name -> the
// current MOF sha256 hex, reading the mof_file blob of every configuration once
// (a backfill is a rare, one-time operation; the hot read path uses the cached
// column via currentChecksumForConfig / item 8).
func configurationChecksums(database *sql.DB) (map[string]string, error) {
	out := map[string]string{}
	rows, err := database.Query(`SELECT name, mof_file FROM configuration_model`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var mof []byte
		if err := rows.Scan(&name, &mof); err != nil {
			return nil, err
		}
		out[strings.ToLower(name)] = mofSHA256Hex(mof)
	}
	return out, rows.Err()
}
