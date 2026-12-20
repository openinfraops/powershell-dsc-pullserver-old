package db

import (
	"database/sql"
	"testing"
	"time"
)

// addObsColumns adds the FN2/F10 observation columns to group_gate. setupRolloutDB
// creates the schema via EnsureRolloutSchema (pre-2.0), so a test that exercises
// the observation window must add them manually.
func addObsColumns(t *testing.T, database *sql.DB) {
	t.Helper()
	for _, q := range []string{
		`ALTER TABLE group_gate ADD COLUMN satisfied_since TIMESTAMP NULL`,
		`ALTER TABLE group_gate ADD COLUMN satisfied_version TEXT NULL`,
	} {
		if _, err := database.Exec(q); err != nil {
			t.Fatalf("add observation column: %v", err)
		}
	}
}

func setGroupPolicy(t *testing.T, database *sql.DB, groupID int64, obs int) {
	t.Helper()
	err := SaveRolloutPolicy(database, "sqlite", RolloutPolicy{
		GroupID:             groupID,
		GateEnabled:         true,
		PromotionMode:       "automatic",
		PromotionPercent:    50,
		FailureTolerancePct: 10,
		ObservationMinutes:  obs,
	})
	if err != nil {
		t.Fatalf("set policy for group %d: %v", groupID, err)
	}
}

// TestEvaluateGroupGate_TransitiveDependencyChain verifies FN2/F3: in a chain
// dev→rec→val→prod, the last ring stays closed until the first ring is validated
// at promotion_percent, even when rec/val nodes are validated trivially.
func TestEvaluateGroupGate_TransitiveDependencyChain(t *testing.T) {
	database := setupRolloutDB(t)
	setRolloutMaster(t, database, true)
	for _, id := range []int64{1, 2, 3, 4} {
		seedGroup(t, database, id, map[int64]string{1: "dev", 2: "rec", 3: "val", 4: "prod"}[id])
		setGroupPolicy(t, database, id, 0)
	}
	ck := seedConfig(t, database, "cfg", "mof-content")
	// dev's node is NOT validated yet (appliedChecksum empty).
	rolloutSeedAgent(t, database, "a1", "NODE-DEV", "cfg", "", "Success")
	assignAgent(t, database, "a1", 1)
	// rec/val/prod nodes are validated trivially (nothing changed for them).
	rolloutSeedAgent(t, database, "b1", "NODE-REC", "cfg", ck, "Success")
	assignAgent(t, database, "b1", 2)
	rolloutSeedAgent(t, database, "c1", "NODE-VAL", "cfg", ck, "Success")
	assignAgent(t, database, "c1", 3)
	rolloutSeedAgent(t, database, "d1", "NODE-PROD", "cfg", ck, "Success")
	assignAgent(t, database, "d1", 4)
	// Chain: 2 depends on 1, 3 depends on 2, 4 depends on 3.
	for _, dep := range [][2]int64{{2, 1}, {3, 2}, {4, 3}} {
		if err := AddGroupDependency(database, dep[0], dep[1]); err != nil {
			t.Fatalf("dep %v: %v", dep, err)
		}
	}

	// dev not validated -> prod blocked (transitively through rec and val).
	dec, err := evaluateGroupGate(database, 4, "prod")
	if err != nil {
		t.Fatalf("evaluateGroupGate: %v", err)
	}
	if !dec.Blocked {
		t.Fatalf("expected prod blocked while dev is not validated, got open (%s)", dec.Reason)
	}
	if !containsSubstr(dec.Reason, "dev") {
		t.Fatalf("expected the reason to carry the root cause (dev), got %q", dec.Reason)
	}

	// Now dev validates -> the whole chain opens.
	if _, err := database.Exec(`UPDATE agents SET applied_config_checksum = ? WHERE agent_id = ?`, ck, "a1"); err != nil {
		t.Fatalf("validate dev: %v", err)
	}
	dec, err = evaluateGroupGate(database, 4, "prod")
	if err != nil {
		t.Fatalf("evaluateGroupGate: %v", err)
	}
	if dec.Blocked {
		t.Fatalf("expected prod open once dev is validated, got blocked (%s)", dec.Reason)
	}
}

// TestEvaluateGroupGate_DisabledUpstreamDoesNotBlock verifies FN2/F3: an upstream
// ring with gate_enabled=false evaluates open, so it does not block its dependents.
func TestEvaluateGroupGate_DisabledUpstreamDoesNotBlock(t *testing.T) {
	database := setupRolloutDB(t)
	setRolloutMaster(t, database, true)
	seedGroup(t, database, 1, "A")
	seedGroup(t, database, 2, "B")
	ck := seedConfig(t, database, "cfg", "mof-content")
	rolloutSeedAgent(t, database, "a1", "NODE-A", "cfg", ck, "Success")
	assignAgent(t, database, "a1", 1)
	rolloutSeedAgent(t, database, "b1", "NODE-B", "cfg", ck, "Success")
	assignAgent(t, database, "b1", 2)
	if err := AddGroupDependency(database, 2, 1); err != nil {
		t.Fatalf("dep: %v", err)
	}
	// A's gate is disabled -> open; B (with a policy) is not blocked by A.
	if err := SaveRolloutPolicy(database, "sqlite", RolloutPolicy{GroupID: 1, GateEnabled: false}); err != nil {
		t.Fatalf("policy A: %v", err)
	}
	setGroupPolicy(t, database, 2, 0)
	dec, err := evaluateGroupGate(database, 2, "B")
	if err != nil {
		t.Fatalf("evaluateGroupGate: %v", err)
	}
	if dec.Blocked {
		t.Fatalf("expected B open (A gate disabled), got blocked (%s)", dec.Reason)
	}
}

