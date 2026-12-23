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
	"os"
	"time"
)

// Settings models the LCM settings the agent cares about. It is the neutral,
// platform-neutral representation so the model and the (WP8) logic can be
// tested without PowerShell.
type Settings struct {
	// AgentId is the LCM's node id (a GUID). The agent must register with the
	// same id as the LCM so the server finds the same node record (§5).
	AgentId string `json:"agent_id,omitempty"`
	// NodeName is the node name the LCM reports (the machine host name).
	NodeName string `json:"node_name,omitempty"`
	// LCMVersion is the real Windows PowerShell LCM version, sent in the
	// AgentInformation at registration (never the agent version, WP4).
	LCMVersion string `json:"lcm_version,omitempty"`
	// CertificateID is the thumbprint of the certificate the LCM uses to decrypt
	// credentials. The neutral state keeps it pointing at the agent certificate.
	CertificateID string `json:"certificate_id,omitempty"`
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

// NeutralRefreshMode is the refresh mode set while the agent owns the node.
// VERIFY(F6): `RefreshMode = Disabled` may refuse `Start-DscConfiguration`; the
// candidate that keeps an apply working is `Push` (brief WP8).
const NeutralRefreshMode = "Push"

// Manager reads and mutates the LCM settings. The real implementation runs
// PowerShell on Windows; a stub is compiled elsewhere (or on other platforms).
type Manager interface {
	// Read returns the current LCM settings.
	Read(ctx context.Context) (Settings, error)
	// Neutralise turns off the LCM's own pull/apply so the agent is the sole
	// actor. It must be idempotent: if the LCM is already neutral it is a no-op.
	// certificateID is the agent certificate thumbprint the neutral state keeps
	// pointing the LCM at (so it can still decrypt credentials).
	Neutralise(ctx context.Context, certificateID string) error
	// Restore reapplies the settings captured before neutralising. prev comes
	// from the persisted state file so restore works after a restart or crash,
	// and even when the server is unreachable (§7.7).
	Restore(ctx context.Context, prev Settings) error
}

// NeutralMode returns the Settings the agent forces while it owns the node
// (WP8): an inert LCM that no longer pulls or does consistency checks, that
// never reboots on its own, but that keeps the agent certificate so it can
// decrypt credentials. VERIFY(F6): the exact fields that make the LCM inert
// while `Start-DscConfiguration` still works.
func NeutralMode(certificateID string) Settings {
	return Settings{
		ConfigurationMode:  NeutralisedMode,
		RefreshMode:        NeutralRefreshMode,
		RebootNodeIfNeeded: false,
		CertificateID:      certificateID,
	}
}

// IsNeutral reports whether s is at (or transitively equivalent to) the agent's
// neutral mode, so Neutralise is idempotent and the service can detect that the
// LCM was put back into a pull mode by someone else (WP8: report, do not fight).
func IsNeutral(s Settings, certificateID string) bool {
	if s.RefreshMode != "" && s.RefreshMode != NeutralRefreshMode {
		return false
	}
	if s.ConfigurationMode != "" && s.ConfigurationMode != NeutralisedMode {
		return false
	}
	// Either refresh mode was already cleared (empty) or it matches; a non-empty
	// configuration mode must be ApplyOnly, and a non-empty certificate id must
	// still point at the agent certificate.
	if s.CertificateID != "" && certificateID != "" && s.CertificateID != certificateID {
		return false
	}
	return true
}

// NewManager returns the platform manager. On Windows it shells to PowerShell;
// elsewhere it returns an unsupported error.
func NewManager() Manager {
	return newPlatformManager()
}

// scriptDir is the directory the embedded LCM scripts are written to before
// execution (review S2). It defaults to the OS temp dir; the agent must point it
// at its protected directory with SetScriptDir so a local user cannot replace a
// script between verification and execution.
var scriptDir = os.TempDir()

// SetScriptDir configures the directory the LCM scripts are written to before
// execution. It must be the agent's protected directory (review S2).
func SetScriptDir(dir string) {
	if dir != "" {
		scriptDir = dir
	}
}

// ErrUnsupported is returned when LCM management is not available on the
// current platform (e.g. the Linux stub).
var ErrUnsupported = fmt.Errorf("lcm: LCM management is not supported on this platform")

// Embedded script names used by the platform manager (WP6). They must match the
// Path registered in the scripts package.
const (
	getLcmSettingsScript  = "get-lcm-settings"
	setLcmAgentModeScript = "set-lcm-agent-mode"
	restoreLcmModeScript  = "restore-lcm-mode"
	newAgentCertScript    = "new-agent-certificate"
)

// settingsFromJSON converts a script's JSON object (map[string]any) into a
// Settings. It is case-insensitive over the Settings JSON tags so the scripts
// may emit either PascalCase (as Get-DscLocalConfigurationManager does) or the
// snake_case tags.
func settingsFromJSON(v map[string]any) Settings {
	str := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := v[k].(string); ok && s != "" {
				return s
			}
		}
		return ""
	}
	bl := func(keys ...string) bool {
		for _, k := range keys {
			if b, ok := v[k].(bool); ok {
				return b
			}
		}
		return false
	}
	inum := func(keys ...string) int {
		for _, k := range keys {
			if f, ok := v[k].(float64); ok {
				return int(f)
			}
		}
		return 0
	}
	return Settings{
		AgentId:                    str("AgentId", "agent_id"),
		NodeName:                   str("NodeName", "node_name"),
		LCMVersion:                 str("LCMVersion", "lcm_version"),
		CertificateID:              str("CertificateID", "certificate_id"),
		ConfigurationMode:          str("ConfigurationMode", "configuration_mode"),
		RefreshMode:                str("RefreshMode", "refresh_mode"),
		RefreshIntervalMinutes:     inum("RefreshIntervalMinutes", "refresh_interval_minutes"),
		ConsistencyIntervalMinutes: inum("ConsistencyIntervalMinutes", "consistency_interval_minutes"),
		RebootNodeIfNeeded:         bl("RebootNodeIfNeeded", "reboot_node_if_needed"),
		ConfigurationRepositoryWeb: str("ConfigurationRepositoryWeb", "configuration_repository_web"),
		ReportServerWeb:            str("ReportServerWeb", "report_server_web"),
		StatusRetentionTimeInDays:  inum("StatusRetentionTimeInDays", "status_retention_time_in_days"),
	}
}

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
