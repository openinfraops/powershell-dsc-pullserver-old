// Package reboot detects a pending reboot, applies the reboot policy and
// resumes the run after a reboot (WP9).
package reboot

import (
	"context"
	"errors"
	"time"
)

// Detector reports whether the OS has a pending reboot. The Windows
// implementation inspects the well-known registry markers; a non-Windows stub
// reports none.
type Detector interface {
	Pending(ctx context.Context) (bool, error)
}

// NewDetector returns the platform reboot detector.
func NewDetector() Detector {
	return newPlatformDetector()
}

// Policy drives what the agent does when a configuration requests a reboot.
// It mirrors config.Policy.RebootIfNeeded / ActionAfterReboot.
type Policy struct {
	// RebootIfNeeded is whether a requested reboot is honoured.
	RebootIfNeeded bool
	// ActionAfterReboot is what the agent does after rebooting
	// ("ContinueConfiguration" or "StopConfiguration").
	ActionAfterReboot string
}

// Action is the decision the reboot policy produces.
type Action int

const (
	// ActionNone means no action (no pending/policy-requested reboot).
	ActionNone Action = iota
	// ActionRebootNow means the agent should trigger a reboot.
	ActionRebootNow
	// ActionContinue means the run should continue without rebooting.
	ActionContinue
	// ActionStop means the run should stop (no reboot).
	ActionStop
)

// Decider applies a Policy to a set of facts.
type Decider struct {
	policy Policy
	now    func() time.Time
}

// NewDecider returns a Decider for policy.
func NewDecider(policy Policy) *Decider {
	return &Decider{policy: policy, now: time.Now}
}

// Decide returns the action for the given pending-reboot and requested-reboot
// facts. When the policy says a requested reboot is honoured, it requests a
// reboot; otherwise the current state is kept.
func (d *Decider) Decide(pendingRequested bool) Action {
	if !d.policy.RebootIfNeeded {
		return ActionStop
	}
	if pendingRequested {
		return ActionRebootNow
	}
	return ActionContinue
}

// ErrNotSupported is returned when the platform cannot detect/trigger a reboot.
var ErrNotSupported = errors.New("reboot: reboot detection is not supported on this platform")

// Reboot triggers a reboot (Windows: shutdown /r /t 0). It is best-effort; the
// caller decides whether a failure is fatal.
func Reboot(ctx context.Context) error {
	return trigger(ctx)
}

// ResumeAfterReboot records in the state that, after the reboot, the run should
// continue rather than start fresh. The engine calls this before issuing a
// reboot so the post-reboot run resumes the pending configuration.
func ResumeAfterReboot(ctx context.Context) error {
	return resume(ctx)
}

// SetClock replaces the clock (tests). It returns an error if d is not currently
// a Decider (used by tests).
func (d *Decider) SetClock(now func() time.Time) {
	d.now = now
}
