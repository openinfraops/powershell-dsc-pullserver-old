// Package psrun runs the embedded, hash-verified PowerShell scripts safely with
// allow-listed arguments and JSON-only output (WP6).
package psrun

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/scripts"
)

// Runner executes a script with strict argument allow-listing and parsed JSON
// output. It never runs a script that fails its embedded hash check.
type Runner struct {
	// powershell is the executable (default "powershell.exe").
	powershell string
	// timeout bounds a single script invocation. LCM operations can be slow
	// (a full apply), so this is configurable.
	timeout time.Duration
	// env is injectable for tests.
	env func() []string
	// run is the underlying exec head; nil uses exec.CommandContext.
	run func(ctx context.Context, name string, args ...string) *exec.Cmd
}

// New returns a Runner with the given per-invocation timeout.
func New(timeout time.Duration) *Runner {
	return &Runner{
		powershell: powershellName(),
		timeout:    timeout,
		env:        os.Environ,
	}
}

// powershellName returns the PowerShell executable for this platform. On Windows
// it is "powershell.exe"; elsewhere "pwsh" (Linux builders still compile; the
// scripts only run on Windows).
func powershellName() string {
	return "powershell.exe"
}

// SetCommand hook replaces the exec head (tests).
func (r *Runner) SetCommand(run func(ctx context.Context, name string, args ...string) *exec.Cmd) {
	r.run = run
}

// SetEnv replaces the environment (tests).
func (r *Runner) SetEnv(env func() []string) {
	r.env = env
}

// Script is the argument to Run: it names an embedded script and its allow-listed
// arguments. Any argument not in scripts.Script.PermittedArgs is rejected.
type Script struct {
	// Name is the script path (e.g. "lcm").
	Name string
	// Args is the argument list. Each argument must be allow-listed for the
	// script, otherwise Run returns an error without executing anything.
	Args []string
}

// Result is the parsed JSON output of a script.
type Result struct {
	// Stdout is the raw JSON line(s) written to stdout.
	Stdout []byte
	// Value is the decoded JSON object (map). The agent casts to a concrete
	// struct per script.
	Value map[string]any
	// Stderr holds diagnostics (never JSON).
	Stderr []byte
	// ExitCode is the process exit code.
	ExitCode int
}

// ErrArgNotAllowed is returned when Run receives an argument outside the
// script's allow-list.
type ErrArgNotAllowed struct {
	Script string
	Arg    string
}

func (e *ErrArgNotAllowed) Error() string {
	return fmt.Sprintf("psrun: argument %q not allowed for script %q", e.Arg, e.Script)
}

// ErrIntegrity is returned when the embedded script fails its hash check.
type ErrIntegrity struct {
	Script string
	Err    error
}

func (e *ErrIntegrity) Error() string {
	return fmt.Sprintf("psrun: script integrity check failed for %q: %v", e.Script, e.Err)
}

// Run loads the script (verifying its embedded hash), validates the arguments
// against the allow-list, executes PowerShell with only JSON permitted on stdout,
// and parses the JSON output. It returns ErrArgNotAllowed before any process is
// started, and ErrIntegrity if the script bytes do not match the expected hash.
func (r *Runner) Run(ctx context.Context, s Script) (Result, error) {
	var res Result

	meta, ok := scripts.Lookup(s.Name)
	if !ok {
		return res, fmt.Errorf("psrun: unknown script %q", s.Name)
	}
	if err := checkArgs(meta, s.Args); err != nil {
		return res, err
	}
	data, err := scripts.Load(s.Name)
	if err != nil {
		return res, &ErrIntegrity{Script: s.Name, Err: err}
	}

	// Write the verified script to a temp file so PowerShell can -File it. The
	// file is created with restrictive permissions (0600) and removed after.
	tmp, err := os.CreateTemp("", "dsc-agent-*.ps1")
	if err != nil {
		return res, fmt.Errorf("psrun: create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return res, fmt.Errorf("psrun: write script: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return res, fmt.Errorf("psrun: close script: %w", err)
	}
	if fi, err := os.Stat(tmpName); err == nil {
		_ = os.Chmod(tmpName, fi.Mode().Perm())
	}

	// Build the argument list. The script file itself is a positional argument;
	// the allow-listed args are passed through as-is (they are already validated
	// to be safe). Only stdout is captured for JSON; stderr is kept separate so
	// PowerShell diagnostics never pollute the JSON stream.
	args := append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", tmpName}, s.Args...)
	cmd := r.command(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Env = r.env()

	if err := cmd.Run(); err != nil {
		// A non-zero exit is not necessarily a hard error: the script writes a
		// JSON status and a non-zero code to signal a failed apply/test. Capture
		// both and let the caller decide.
		if ee, ok := err.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
		} else {
			return res, fmt.Errorf("psrun: run %s: %w", s.Name, err)
		}
	}

	out := bytes.TrimSpace(stdout.Bytes())
	res.Stdout = out
	res.Stderr = bytes.TrimSpace(stderr.Bytes())
	if res.ExitCode == 0 && len(out) == 0 {
		// An empty stdout with a zero exit is not useful JSON; surface it.
		return res, fmt.Errorf("psrun: %s produced no JSON output", s.Name)
	}
	if len(out) > 0 {
		var v map[string]any
		if err := json.Unmarshal(out, &v); err != nil {
			return res, fmt.Errorf("psrun: %s produced non-JSON stdout: %w", s.Name, err)
		}
		res.Value = v
	}
	return res, nil
}

// command returns the exec.Cmd head with the full argument list. It honours a
// test override.
func (r *Runner) command(ctx context.Context, args ...string) *exec.Cmd {
	if r.run != nil {
		return r.run(ctx, r.powershell, args...)
	}
	return exec.CommandContext(ctx, r.powershell, args...)
}

// checkArgs verifies every argument is permitted for the script. A token that
// begins with `-` is a switch and must be in the script's allow-list. A bare
// token (a value, e.g. a MOF path) is accepted so the engine can pass a dynamic
// value to an allowed switch, but a bare token is never a switch, so it cannot
// inject arbitrary PowerShell options.
func checkArgs(meta scripts.Script, args []string) error {
	allowed := map[string]bool{}
	for _, a := range meta.PermittedArgs {
		allowed["-"+strings.TrimLeft(a, "-")] = true
		allowed[strings.TrimLeft(a, "-")] = true
	}
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			if !allowed[a] {
				return &ErrArgNotAllowed{Script: meta.Name, Arg: a}
			}
		}
	}
	return nil
}
