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

// ConfigurationBoundToNode reports whether the named configuration is linked to
// the node (case-insensitive), preventing an arbitrary MOF download by name.
func (s *NodeStore) ConfigurationBoundToNode(agentID, configName string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM agent_configurations WHERE agent_id = ? AND LOWER(configuration_name) = LOWER(?)`, agentID, configName).Scan(&n)
	return n > 0, err
}

// TouchConfigurationUsage bumps the last_usage timestamp of the named
// configuration to the current time (case-insensitive). It is best-effort: the
// caller logs a failure and keeps serving the MOF.
func (s *NodeStore) TouchConfigurationUsage(configName string) error {
	_, err := s.db.Exec(`UPDATE configuration_model SET last_usage = ? WHERE LOWER(name) = LOWER(?)`, NowValue(s.driver), configName)
	return err
}

// GetConfigurationMof returns the MOF payload of the named configuration
// (§2.2.2.8), without the .mof extension. Returns sql.ErrNoRows when the
// configuration does not exist.
func (s *NodeStore) GetConfigurationMof(configName string) ([]byte, error) {
	var data []byte
	err := s.db.QueryRow(`SELECT mof_file FROM configuration_model WHERE LOWER(name) = LOWER(?)`, configName).Scan(&data)
	return data, err
}
