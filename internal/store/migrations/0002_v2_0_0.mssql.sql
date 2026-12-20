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
