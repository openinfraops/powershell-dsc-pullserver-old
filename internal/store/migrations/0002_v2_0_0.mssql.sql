-- ============================================================================
-- 2.0.0 migration (single migration for the 2.0.0 schema changes, per spec §1.5).
-- SQL Server variant. This entry owns the FN3 / FN1 safe-upgrade defaults and
-- the db_version bump. The schema changes owned by the later work packages
-- (FN2/SEC2/SEC4/OPT2/OPT3) are added to THIS SAME migration as they land.
-- ============================================================================

-- Safe upgrade defaults (FN3/F12, FN1/F2): 'lax' / quarantine off on an upgrade
-- (agents already exist → pre-2.0.0 behaviour), 'strict' / quarantine on for a
-- fresh install. The CASE is evaluated at migration time.
UPDATE dsc_settings SET
    registration_validation_mode = CASE WHEN (SELECT COUNT(*) FROM agents) > 0 THEN 'lax' ELSE 'strict' END,
    quarantine_enabled           = CASE WHEN (SELECT COUNT(*) FROM agents) > 0 THEN 0 ELSE 1 END
WHERE id = 1;

-- Raise the recorded schema version (read by the "About" page).
UPDATE dsc_infra_info SET db_version = '2.0.0', updated_at = GETUTCDATE() WHERE id = 1;

-- SEC4/F15 — SAML NameID formats that are not stable (R12). emailAddress /
-- unspecified / empty NameID formats identify a principal by a value the IdP can
-- reassign; only persistent (or a user_mapping.subject claim) is immutable by
-- contract. Default 0 (refuse) on a fresh install. Guarded so it is idempotent.
IF NOT EXISTS (SELECT * FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_NAME = 'dsc_settings' AND COLUMN_NAME = 'saml_allow_mutable_nameid')
    ALTER TABLE dsc_settings ADD saml_allow_mutable_nameid BIT NOT NULL DEFAULT 0;
GO

-- Upgrade: a database that already holds a SAML binding using a mutable format
-- must keep working. Set the escape hatch to 1 so those accounts are not locked
-- out on upgrade; an operator can then migrate the IdP to persistent and clear
-- it. Skipped when there is no such binding (or the dsc_settings row is absent).
IF EXISTS (SELECT 1 FROM dsc_settings WHERE id = 1)
BEGIN
    IF EXISTS (SELECT 1 FROM users
               WHERE source = 'saml'
                 AND saml_subject IS NOT NULL
                 AND (saml_subject_format IS NULL
                      OR saml_subject_format = ''
                      OR LOWER(saml_subject_format) IN ('urn:oasis:names:tc:saml:1.1:nameid-format:emailaddress',
                                                        'urn:oasis:names:tc:saml:1.1:nameid-format:unspecified',
                                                        'urn:oasis:names:tc:saml:2.0:nameid-format:emailaddress',
                                                        'urn:oasis:names:tc:saml:2.0:nameid-format:unspecified')))
    BEGIN
        UPDATE dsc_settings SET saml_allow_mutable_nameid = 1 WHERE id = 1;
    END
END

-- SEC2/F13 (R6) — case-insensitive unique key on agents.agent_id, matching SQL
-- Server's default case-insensitive collation so a duplicate differing only by
-- case is rejected everywhere. Guarded so it is idempotent.
IF NOT EXISTS (SELECT * FROM sys.indexes WHERE name = 'idx_agents_agent_id_nocase' AND object_id = OBJECT_ID('agents'))
    CREATE UNIQUE INDEX idx_agents_agent_id_nocase ON agents(agent_id);

-- FN2/F10 — observation window for deployment gates (see the SQLite comment).
-- Guarded so each column is added at most once.
IF NOT EXISTS (SELECT * FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_NAME = 'group_gate' AND COLUMN_NAME = 'satisfied_since')
    ALTER TABLE group_gate ADD satisfied_since DATETIME2 NULL;
IF NOT EXISTS (SELECT * FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_NAME = 'group_gate' AND COLUMN_NAME = 'satisfied_version')
    ALTER TABLE group_gate ADD satisfied_version NVARCHAR(64) NULL;

-- OPT2/F18 — index for the lookups that matter. agents(node_name) is used by
-- registration and name rules. configuration_model gains a persisted computed
-- column name_lc = LOWER(name) with an index on it, so the LOWER(name) =
-- LOWER(?) lookups become index searches (the query references name_lc). Guarded
-- so each is idempotent.
IF NOT EXISTS (SELECT * FROM sys.indexes WHERE name = 'idx_agents_node_name' AND object_id = OBJECT_ID('agents'))
    CREATE INDEX idx_agents_node_name ON agents(node_name);
IF NOT EXISTS (SELECT * FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_NAME = 'configuration_model' AND COLUMN_NAME = 'name_lc')
    ALTER TABLE configuration_model ADD name_lc AS LOWER(name) PERSISTED;
GO
IF NOT EXISTS (SELECT * FROM sys.indexes WHERE name = 'idx_cfgmodel_name_lc' AND object_id = OBJECT_ID('configuration_model'))
    CREATE INDEX idx_cfgmodel_name_lc ON configuration_model(name_lc);
