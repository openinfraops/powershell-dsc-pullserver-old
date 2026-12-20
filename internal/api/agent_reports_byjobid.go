package api

import (
	"encoding/json"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/schema"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/store"
	"log"
	"net/http"
)

// AgentReportsByJobIdHandler returns a specific report of an agent by JobId. The
// store is injected at route registration (OPT6/F24): the handler holds no sql.DB
// handle and runs no SQL of its own.
func AgentReportsByJobIdHandler(s *db.NodeStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		agentId := r.PathValue("id")
		jobId := r.PathValue("jobid")
		if agentId == "" || jobId == "" {
			http.Error(w, "Missing AgentId or JobId", http.StatusBadRequest)
			return
		}

		raw, err := s.GetReport(agentId, jobId)
		if err != nil {
			http.Error(w, "No report found", http.StatusNotFound)
			return
		}
		var report schema.DscReport
		if err := json.Unmarshal([]byte(raw), &report); err != nil {
			log.Printf("[API][REPORTS] Error parsing JSON: %v", err)
			http.Error(w, "Error parsing JSON", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(report)
	}
}
