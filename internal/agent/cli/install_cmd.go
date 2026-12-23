package cli

import (
	"fmt"
	"path/filepath"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/installer"
)

// runInstall installs the DscAgent service. On a non-Windows build it reports
// that it is unsupported.
func (a *App) runInstall(args []string) int {
	exe, err := a.Executable()
	if err != nil {
		a.errorf("install: %v", err)
		return 1
	}
	if err := installer.Install(a.installOptions(exe)); err != nil {
		a.errorf("install: %v", err)
		return 1
	}
	fmt.Fprintln(a.Stdout, "service installed")
	return 0
}

// runUninstall removes the DscAgent service, keeping data unless --purge.
func (a *App) runUninstall(args []string) int {
	purge := false
	for _, arg := range args {
		if arg == "--purge" {
			purge = true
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
