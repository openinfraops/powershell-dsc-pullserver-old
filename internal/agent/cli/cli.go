// Package cli implements the dsc-agent subcommands: run, enroll, install,
// uninstall, status, diagnose, config, lcm, version. WP1 ships config, enroll
// and version; the rest arrive with later work packages.
package cli

import (
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/enrolment"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// pendingKeyName is the name of the DPAPI-protected pending registration key
// file, stored next to the config (inside the agent state directory).
const pendingKeyName = "pending-registration.key"

// App carries the dependencies the CLI needs, all injectable for tests.
type App struct {
	Stdout     io.Writer
	Stderr     io.Writer
	ConfigPath string
	Stdin      io.Reader

	// Enrolment returns a store bound to the current config directory.
	Enrolment func() *enrolment.Store
	// Env/SetEnv read/clear environment variables (used to clear DSC_AGENT_KEY).
	Env    func(string) string
	SetEnv func(string) error
	// ReadFile/RemoveFile are used for the one-shot --key-file.
	ReadFile   func(string) ([]byte, error)
	RemoveFile func(string) error
	// Executable returns the absolute path to the running dsc-agent binary.
	Executable func() (string, error)
}

// NewApp returns an App wired to the real environment.
func NewApp(configPath string) *App {
	return &App{
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
		Stdin:      os.Stdin,
		ConfigPath: configPath,
		Env:        os.Getenv,
		SetEnv:     os.Unsetenv,
		ReadFile:   os.ReadFile,
		RemoveFile: os.Remove,
		Executable: os.Executable,
	}
}

// resolution returns a default enrolment store for the config path.
func (a *App) enrolmentStore() *enrolment.Store {
	if a.Enrolment != nil {
		return a.Enrolment()
	}
	dir := filepath.Dir(a.ConfigPath)
	cfg := config.Default()
	return enrolment.NewStore(filepath.Join(dir, pendingKeyName), enrolment.NewMachineProtector(), time.Duration(cfg.EnrolmentTimeoutHours)*time.Hour)
}

// stateStore returns a state store bound to the config directory.
func (a *App) stateStore() *state.Store {
	return state.NewStore(statePath(a.ConfigPath))
}

// statePath is the state file path next to the config (the agent data dir).
func statePath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "state.json")
}
