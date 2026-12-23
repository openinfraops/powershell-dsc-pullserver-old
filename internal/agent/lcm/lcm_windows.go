//go:build windows

package lcm

import (
	"context"
	"fmt"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/psrun"
)

// scriptRunner runs an embedded, hash-verified PowerShell script. It is
// satisfied by *psrun.Runner and injected so the Windows manager is testable.
type scriptRunner interface {
	Run(ctx context.Context, s psrun.Script) (psrun.Result, error)
}

// platformManager reads and mutates the LCM on Windows by running the embedded
// scripts. It never builds a PowerShell command string and never interpolates
// values into script text (review F6): values are passed as allow-listed
// arguments and the scripts write a compiled meta-configuration that is applied
// with `Set-DscLocalConfigurationManager -Path`.
type platformManager struct {
	run scriptRunner
}

func newPlatformManager() Manager {
	r := psrun.New(lcmScriptTimeout)
	r.SetScriptDir(scriptDir)
	return &platformManager{run: r}
}

// lcmScriptTimeout bounds one LCM script invocation. A meta-configuration
// compile + apply can be slow, so it is generous.
const lcmScriptTimeout = 5 * time.Minute

// normalize turns a psrun result's JSON object into Settings.
func (m *platformManager) read(ctx context.Context) (Settings, error) {
	res, err := m.run.Run(ctx, psrun.Script{Name: getLcmSettingsScript})
	if err != nil {
		return Settings{}, fmt.Errorf("lcm: read settings: %w", err)
	}
	return settingsFromJSON(res.Value), nil
}

// Read returns the current LCM settings (WP6 Get-LcmSettings.ps1).
func (m *platformManager) Read(ctx context.Context) (Settings, error) {
	return m.read(ctx)
}

// Neutralise makes the LCM inert for pulling/consistency (WP8). It is
// idempotent: if the LCM is already neutral (or there is nothing to change) it
// does not run PowerShell again.
func (m *platformManager) Neutralise(ctx context.Context, certificateID string) error {
	cur, err := m.read(ctx)
	if err != nil {
		return fmt.Errorf("lcm: neutralise: read: %w", err)
	}
	if IsNeutral(cur, certificateID) {
		return nil
	}
	neutral := NeutralMode(certificateID)
	if _, err := m.run.Run(ctx, psrun.Script{
		Name: setLcmAgentModeScript,
		Args: []string{
			"-RefreshMode", neutral.RefreshMode,
			"-ConfigurationMode", neutral.ConfigurationMode,
			"-RebootNodeIfNeeded", fmt.Sprintf("%v", neutral.RebootNodeIfNeeded),
			"-CertificateID", certificateID,
		},
	}); err != nil {
		return fmt.Errorf("lcm: neutralise: %w", err)
	}
	return nil
}

// Restore reapplies the settings captured before neutralising (from the state
// file). It works even when the server is unreachable (§7.7).
func (m *platformManager) Restore(ctx context.Context, prev Settings) error {
	if _, err := m.run.Run(ctx, psrun.Script{
		Name: restoreLcmModeScript,
		Args: []string{
			"-RefreshMode", prev.RefreshMode,
			"-ConfigurationMode", prev.ConfigurationMode,
			"-RebootNodeIfNeeded", fmt.Sprintf("%v", prev.RebootNodeIfNeeded),
			"-CertificateID", prev.CertificateID,
			"-ConfigurationRepositoryWeb", prev.ConfigurationRepositoryWeb,
			"-ReportServerWeb", prev.ReportServerWeb,
		},
	}); err != nil {
		return fmt.Errorf("lcm: restore: %w", err)
	}
	return nil
}
