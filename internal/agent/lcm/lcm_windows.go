//go:build windows

package lcm

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

// runFunc executes a PowerShell command and returns its stdout. It is injected so
// the neutralise/restore logic is testable without real PowerShell.
type runFunc func(ctx context.Context, ps string, script string) ([]byte, error)

// platformManager runs PowerShell to read and write LCM settings on Windows. The
// LCM is neutralised by setting RefreshMode=Push (so it no longer pulls) and
// ConfigurationMode=ApplyOnly, and the prior settings are captured for Restore.
type platformManager struct {
	ps       string
	run      runFunc
	captured Settings
}

func newPlatformManager() Manager {
	return &platformManager{ps: "powershell.exe", run: runPowerShell}
}

// runPowerShell executes ps -Command script and returns stdout.
func runPowerShell(ctx context.Context, ps, script string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, ps,
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return out, fmt.Errorf("lcm: powershell exited %d: %s", ee.ExitCode(), strings.TrimSpace(string(ee.Stderr)))
		}
		return out, fmt.Errorf("lcm: run powershell: %w", err)
	}
	return out, nil
}

// readScript returns the PowerShell that reads LCM settings as JSON.
const readScript = `
$l = Get-DscLocalConfigurationManager
[pscustomobject]@{
  ConfigurationMode = [string]$l.ConfigurationMode
  RefreshMode = [string]$l.RefreshMode
  RefreshIntervalMinutes = [int]$l.RefreshFrequencyMins
  ConsistencyIntervalMinutes = [int]$l.ConfigurationModeFrequencyMins
  RebootNodeIfNeeded = [bool]$l.RebootNodeIfNeeded
  ConfigurationRepositoryWeb = [string]$l.ConfigurationRepositoryWeb
  ReportServerWeb = [string]$l.ReportServerWeb
  StatusRetentionTimeInDays = [int]$l.StatusRetentionTimeInDays
} | ConvertTo-Json -Compress
`

// lcmJSON is the wire shape PowerShell returns from Get-DscLocalConfigurationManager
// (PascalCase field names). It is converted to Settings.
type lcmJSON struct {
	ConfigurationMode          string `json:"ConfigurationMode"`
	RefreshMode                string `json:"RefreshMode"`
	RefreshIntervalMinutes     int    `json:"RefreshIntervalMinutes"`
	ConsistencyIntervalMinutes int    `json:"ConsistencyIntervalMinutes"`
	RebootNodeIfNeeded         bool   `json:"RebootNodeIfNeeded"`
	ConfigurationRepositoryWeb string `json:"ConfigurationRepositoryWeb"`
	ReportServerWeb            string `json:"ReportServerWeb"`
	StatusRetentionTimeInDays  int    `json:"StatusRetentionTimeInDays"`
}

// read runs the read script and parses the JSON.
func (m *platformManager) read(ctx context.Context) (Settings, error) {
	out, err := m.run(ctx, m.ps, readScript)
	if err != nil {
		return Settings{}, err
	}
	var raw lcmJSON
	if err := json.Unmarshal(out, &raw); err != nil {
		return Settings{}, fmt.Errorf("lcm: parse LCM settings: %w", err)
	}
	return Settings{
		ConfigurationMode:          raw.ConfigurationMode,
		RefreshMode:                raw.RefreshMode,
		RefreshIntervalMinutes:     raw.RefreshIntervalMinutes,
		ConsistencyIntervalMinutes: raw.ConsistencyIntervalMinutes,
		RebootNodeIfNeeded:         raw.RebootNodeIfNeeded,
		ConfigurationRepositoryWeb: raw.ConfigurationRepositoryWeb,
		ReportServerWeb:            raw.ReportServerWeb,
		StatusRetentionTimeInDays:  raw.StatusRetentionTimeInDays,
	}, nil
}

// Read returns the current LCM settings.
func (m *platformManager) Read(ctx context.Context) (Settings, error) {
	return m.read(ctx)
}

// Neutralise captures the current settings and disables the LCM's own pull/apply
// by forcing RefreshMode=Push and ConfigurationMode=ApplyOnly.
func (m *platformManager) Neutralise(ctx context.Context) error {
	cur, err := m.read(ctx)
	if err != nil {
		return err
	}
	m.captured = cur
	const script = `
Set-DscLocalConfigurationManager -RefreshMode Push -ConfigurationMode ApplyOnly -Force
`
	if _, err := m.run(ctx, m.ps, script); err != nil {
		return fmt.Errorf("lcm: neutralise: %w", err)
	}
	return nil
}

// Restore reapplies the settings captured at Neutralise.
func (m *platformManager) Restore(ctx context.Context) error {
	if m.captured.ConfigurationMode == "" {
		return nil
	}
	c := m.captured
	script := fmt.Sprintf(`
Set-DscLocalConfigurationManager -RefreshMode %s -ConfigurationMode %s -Force
`, c.RefreshMode, c.ConfigurationMode)
	if _, err := m.run(ctx, m.ps, script); err != nil {
		return fmt.Errorf("lcm: restore: %w", err)
	}
	return nil
}
