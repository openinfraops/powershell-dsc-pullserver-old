package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/lcm"
)

// runLcm exposes the LCM management subcommands: show, neutralise and restore.
// It wraps the lcm.Manager (Windows PowerShell on Windows; unsupported stub
// elsewhere) so an operator can inspect or take over the local LCM.
func (a *App) runLcm(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(a.Stderr, "usage: dsc-agent lcm <show|neutralise|restore>")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	m := lcm.NewManager()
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
		if err := m.Neutralise(ctx); err != nil {
			a.errorf("lcm neutralise: %v", err)
			return 1
		}
		fmt.Fprintln(a.Stdout, "LCM neutralised")
		return 0
	case "restore":
		if err := m.Restore(ctx); err != nil {
			a.errorf("lcm restore: %v", err)
			return 1
		}
		fmt.Fprintln(a.Stdout, "LCM restored")
		return 0
	default:
		fmt.Fprintln(a.Stderr, "usage: dsc-agent lcm <show|neutralise|restore>")
		return 2
	}
}
