package lcm

import (
	"encoding/json"
	"testing"
)

// TestDefault validates the neutral model defaults.
func TestDefault(t *testing.T) {
	d := Default()
	if d.ConfigurationMode != "ApplyAndMonitor" {
		t.Fatalf("mode = %q", d.ConfigurationMode)
	}
	if d.RefreshMode != "Pull" {
		t.Fatalf("refresh = %q", d.RefreshMode)
	}
	if d.RefreshIntervalMinutes != 30 || d.ConsistencyIntervalMinutes != 15 {
		t.Fatalf("intervals = %d/%d", d.RefreshIntervalMinutes, d.ConsistencyIntervalMinutes)
	}
}

func TestValidMode(t *testing.T) {
	for _, m := range []string{"ApplyOnly", "ApplyAndMonitor", "ApplyAndAutoCorrect"} {
		if !ValidMode(m) {
			t.Fatalf("ValidMode(%q) = false", m)
		}
	}
	if ValidMode("ApplyAndMonitorX") {
		t.Fatalf("ValidMode should be false for unknown mode")
	}
}

func TestNeutralisedModeConstant(t *testing.T) {
	if NeutralisedMode != "ApplyOnly" {
		t.Fatalf("NeutralisedMode = %q, want ApplyOnly", NeutralisedMode)
	}
}

// TestSettingsRoundTrip ensures the JSON model round-trips (used by the config
// show command).
func TestSettingsRoundTrip(t *testing.T) {
	orig := Settings{
		ConfigurationMode:          "ApplyAndMonitor",
		RefreshMode:                "Pull",
		RefreshIntervalMinutes:     30,
		ConsistencyIntervalMinutes: 15,
		RebootNodeIfNeeded:         true,
	}
	data, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got Settings
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.ConfigurationMode != orig.ConfigurationMode || got.RefreshMode != orig.RefreshMode {
		t.Fatalf("round-trip mismatch: %+v", got)
	}
}

func TestNeutralMode(t *testing.T) {
	n := NeutralMode("thumb")
	if n.RefreshMode != "Push" {
		t.Fatalf("NeutralMode RefreshMode = %q, want Push", n.RefreshMode)
	}
	if n.ConfigurationMode != "ApplyOnly" {
		t.Fatalf("NeutralMode ConfigurationMode = %q, want ApplyOnly", n.ConfigurationMode)
	}
	if n.RebootNodeIfNeeded {
		t.Fatalf("NeutralMode must not reboot on its own")
	}
	if n.CertificateID != "thumb" {
		t.Fatalf("NeutralMode CertificateID = %q, want thumb", n.CertificateID)
	}
}

func TestIsNeutral(t *testing.T) {
	cases := []struct {
		name string
		s    Settings
		cert string
		want bool
	}{
		{"matches", Settings{RefreshMode: "Push", ConfigurationMode: "ApplyOnly", CertificateID: "t"}, "t", true},
		{"pull not neutral", Settings{RefreshMode: "Pull", ConfigurationMode: "ApplyOnly", CertificateID: "t"}, "t", false},
		{"monitor not neutral", Settings{RefreshMode: "Push", ConfigurationMode: "ApplyAndMonitor", CertificateID: "t"}, "t", false},
		{"different cert not neutral", Settings{RefreshMode: "Push", ConfigurationMode: "ApplyOnly", CertificateID: "x"}, "t", false},
		{"empty refresh neutral", Settings{RefreshMode: "", ConfigurationMode: "ApplyOnly", CertificateID: "t"}, "t", true},
		{"empty config neutral", Settings{RefreshMode: "Push", ConfigurationMode: "", CertificateID: "t"}, "t", true},
		{"empty cert tolerated", Settings{RefreshMode: "Push", ConfigurationMode: "ApplyOnly", CertificateID: ""}, "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsNeutral(c.s, c.cert); got != c.want {
				t.Fatalf("IsNeutral(%+v, %q) = %v, want %v", c.s, c.cert, got, c.want)
			}
		})
	}
}

func TestSettingsFromJSON(t *testing.T) {
	got := settingsFromJSON(map[string]any{
		"AgentId":                    "11111111-1111-1111-1111-111111111111",
		"NodeName":                   "node1",
		"LCMVersion":                 "2.0",
		"CertificateID":              "ab12",
		"ConfigurationMode":          "ApplyOnly",
		"RefreshMode":                "Push",
		"RefreshIntervalMinutes":     float64(30),
		"ConsistencyIntervalMinutes": float64(15),
		"RebootNodeIfNeeded":         false,
		"StatusRetentionTimeInDays":  float64(10),
	})
	if got.AgentId != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("AgentId = %q", got.AgentId)
	}
	if got.ConfigurationMode != "ApplyOnly" || got.RefreshMode != "Push" {
		t.Fatalf("mode/refresh = %q/%q", got.ConfigurationMode, got.RefreshMode)
	}
	if got.RefreshIntervalMinutes != 30 || got.StatusRetentionTimeInDays != 10 {
		t.Fatalf("intervals = %d/%d", got.RefreshIntervalMinutes, got.StatusRetentionTimeInDays)
	}
}

func TestSettingsFromJSONSnakeCase(t *testing.T) {
	got := settingsFromJSON(map[string]any{
		"agent_id":           "11111111-1111-1111-1111-111111111111",
		"configuration_mode": "ApplyOnly",
		"refresh_mode":       "Push",
	})
	if got.AgentId != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("AgentId = %q", got.AgentId)
	}
	if got.ConfigurationMode != "ApplyOnly" || got.RefreshMode != "Push" {
		t.Fatalf("mode/refresh = %q/%q", got.ConfigurationMode, got.RefreshMode)
	}
}
