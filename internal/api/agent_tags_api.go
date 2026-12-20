package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/auth"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/global"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/platform/logs"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/store"
	"io"
	"net/http"
)

// GET /api/v1/agents/{id}/tags : lists all key/value tags of an agent
func AgentTagsListHandler(w http.ResponseWriter, r *http.Request) {
	agentId := r.PathValue("id")
	database := db.Shared()
	tags, err := db.GetAgentTags(database, agentId)
	if err != nil {
		logs.WriteLogFile("AgentTagsListHandler: DB query error: " + err.Error())
		http.Error(w, "DB query error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(tags)
}

// PUT /api/v1/agents/{id}/tags : adds a value to a key tag for an agent
func AgentTagsSetHandler(w http.ResponseWriter, r *http.Request) {
	agentId := r.PathValue("id")
	database := db.Shared()
	if !auth.IsAdmin(r, database) {
		http.Error(w, "Forbidden: admin only", http.StatusForbidden)
		return
	}
	var req struct {
		Key            string `json:"key"`
		Value          string `json:"value"`
		ConfirmOverlap bool   `json:"confirm_overlap"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Key == "" || req.Value == "" {
		if err != nil {
			logs.WriteLogFile("AgentTagsSetHandler: Invalid key/value: " + err.Error())
		} else {
			logs.WriteLogFile("AgentTagsSetHandler: Invalid key/value: missing key or value")
		}
		http.Error(w, "Invalid key/value", http.StatusBadRequest)
		return
	}
	// SEC2/F31 — refuse a tag that would make the node match rules of two rings,
	// unless the operator explicitly confirms the overlap (409 otherwise).
	if !assertTagOverlapForAgent(w, database, agentId, req.Key, req.Value, req.ConfirmOverlap) {
		return
	}
	// Capture the previous values of this tag key so the audit records the
	// before/after state, with emphasis on the "environment" tag.
	prev := tagValuesForAudit(database, agentId, req.Key)
	// Resolve the node's current group before the change, so a group move
	// triggered by the tag change can be detected afterwards.
	before, _ := db.ResolveAgentGroup(database, agentId)
	beforeQuarantined := db.IsAgentQuarantined(database, agentId)
	if err := db.SetAgentTag(database, global.AppConfig.Database.Driver, agentId, req.Key, req.Value); err != nil {
		logs.WriteLogFile("AgentTagsSetHandler: DB update error: " + err.Error())
		http.Error(w, "DB update error: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// F1 — every tag writer applies the same effects: refresh membership, mark
	// the config stale, and recompile a node that just left quarantine.
	applyTagChangeEffects(database, agentId, beforeQuarantined)
	_ = db.InsertAuditBeforeAfter(database, global.AppConfig.Database.Driver, currentUserEmail(r, database),
		"tag.set", "agent",
		fmt.Sprintf("Set tag %s=%s on agent %s (previous: %s)", req.Key, req.Value, agentId, prev),
		prev, req.Value, auth.ClientIP(r, global.AppConfig.WebUI.TrustedProxies))
	if req.ConfirmOverlap {
		auditTagOverlapConfirm(r, database, agentId, req.Key, req.Value)
	}
	detectAgentGroupMove(database, agentId, currentUserEmail(r, database), auth.ClientIP(r, global.AppConfig.WebUI.TrustedProxies), "tag.set", before)
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /api/v1/agents/{id}/tags : removes a specific tag value (key/value) or all tags
func AgentTagsDeleteHandler(w http.ResponseWriter, r *http.Request) {
	agentId := r.PathValue("id")
	database := db.Shared()
	if !auth.IsAdmin(r, database) {
		http.Error(w, "Forbidden: admin only", http.StatusForbidden)
		return
	}
	key := r.URL.Query().Get("key")
	value := r.URL.Query().Get("value")

	if key == "" || value == "" {
		var req struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err == nil {
			key = req.Key
			value = req.Value
		} else if err != io.EOF {
			logs.WriteLogFile("AgentTagsDeleteHandler: Invalid payload: " + err.Error())
			http.Error(w, "Invalid key/value", http.StatusBadRequest)
			return
		}
	}

	if key != "" || value != "" {
		if key == "" || value == "" {
			logs.WriteLogFile("AgentTagsDeleteHandler: Invalid key/value: missing key or value")
			http.Error(w, "Invalid key/value", http.StatusBadRequest)
			return
		}
		prev := tagValuesForAudit(database, agentId, key)
		before, _ := db.ResolveAgentGroup(database, agentId)
		beforeQuarantined := db.IsAgentQuarantined(database, agentId)
		if err := db.DeleteAgentTag(database, agentId, key, value); err != nil {
			logs.WriteLogFile("AgentTagsDeleteHandler: DB delete error: " + err.Error())
			http.Error(w, "DB update error: "+err.Error(), http.StatusInternalServerError)
			return
		}
		// F1 — same effects as every other tag writer (see applyTagChangeEffects).
		applyTagChangeEffects(database, agentId, beforeQuarantined)
		_ = db.InsertAuditBeforeAfter(database, global.AppConfig.Database.Driver, currentUserEmail(r, database),
			"tag.delete", "agent",
			fmt.Sprintf("Delete tag %s=%s on agent %s (previous: %s)", key, value, agentId, prev),
			prev, "(removed)", auth.ClientIP(r, global.AppConfig.WebUI.TrustedProxies))
		detectAgentGroupMove(database, agentId, currentUserEmail(r, database), auth.ClientIP(r, global.AppConfig.WebUI.TrustedProxies), "tag.delete", before)
	} else {
		prev := allTagsForAudit(database, agentId)
		before, _ := db.ResolveAgentGroup(database, agentId)
		beforeQuarantined := db.IsAgentQuarantined(database, agentId)
		if err := db.DeleteAllAgentTags(database, agentId); err != nil {
			logs.WriteLogFile("AgentTagsDeleteHandler: DB delete-all error: " + err.Error())
			http.Error(w, "DB update error: "+err.Error(), http.StatusInternalServerError)
			return
		}
		// F1 — same effects as every other tag writer (see applyTagChangeEffects).
		applyTagChangeEffects(database, agentId, beforeQuarantined)
		_ = db.InsertAuditBeforeAfter(database, global.AppConfig.Database.Driver, currentUserEmail(r, database),
			"tag.delete", "agent",
			fmt.Sprintf("Delete all tags on agent %s (previous: %s)", agentId, prev),
			prev, "(removed)", auth.ClientIP(r, global.AppConfig.WebUI.TrustedProxies))
		detectAgentGroupMove(database, agentId, currentUserEmail(r, database), auth.ClientIP(r, global.AppConfig.WebUI.TrustedProxies), "tag.delete", before)
	}
	w.WriteHeader(http.StatusNoContent)
}

// refreshAgentAfterTagWrite refreshes the node's membership/quarantine cache and
// marks its configuration stale. It is the shared core of applyTagChangeEffects,
// split out so the bulk path can refresh and then batch the recompile step
// instead of firing one compile per released node (F1).
func refreshAgentAfterTagWrite(database *sql.DB, agentID string) {
	_ = db.RefreshAgentMembershipCache(database, agentID)
	_, _ = database.Exec(`UPDATE agents SET needs_recompile = 1 WHERE agent_id = ?`, agentID)
}

// applyTagChangeEffects is the single place that runs after any tag write on a
// registered node: refresh membership/quarantine, mark the config stale, and
// compile a node that has just left quarantine (F1). Every tag writer must call
// it so no path can forget the effects (the bulk path previously skipped the
// refresh and the release, leaving a node stuck in quarantine / never compiled).
func applyTagChangeEffects(database *sql.DB, agentID string, wasQuarantined bool) {
	refreshAgentAfterTagWrite(database, agentID)
	releaseNodeAfterTagChange(database, agentID, wasQuarantined)
}

// releaseNodeAfterTagChange triggers an async recompile when a tag change released
// a node from quarantine (R16). A node that was quarantined (no tag) and now
// carries at least one tag must be recompiled before it can be served;
// needs_recompile is already set to 1 by the caller, but there is no background
// consumer of that flag, so the recompile has to be fired explicitly — exactly as
// the force path (groups_api.go) and the group-rule paths already do. If the node
// is still quarantined afterwards (e.g. delete-all removed its last tag) nothing
// is compiled: it is not served.
func releaseNodeAfterTagChange(database *sql.DB, agentId string, wasQuarantined bool) {
	if !wasQuarantined {
		return
	}
	if db.IsAgentQuarantined(database, agentId) {
		return
	}
	var nodeName string
	_ = database.QueryRow(`SELECT COALESCE(node_name, '') FROM agents WHERE agent_id = ?`, agentId).Scan(&nodeName)
	TriggerNodeRecompileAsync(agentId, nodeName)
}
