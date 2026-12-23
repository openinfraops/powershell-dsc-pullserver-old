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
