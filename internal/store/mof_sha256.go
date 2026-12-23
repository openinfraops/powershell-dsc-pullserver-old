package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"strings"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/platform/logs"
)

// MofSHA256 returns the uppercase hex SHA-256 of a MOF blob, the single format
// used for gate checksums and the mof_sha256 column (item 8). No other code may
// compute a configuration checksum for gating; this is the one helper.
func MofSHA256(mof []byte) string {
	sum := sha256.Sum256(mof)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// BackfillMofSHA256 fills configuration_model.mof_sha256 for every row whose
// value is NULL or ''. It runs right after Migrate (see the 0003 migration
// header) and is idempotent: a second run finds no row to update and takes
// milliseconds. A row that fails to hash is logged at error and skipped — it
// never blocks startup (currentChecksumForConfig lazily repairs it on first
// read as a fallback).
func BackfillMofSHA256(database *sql.DB) error {
	start := time.Now()
	rows, err := database.Query(`SELECT id, mof_file FROM configuration_model WHERE mof_sha256 IS NULL OR mof_sha256 = ''`)
	if err != nil {
		return err
	}
	type target struct {
		id  int64
		mof []byte
	}
	var todo []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.mof); err != nil {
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

	if len(todo) == 0 {
		return nil
	}

	updated := 0
	for _, t := range todo {
		h := MofSHA256(t.mof)
		if _, err := database.Exec(`UPDATE configuration_model SET mof_sha256 = ? WHERE id = ? AND (mof_sha256 IS NULL OR mof_sha256 = '')`, h, t.id); err != nil {
			logs.Errorf("backfill mof_sha256 for configuration %d: %v", t.id, err)
			continue
		}
		updated++
	}
	if updated > 0 {
		logs.Infof("backfilled mof_sha256 for %d configuration(s) in %s", updated, time.Since(start).Round(time.Millisecond))
	}
	return nil
}
