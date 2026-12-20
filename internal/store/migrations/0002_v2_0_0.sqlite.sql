-- ============================================================================
-- 2.0.0 migration (single migration for the 2.0.0 schema changes, per spec §1.5).
-- This entry owns the FN3 / FN1 safe-upgrade defaults and the db_version bump.
-- The schema changes owned by the later work packages (FN2/SEC2/SEC4/OPT2/OPT3)
-- are added to THIS SAME migration as they land, never as separate scripts.
-- ============================================================================

-- Safe upgrade defaults (FN3/F12, FN1/F2):
--   * registration_validation_mode: 'lax' on an upgrade (the database already
--     holds agents → keep the pre-2.0.0 behaviour), 'strict' on a fresh install.
--   * quarantine_enabled: 0 on an upgrade (agents exist → tagless nodes stay
--     Orphans, the pre-2.0.0 behaviour), 1 on a fresh install (secure default).
-- The CASE is evaluated at migration time, so a database that already holds
-- agents is never locked down behind the secure default, and a fresh install
-- keeps the secure default.
UPDATE dsc_settings SET
    registration_validation_mode = CASE WHEN (SELECT COUNT(*) FROM agents) > 0 THEN 'lax' ELSE 'strict' END,
    quarantine_enabled           = CASE WHEN (SELECT COUNT(*) FROM agents) > 0 THEN 0 ELSE 1 END
WHERE id = 1;

-- Raise the recorded schema version (read by the "About" page). The app version
-- is bumped separately (the version commit, F8); this is the schema version.
UPDATE dsc_infra_info SET db_version = '2.0.0', updated_at = CURRENT_TIMESTAMP WHERE id = 1;

-- SEC4/F15 — SAML NameID formats that are not stable (R12). emailAddress /
-- unspecified / empty NameID formats identify a principal by a value the IdP can
-- reassign (an e-mail address, a display name); only persistent (or a subject
-- from a configured user_mapping.subject claim) is immutable by contract. This
-- column is the operator's explicit escape hatch: when 1, those mutable formats
-- are still accepted to bind a federated identity; when 0 (the fresh-install
-- default) a login that relies on them is refused.
ALTER TABLE dsc_settings ADD COLUMN saml_allow_mutable_nameid INTEGER NOT NULL DEFAULT 0;

-- Upgrade: a database that already holds a SAML binding using a mutable format
-- (an e-mail/unspecified/empty NameID, or a NULL format with a subject) must keep
-- working. Set the escape hatch to 1 so those accounts are not locked out on
-- upgrade; an operator can then migrate the IdP to persistent and clear it.
UPDATE dsc_settings SET saml_allow_mutable_nameid = 1
WHERE id = 1
  AND EXISTS (SELECT 1 FROM users
              WHERE source = 'saml'
                AND saml_subject IS NOT NULL
                AND (saml_subject_format IS NULL
                     OR saml_subject_format = ''
                     OR LOWER(saml_subject_format) IN ('urn:oasis:names:tc:saml:1.1:nameid-format:emailaddress',
                                                       'urn:oasis:names:tc:saml:1.1:nameid-format:unspecified',
                                                       'urn:oasis:names:tc:saml:2.0:nameid-format:emailaddress',
                                                       'urn:oasis:names:tc:saml:2.0:nameid-format:unspecified')));

-- SEC2/F13 (R6) — the same GUID can arrive braced, hyphenless, upper- or
-- lower-case. New registrations are canonicalised at the boundary (ExtractAgentId
-- / CanonicalAgentID store the lower-cased dashed form), so the agent_id is
-- unique by construction. This index makes the unique key ALSO behave the same on
-- SQLite (case-sensitive) and SQL Server (case-insensitive) for any path that
-- bypasses the boundary, rejecting a duplicate that differs only by case. On a
-- fresh install the agents table is empty, so the index is created cleanly.
CREATE UNIQUE INDEX IF NOT EXISTS idx_agents_agent_id_nocase ON agents(agent_id COLLATE NOCASE);

-- FN2/F10 — observation window for deployment gates. A ring opens only after its
-- dependencies have continuously satisfied the promotion threshold for
-- observation_minutes. satisfied_since records when the current soak began;
-- satisfied_version scopes it to the ring's current configuration snapshot so a
-- new version restarts the clock. They are written by dedicated helpers
-- (observationElapsed / clearObservation); setGroupGateState deliberately does
-- not name them in its ON CONFLICT list, so they survive a gate refresh.
ALTER TABLE group_gate ADD COLUMN satisfied_since TIMESTAMP NULL;
ALTER TABLE group_gate ADD COLUMN satisfied_version TEXT NULL;

-- OPT2/F18 — index for the lookups that matter. agents(node_name) is used by
-- registration and by name-based rules; configuration_model(name) serves the
-- LOWER(name) = LOWER(?) lookups. The expression index on LOWER(name) is used
-- when the query keeps the same expression (SQLite); the 5 config lookups do.
CREATE INDEX IF NOT EXISTS idx_agents_node_name ON agents(node_name);
CREATE INDEX IF NOT EXISTS idx_cfgmodel_name_lc ON configuration_model(LOWER(name));
