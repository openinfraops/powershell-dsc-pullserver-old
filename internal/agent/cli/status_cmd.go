package cli

import (
	"fmt"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// runStatus prints the agent state read from the state file.
func (a *App) runStatus(args []string) int {
	st, err := a.stateStore().Load()
	if err != nil {
		a.errorf("status: %v", err)
		return 1
	}
	fmt.Fprintf(a.Stdout, "enrollment: %s\n", st.Enrolment)
	fmt.Fprintf(a.Stdout, "enrolled: %v\n", st.Enrolled)
	if st.AgentID != "" {
		fmt.Fprintf(a.Stdout, "agent_id: %s\n", st.AgentID)
	}
	if st.AppliedChecksum != "" {
		fmt.Fprintf(a.Stdout, "applied_checksum: %s\n", st.AppliedChecksum)
	}
	if st.ConfigHash != "" {
		fmt.Fprintf(a.Stdout, "config_hash: %s\n", st.ConfigHash)
	}
	fmt.Fprintf(a.Stdout, "last_run: %s\n", formatLastRun(st.LastRun))
	return 0
}

func formatLastRun(r state.RunInfo) string {
	if r.Start.IsZero() && r.End.IsZero() {
		return "none"
	}
	result := r.Result
	if result == "" {
		result = "unknown"
	}
	return fmt.Sprintf("%s %s -> %s (%s)", r.Type, r.Start.UTC().Format(time.RFC3339), result, r.End.UTC().Format(time.RFC3339))
}
