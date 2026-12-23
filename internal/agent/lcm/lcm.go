// Package lcm reads the LCM settings, neutralises it and restores it (WP8).
//
// "Neutralising" the LCM means turning off its own pull/apply behaviour so the
// dsc-agent becomes the sole actor: the agent stops the LCM's
// ConfigurationRepositoryWeb / ReportServerWeb registration and disables its
// automatic refresh, without deleting the node's existing configuration. The
// original settings are captured and later restored by Restore.
package lcm

import (
	"context"
	"fmt"
	"time"
)

// Settings models the LCM settings the agent cares about. It is the neutral,
// platform-neutral representation so the model and the (WP8) logic can be
// tested without PowerShell.
type Settings struct {
	// ConfigurationMode is ApplyOnly / ApplyAndMonitor / ApplyAndAutoCorrect.
	ConfigurationMode string `json:"configuration_mode"`
	// RefreshMode is Push or Pull.
	RefreshMode string `json:"refresh_mode"`
	// RefreshIntervalMinutes is the LCM refresh period.
	RefreshIntervalMinutes int `json:"refresh_interval_minutes,omitempty"`
	// ConsistencyIntervalMinutes is the LCM consistency-check period.
	ConsistencyIntervalMinutes int `json:"consistency_interval_minutes,omitempty"`
	// RebootNodeIfNeeded is whether the LCM reboots when a config requests it.
	RebootNodeIfNeeded bool `json:"reboot_node_if_needed,omitempty"`
	// ConfigurationRepositoryWeb is the pull registration configuration name.
	ConfigurationRepositoryWeb string `json:"configuration_repository_web,omitempty"`
	// ReportServerWeb is the report server registration configuration name.
	ReportServerWeb string `json:"report_server_web,omitempty"`
	// StatusRetentionTimeInDays retains the LCM status history.
	StatusRetentionTimeInDays int `json:"status_retention_time_in_days,omitempty"`
}

// Default returns the model with the LCM defaults that the config policy mirrors.
func Default() Settings {
	return Settings{
		ConfigurationMode:          "ApplyAndMonitor",
		RefreshMode:                "Pull",
		RefreshIntervalMinutes:     30,
		ConsistencyIntervalMinutes: 15,
		StatusRetentionTimeInDays:  10,
	}
}

// NeutralisedMode is the configuration mode set while the agent owns the node.
const NeutralisedMode = "ApplyOnly"

// Manager reads and mutates the LCM settings. The real implementation runs
// PowerShell on Windows; a stub is compiled elsewhere (or on other platforms).
type Manager interface {
	// Read returns the current LCM settings.
	Read(ctx context.Context) (Settings, error)
	// Neutralise turns off the LCM's own pull/apply so the agent is the sole
	// actor. It must capture the previous settings for a later Restore.
	Neutralise(ctx context.Context) error
	// Restore reapplies the settings captured by Neutralise.
	Restore(ctx context.Context) error
}

// NewManager returns the platform manager. On Windows it shells to PowerShell;
// elsewhere it returns an unsupported error.
func NewManager() Manager {
	return newPlatformManager()
}

// ErrUnsupported is returned when LCM management is not available on the
// current platform (e.g. the Linux stub).
var ErrUnsupported = fmt.Errorf("lcm: LCM management is not supported on this platform")

// ValidMode reports whether mode is an accepted LCM configuration mode.
func ValidMode(mode string) bool {
	switch mode {
	case "ApplyOnly", "ApplyAndMonitor", "ApplyAndAutoCorrect":
		return true
	default:
		return false
	}
}

// ModifiedAt is a convenience timestamp helper for callers that record when the
// LCM was neutralised.
func ModifiedAt(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
