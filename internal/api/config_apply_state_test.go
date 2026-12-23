package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/testutil"

	store "github.com/openinfraops/powershell-dsc-pullserver/internal/store"
)

// TestHandleStats_CompliantExcludesPending is the maintainer scenario at the API
// level: a node that reports Success for an OLD MOF (config_apply_state=pending)
// must NOT be counted as compliant, and must be counted under the pending bucket.
func TestHandleStats_CompliantExcludesPending(t *testing.T) {
	database := testutil.SetupAgentsDB(t)

	seed := func(id, state, applyState string) {
		t.Helper()
		if _, err := database.Exec(`INSERT INTO agents (agent_id, node_name, state, config_apply_state) VALUES (?, ?, ?, ?)`, id, id, state, applyState); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	// applied target + success -> compliant.
	seed("a1", "success", store.ConfigApplyStateApplied)
	// pending config + success (held-back node reporting old MOF) -> NOT compliant.
	seed("a2", "success", store.ConfigApplyStatePending)
	// pending config + failure -> NOT compliant, and pending.
	seed("a3", "failure", store.ConfigApplyStatePending)
	// failed target -> failed (state is success here because the report succeeded
	// for the target but a later check failed; keep it simple: not compliant).
	seed("a4", "failure", store.ConfigApplyStateFailed)

	oldShared := store.Shared()
	oldAppConfig := config.Current
	defer func() {
		store.SetShared(oldShared)
		config.Current = oldAppConfig
	}()
	store.SetShared(database)
	config.Current = &config.AppConfig{Database: config.DBConfig{Driver: "sqlite"}}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/agents?stats", nil)
	rec := httptest.NewRecorder()
	GetAgentsHandler(database)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stats status = %d (body: %s)", rec.Code, rec.Body.String())
	}

	var out map[string]int
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode stats: %v", err)
	}
	if out["compliant"] != 1 {
		t.Fatalf("compliant = %d, want 1 (only a1)", out["compliant"])
	}
	if out["pending_config"] != 2 {
		t.Fatalf("pending_config = %d, want 2 (a2, a3)", out["pending_config"])
	}
	if out["failed"] != 2 {
		t.Fatalf("failed = %d, want 2 (a3, a4)", out["failed"])
	}
}

// TestListAgentsDataTable_ConfigApplyStateFilter verifies the ?config_apply_state
// filter and search on the new column.
func TestListAgentsDataTable_ConfigApplyStateFilter(t *testing.T) {
	database := testutil.SetupAgentsDB(t)
	for _, id := range []string{"a-applied", "a-pending", "a-failed"} {
		applyState := "pending"
		switch id {
		case "a-applied":
			applyState = store.ConfigApplyStateApplied
		case "a-failed":
			applyState = store.ConfigApplyStateFailed
		}
		if _, err := database.Exec(`INSERT INTO agents (agent_id, node_name, state, config_apply_state) VALUES (?, ?, 'success', ?)`, id, id, applyState); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}

	oldShared := store.Shared()
	oldAppConfig := config.Current
	defer func() {
		store.SetShared(oldShared)
		config.Current = oldAppConfig
	}()
	store.SetShared(database)
	config.Current = &config.AppConfig{Database: config.DBConfig{Driver: "sqlite"}}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/agents?config_apply_state=applied&draw=1", nil)
	rec := httptest.NewRecorder()
	ListAgentsDataTableHandler(database)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("filter status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var out agentDTResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Data) != 1 || out.Data[0].AgentID != "a-applied" {
		t.Fatalf("filter applied returned %d rows, want only a-applied", len(out.Data))
	}
	if out.Data[0].ConfigApplyState == nil || *out.Data[0].ConfigApplyState != store.ConfigApplyStateApplied {
		t.Fatalf("config_apply_state not populated in the row")
	}
}