// TestEvaluateGroupGate_ManualWaitBlocksDependents verifies FN2/F3: an upstream
// ring in manual_wait blocks its dependents until approved.
func TestEvaluateGroupGate_ManualWaitBlocksDependents(t *testing.T) {
	database := setupRolloutDB(t)
	setRolloutMaster(t, database, true)
	seedGroup(t, database, 1, "A")
	seedGroup(t, database, 2, "B")
	ck := seedConfig(t, database, "cfg", "mof-content")
	rolloutSeedAgent(t, database, "a1", "NODE-A", "cfg", ck, "Success")
	assignAgent(t, database, "a1", 1)
	rolloutSeedAgent(t, database, "b1", "NODE-B", "cfg", ck, "Success")
	assignAgent(t, database, "b1", 2)
	if err := AddGroupDependency(database, 2, 1); err != nil {
		t.Fatalf("dep: %v", err)
	}
	// A is in manual promotion -> its gate is manual_wait (blocked).
	if err := SaveRolloutPolicy(database, "sqlite", RolloutPolicy{GroupID: 1, GateEnabled: true, PromotionMode: "manual", PromotionPercent: 50, FailureTolerancePct: 10}); err != nil {
		t.Fatalf("policy A: %v", err)
	}
	setGroupPolicy(t, database, 2, 0)
	dec, err := evaluateGroupGate(database, 2, "B")
	if err != nil {
		t.Fatalf("evaluateGroupGate: %v", err)
	}
	if !dec.Blocked {
		t.Fatalf("expected B blocked by A manual_wait, got open (%s)", dec.Reason)
	}
}

// TestRolloutObservation_WindowEnforced verifies FN2/F10: a ring with
// observation_minutes>0 stays closed until its dependencies have continuously
// satisfied the threshold for that long.
func TestRolloutObservation_WindowEnforced(t *testing.T) {
	database := setupRolloutDB(t)
	addObsColumns(t, database)
	setRolloutMaster(t, database, true)
	seedGroup(t, database, 1, "A")
	seedGroup(t, database, 2, "B")
	ck := seedConfig(t, database, "cfg", "mof-content")
	rolloutSeedAgent(t, database, "a1", "NODE-A", "cfg", ck, "Success")
	assignAgent(t, database, "a1", 1)
	rolloutSeedAgent(t, database, "b1", "NODE-B", "cfg", ck, "Success")
	assignAgent(t, database, "b1", 2)
	if err := AddGroupDependency(database, 2, 1); err != nil {
		t.Fatalf("dep: %v", err)
	}
	setGroupPolicy(t, database, 1, 0)
	setGroupPolicy(t, database, 2, 30) // 30-minute soak

	// Minute 0: the clock just started -> closed.
	dec, err := evaluateGroupGate(database, 2, "B")
	if err != nil {
		t.Fatalf("evaluateGroupGate: %v", err)
	}
	if !dec.Blocked || dec.State != GateStateClosed {
		t.Fatalf("expected closed at minute 0, got blocked=%v state=%s (%s)", dec.Blocked, dec.State, dec.Reason)
	}

	// Backdate satisfied_since to 31 minutes ago and keep the recorded version.
	var version string
	if err := database.QueryRow(`SELECT COALESCE(satisfied_version, '') FROM group_gate WHERE group_id = 2`).Scan(&version); err != nil {
		t.Fatalf("read satisfied_version: %v", err)
	}
	backdated := time.Now().UTC().Add(-31 * time.Minute).Format("2006-01-02 15:04:05")
	if _, err := database.Exec(`UPDATE group_gate SET satisfied_since = ?, satisfied_version = ? WHERE group_id = 2`, backdated, version); err != nil {
		t.Fatalf("backdate: %v", err)
	}
	dec, err = evaluateGroupGate(database, 2, "B")
	if err != nil {
		t.Fatalf("evaluateGroupGate: %v", err)
	}
	if dec.Blocked {
		t.Fatalf("expected open after the soak elapsed, got blocked (%s)", dec.Reason)
	}
}

// TestRolloutObservation_ZeroBehavesAsToday verifies FN2/F10: observation_minutes=0
// opens the ring immediately, exactly as before.
func TestRolloutObservation_ZeroBehavesAsToday(t *testing.T) {
	database := setupRolloutDB(t)
	addObsColumns(t, database)
	setRolloutMaster(t, database, true)
	seedGroup(t, database, 1, "A")
	seedGroup(t, database, 2, "B")
	ck := seedConfig(t, database, "cfg", "mof-content")
	rolloutSeedAgent(t, database, "a1", "NODE-A", "cfg", ck, "Success")
	assignAgent(t, database, "a1", 1)
	rolloutSeedAgent(t, database, "b1", "NODE-B", "cfg", ck, "Success")
	assignAgent(t, database, "b1", 2)
	if err := AddGroupDependency(database, 2, 1); err != nil {
		t.Fatalf("dep: %v", err)
	}
	setGroupPolicy(t, database, 1, 0)
	setGroupPolicy(t, database, 2, 0)
	dec, err := evaluateGroupGate(database, 2, "B")
	if err != nil {
		t.Fatalf("evaluateGroupGate: %v", err)
	}
	if dec.Blocked {
		t.Fatalf("expected open with observation_minutes=0, got blocked (%s)", dec.Reason)
	}
}

func containsSubstr(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
