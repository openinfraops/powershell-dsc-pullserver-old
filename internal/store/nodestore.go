package db

import (
	"database/sql"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/global"
)

// NodeStore is the injected data-access handle for node-scoped operations
// (agents, reports, configurations). It is the first of the per-domain stores
// introduced by OPT6/F24: a handler receives the store and calls its methods
// instead of reaching for the process-wide db.Shared() pool, so a handler holds
// no sql.DB handle and runs no SQL of its own.
type NodeStore struct {
	db     *sql.DB
	driver string
}

// NewNodeStore builds the store for a connection pool and driver. driver must be
// one of "sqlite", "mssql"/"sqlserver"; an empty value falls back to the
// configured driver (or to the sqlite-compatible path when no configuration is
// loaded, which is the case in unit tests whose schema is sqlite).
func NewNodeStore(dbConn *sql.DB, driver string) *NodeStore {
	if driver == "" && global.AppConfig != nil {
		driver = global.AppConfig.Database.Driver
	}
	return &NodeStore{db: dbConn, driver: driver}
}

// DB exposes the underlying pool to request-aware helpers (certificate binding,
// identity resolution) that live in the handler packages. The returned handle is
// owned by the store and must never be closed by a handler.
func (s *NodeStore) DB() *sql.DB { return s.db }

// GetReport returns the raw JSON of the latest report for the given node and
// job, exactly as the node sent it (§3.11 of MS-DSCPM). It honours the dialect
// (LIMIT 1 on SQLite, TOP 1 on SQL Server). Returns sql.ErrNoRows when no
// matching report exists.
func (s *NodeStore) GetReport(agentID, jobID string) (string, error) {
	var query string
	switch s.driver {
	case "mssql", "sqlserver":
		query = `SELECT TOP 1 raw_json FROM reports WHERE agent_id = ? AND job_id = ? ORDER BY created_at DESC`
	default:
		query = `SELECT raw_json FROM reports WHERE agent_id = ? AND job_id = ? ORDER BY created_at DESC LIMIT 1`
	}
	var raw string
	err := s.db.QueryRow(query, agentID, jobID).Scan(&raw)
	return raw, err
}
