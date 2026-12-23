package report

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestMapPopulatesWireReport(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	end := start.Add(time.Minute)
	rep := Map(Result{
		JobId:           "job-1",
		OperationType:   "Consistency",
		Status:          StatusInDesiredState,
		RebootRequested: false,
		Errors:          nil,
	}, "web", "ABC123", start, end)

	if rep.JobId != "job-1" {
		t.Fatalf("JobId = %q", rep.JobId)
	}
	if rep.Status != StatusInDesiredState {
		t.Fatalf("Status = %q", rep.Status)
	}
	if rep.RefreshMode != "Pull" {
		t.Fatalf("RefreshMode = %q", rep.RefreshMode)
	}
	if rep.ReportFormatVersion != "2.0" {
		t.Fatalf("ReportFormatVersion = %q", rep.ReportFormatVersion)
	}
	if rep.RebootRequested {
		t.Fatalf("RebootRequested = true, want false")
	}
	if len(rep.AdditionalData) != 2 {
		t.Fatalf("AdditionalData len = %d, want 2", len(rep.AdditionalData))
	}
	// The applied checksum and config name must be present.
	var foundChecksum, foundConfig bool
	for _, kv := range rep.AdditionalData {
		if kv.Key == "Checksum" && kv.Value == "ABC123" {
			foundChecksum = true
		}
		if kv.Key == "ConfigurationName" && kv.Value == "web" {
			foundConfig = true
		}
	}
	if !foundChecksum || !foundConfig {
		t.Fatalf("missing additional data: checksum=%v config=%v", foundChecksum, foundConfig)
	}
}

func TestFromError(t *testing.T) {
	r := FromError("job-2", "Consistency", []string{"boom"})
	if r.Status != StatusFailed {
		t.Fatalf("Status = %q", r.Status)
	}
	if len(r.Errors) != 1 || r.Errors[0] != "boom" {
		t.Fatalf("Errors = %v", r.Errors)
	}
}

func TestWireReportJSONShape(t *testing.T) {
	rep := Map(Result{
		JobId:               "job-3",
		OperationType:       "Consistency",
		Status:              StatusSuccess,
		ReportFormatVersion: "2.0",
	}, "", "", time.Unix(0, 0), time.Unix(1, 0))
	data, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// The wire shape must use PascalCase keys (protocol-fixed).
	for _, key := range []string{`"JobId"`, `"Status"`, `"ReportFormatVersion"`, `"RebootRequested"`} {
		if !strings.Contains(string(data), key) {
			t.Fatalf("missing key %s in %s", key, string(data))
		}
	}
}
