package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// runLcm exposes the LCM management subcommands: show, neutralise and restore.
// It wraps the lcm.Manager (Windows PowerShell on Windows; unsupported stub
// elsewhere) so an operator can inspect or take over the local LCM.
//
// Neutralise persists the previous LCM settings in the state file before
// changing anything, and restore reapplies those persisted settings, so restore
// works after a restart or crash and even when the server is unreachable (WP8,
// review F6).
func (a *App) runLcm(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(a.Stderr, "usage: dsc-agent lcm <show|neutralise|restore>")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	m := a.lcmManager()
	switch args[0] {
	case "show":
		s, err := m.Read(ctx)
		if err != nil {
			a.errorf("lcm show: %v", err)
			return 1
		}
		data, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			a.errorf("lcm show: %v", err)
			return 1
		}
		fmt.Fprintln(a.Stdout, string(data))
		return 0
	case "neutralise":
		certID, err := a.currentCertID()
		if err != nil {
			a.errorf("lcm neutralise: read agent certificate: %v", err)
			return 1
		}
		if err := a.neutraliseLCM(ctx, certID); err != nil {
			a.errorf("lcm neutralise: %v", err)
			return 1
		}
		fmt.Fprintln(a.Stdout, "LCM neutralised")
		return 0
	case "restore":
		st, err := a.stateStore().Load()
		if err != nil {
			a.errorf("lcm restore: load state: %v", err)
			return 1
		}
		if st.LCMPrevious == nil {
			a.errorf("lcm restore: no previous LCM settings recorded; nothing to restore")
			return 1
		}
		if err := m.Restore(ctx, *st.LCMPrevious); err != nil {
			a.errorf("lcm restore: %v", err)
			return 1
		}
		_ = a.stateStore().Update(func(s *state.State) error { s.LCMPrevious = nil; return nil })
		fmt.Fprintln(a.Stdout, "LCM restored")
		return 0
	default:
		fmt.Fprintln(a.Stderr, "usage: dsc-agent lcm <show|neutralise|restore>")
		return 2
	}
}
