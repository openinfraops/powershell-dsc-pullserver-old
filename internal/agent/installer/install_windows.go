//go:build windows

package installer

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/restrict"
)

// resetPeriod is one day in seconds: the service failure counter resets if the
// service has not failed for a day.
const resetPeriod = 86400

// Install creates or updates the DscAgent service and lays down the protected
// directories. It is idempotent: an existing service is reconfigured, not
// re-created. VERIFY(WP2): the service installs and runs on a real node, and
// the Event Log source renders event messages.
func Install(opts Options) error {
	if err := ensureDirs(opts); err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("install: connect SCM: %w", err)
	}
	defer m.Disconnect()

	cfg := serviceConfig(opts)
	s, err := m.OpenService(ServiceName)
	switch {
	case err == nil:
		defer s.Close()
		if err := s.UpdateConfig(cfg); err != nil {
			return fmt.Errorf("install: update service: %w", err)
		}
	case errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST):
		s, err = m.CreateService(ServiceName, opts.ExePath, cfg, RunArg)
		if err != nil {
			return fmt.Errorf("install: create service: %w", err)
		}
		defer s.Close()
	default:
		return fmt.Errorf("install: open service: %w", err)
	}

	if err := s.SetRecoveryActions(recoveryActions(), resetPeriod); err != nil {
		return fmt.Errorf("install: set recovery actions: %w", err)
	}

	// Register the Application event-log source with the binary as its message
	// file (Error + Warning + Info). If it is already registered, eventlog.Install
	// fails with "already exists"; treat it as a no-op by confirming Open works.
	if err := eventlog.Install(EventSource, opts.ExePath, false, uint32(eventlog.Error|eventlog.Warning|eventlog.Info)); err != nil {
		if l, _ := eventlog.Open(EventSource); l != nil {
			_ = l.Close()
		} else {
			return fmt.Errorf("install: register event log source: %w", err)
		}
	}
	return nil
}

// Uninstall stops and removes the service and its event-log source. Data is
// kept unless purge is true. VERIFY(WP2): uninstall is clean on a real node.
func Uninstall(opts Options, purge bool) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("uninstall: connect SCM: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(ServiceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		// Already absent; still remove the event source and data on purge.
		return cleanup(opts, purge)
	}
	if err != nil {
		return fmt.Errorf("uninstall: open service: %w", err)
	}
	defer s.Close()

	if st, err := s.Query(); err == nil && st.State != svc.Stopped {
		if _, err := s.Control(svc.Stop); err != nil {
			return fmt.Errorf("uninstall: stop service: %w", err)
		}
	}
	if err := s.Delete(); err != nil {
		return fmt.Errorf("uninstall: delete service: %w", err)
	}
	return cleanup(opts, purge)
}

// cleanup removes the event-log source and, on purge, the data directory.
func cleanup(opts Options, purge bool) error {
	// Removal of a missing event source is fine; other errors are best-effort
	// and must never block uninstall.
	if err := eventlog.Remove(EventSource); err != nil &&
		!errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		_ = err
	}
	if purge {
		if err := os.RemoveAll(opts.DataDir); err != nil {
			return fmt.Errorf("uninstall: purge data dir: %w", err)
		}
	}
	return nil
}

// ensureDirs creates and restricts the protected directories, then verifies the
// ACLs that were applied (read-back) so a failed/partial hardening is detected
// rather than assumed (WP11).
func ensureDirs(opts Options) error {
	for _, d := range []string{opts.ProgramDir, opts.DataDir, opts.WorkDir, opts.LogDir} {
		if d == "" {
			continue
		}
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("install: create %s: %w", d, err)
		}
		if err := restrict.Dir(d); err != nil {
			return fmt.Errorf("install: ACL %s: %w", d, err)
		}
		if err := restrict.VerifyDir(d); err != nil {
			return fmt.Errorf("install: verify ACL %s: %w", d, err)
		}
	}
	// The config file, when present, is hardened to SYSTEM + Administrators and
	// verified too (WP11 refines configs to Administrators read-only).
	if opts.ConfigPath != "" {
		if _, err := os.Stat(opts.ConfigPath); err == nil {
			if err := restrict.File(opts.ConfigPath); err != nil {
				return fmt.Errorf("install: ACL %s: %w", opts.ConfigPath, err)
			}
			if err := restrict.VerifyFile(opts.ConfigPath); err != nil {
				return fmt.Errorf("install: verify ACL %s: %w", opts.ConfigPath, err)
			}
		}
	}
	return nil
}

// serviceConfig builds the mgr service config.
func serviceConfig(opts Options) mgr.Config {
	return mgr.Config{
		DisplayName:      DisplayName,
		Description:      Description,
		StartType:        mgr.StartAutomatic,
		ErrorControl:     mgr.ErrorNormal,
		DelayedAutoStart: true,
		ServiceStartName: "LocalSystem",
		Dependencies:     []string{"Tcpip", "Dnscache"},
		SidType:          windows.SERVICE_SID_TYPE_UNRESTRICTED,
	}
}

// recoveryActions restarts the service after 1, 5 then 15 minutes.
func recoveryActions() []mgr.RecoveryAction {
	return []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: time.Minute},
		{Type: mgr.ServiceRestart, Delay: 5 * time.Minute},
		{Type: mgr.ServiceRestart, Delay: 15 * time.Minute},
	}
}
