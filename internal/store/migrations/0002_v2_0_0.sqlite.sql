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
