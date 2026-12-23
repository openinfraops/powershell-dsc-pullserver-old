-- ============================================================================
-- 2.0.0-rc3 migration (item 1): separate "target configuration applied" from
-- "last report result".
-- ----------------------------------------------------------------------------
-- SQL Server variant. See the SQLite header comment for the full rationale.
--
-- This single migration carries ALL rc3 schema changes (items 1, 6 and 8). It is
-- a NEW migration (version 3), never a modification of 0002 whose checksum is
-- stored in rc2 databases. Every statement here is guarded (IF NOT EXISTS) so
-- running it against a fresh install or an already-upgraded database is a safe
-- no-op.
-- ============================================================================

IF NOT EXISTS (SELECT * FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_NAME = 'agents' AND COLUMN_NAME = 'config_apply_state')
    ALTER TABLE agents ADD config_apply_state NVARCHAR(20) NOT NULL DEFAULT 'unknown';
GO
IF NOT EXISTS (SELECT * FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_NAME = 'agents' AND COLUMN_NAME = 'config_apply_checked_at')
    ALTER TABLE agents ADD config_apply_checked_at DATETIME2 NULL;
GO

-- configuration_model: item 8 stores the SHA-256 of each MOF at publication so
-- the gate reads and the GetDscAction comparison stop re-reading/hashing the
-- blob on every evaluation / node poll. Nullable, no default, no index (lookups
-- go through the existing name index). Backfilled in Go right after Migrate.
IF NOT EXISTS (SELECT * FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_NAME = 'configuration_model' AND COLUMN_NAME = 'mof_sha256')
    ALTER TABLE configuration_model ADD mof_sha256 NVARCHAR(64) NULL;
GO
