package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/certstore"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/installer"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// runInstall installs the DscAgent service. On a non-Windows build it reports
// that it is unsupported.
func (a *App) runInstall(args []string) int {
	exe, err := a.Executable()
	if err != nil {
		a.errorf("install: %v", err)
		return 1
	}
	// Write the default configuration template only when none exists (brief
	// WP11 / V-037); never overwrite an operator's config. The agent must be
	// installable before the operator supplies the real server_url.
	created, err := config.EnsureDefaultConfig(a.ConfigPath)
	if err != nil {
		a.errorf("install: write default config: %v", err)
		return 1
	}
	if created {
		fmt.Fprintf(a.Stdout, "wrote default config %s (edit server_url before enrolling)\n", a.ConfigPath)
	} else {
		fmt.Fprintf(a.Stdout, "config %s already exists\n", a.ConfigPath)
	}
	if err := installer.Install(a.installOptions(exe)); err != nil {
		a.errorf("install: %v", err)
		return 1
	}
	fmt.Fprintln(a.Stdout, "service installed")
	return 0
}

// runUninstall removes the DscAgent service, keeping data unless --purge. It
// restores the LCM to its previous settings before removing the service unless
// --keep-lcm-neutral is given (the brief: uninstall reverts the neutralisation),
// and removes the agent certificate only with --remove-cert.
func (a *App) runUninstall(args []string) int {
	purge := false
	keepNeutral := false
	removeCert := false
	for _, arg := range args {
		switch arg {
		case "--purge":
			purge = true
		case "--keep-lcm-neutral":
			keepNeutral = true
		case "--remove-cert":
			removeCert = true
		}
	}

	// Restore the LCM before removing the service, unless the operator asked to
	// keep it neutral. Failure to restore is a warning, not a hard stop: the
	// service must still be removable (WP4.8 / brief §7.7).
	if !keepNeutral {
		if err := a.restoreLCMBestEffort(); err != nil {
			a.errorf("uninstall: restore lcm: %v (continuing)", err)
		}
	}

	if removeCert {
		if err := a.removeCert(); err != nil {
			a.errorf("uninstall: remove cert: %v (continuing)", err)
		}
	}

	exe, err := a.Executable()
	if err != nil {
		a.errorf("uninstall: %v", err)
		return 1
	}
	if err := installer.Uninstall(a.installOptions(exe), purge); err != nil {
		a.errorf("uninstall: %v", err)
		return 1
	}
	fmt.Fprintln(a.Stdout, "service uninstalled")
	return 0
}

// restoreLCMBestEffort re-applies the persisted previous LCM settings, then
// clears them. It is a no-op (no error) when there is nothing recorded. It is
// used by uninstall to reverse the neutralisation (WP8, review F6).
func (a *App) restoreLCMBestEffort() error {
	st, err := a.stateStore().Load()
	if err != nil {
		return fmt.Errorf("load state: %w", err)
	}
	if st.LCMPrevious == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := a.lcmManager().Restore(ctx, *st.LCMPrevious); err != nil {
		return fmt.Errorf("restore lcm: %w", err)
	}
	_ = a.stateStore().Update(func(s *state.State) error { s.LCMPrevious = nil; return nil })
	return nil
}

// removeCert deletes the agent certificate identity (best-effort).
func (a *App) removeCert() error {
	dir := filepath.Join(filepath.Dir(a.ConfigPath), "certs")
	certs := certstore.NewStore(dir, hostname(), 2048, 365*24*time.Hour, 30)
	return certs.Remove()
}

// installOptions builds the installer options from the config path and exe.
func (a *App) installOptions(exe string) installer.Options {
	dataDir := filepath.Dir(a.ConfigPath)
	return installer.Options{
		ExePath:    exe,
		ConfigPath: a.ConfigPath,
		ProgramDir: installer.DefaultProgramDir,
		DataDir:    dataDir,
		WorkDir:    filepath.Join(dataDir, "work"),
		LogDir:     filepath.Join(dataDir, "logs"),
	}
}
