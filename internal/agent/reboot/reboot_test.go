package reboot

import "testing"

func TestDecideHonoursReboot(t *testing.T) {
	d := NewDecider(Policy{RebootIfNeeded: true, ActionAfterReboot: "ContinueConfiguration"})
	if got := d.Decide(true); got != ActionRebootNow {
		t.Fatalf("Decide(true) = %v, want ActionRebootNow", got)
	}
	if got := d.Decide(false); got != ActionContinue {
		t.Fatalf("Decide(false) = %v, want ActionContinue", got)
	}
}

func TestDecideRefusesReboot(t *testing.T) {
	d := NewDecider(Policy{RebootIfNeeded: false})
	if got := d.Decide(true); got != ActionStop {
		t.Fatalf("Decide(true) with RebootIfNeeded=false = %v, want ActionStop", got)
	}
}

func TestActionConstants(t *testing.T) {
	if ActionNone != 0 || ActionRebootNow != 1 || ActionContinue != 2 || ActionStop != 3 {
		t.Fatalf("action constants changed: %d %d %d %d", ActionNone, ActionRebootNow, ActionContinue, ActionStop)
	}
}
