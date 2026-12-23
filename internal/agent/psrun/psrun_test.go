package psrun

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// fakeCmd returns a command head whose stdout is the given string, by writing it
// to a temp file and having `cmd /C type` print it verbatim (so JSON quotes are
// preserved). This lets the Runner capture a deterministic script output.
func fakeCmd(stdout string) func(context.Context, string, ...string) *exec.Cmd {
	return func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		f, _ := os.CreateTemp("", "psrun-fake-*.txt")
		f.WriteString(stdout)
		f.Close()
		return exec.CommandContext(ctx, "cmd", "/C", "type", f.Name())
	}
}

func TestUnknownScript(t *testing.T) {
	r := New(0)
	_, err := r.Run(context.Background(), Script{Name: "nope"})
	if err == nil {
		t.Fatalf("Run(unknown) should fail")
	}
}

func TestArgNotAllowed(t *testing.T) {
	r := New(0)
	_, err := r.Run(context.Background(), Script{Name: "lcm", Args: []string{"--evil"}})
	var na *ErrArgNotAllowed
	if !errors.As(err, &na) {
		t.Fatalf("expected ErrArgNotAllowed, got %v", err)
	}
}

func TestAllowedArgPassesToScript(t *testing.T) {
	r := New(0)
	var captured []string
	r.SetCommand(func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		captured = args
		// Run `cmd /C type <file>` that prints the JSON verbatim.
		f, _ := os.CreateTemp("", "psrun-arg-*.txt")
		f.WriteString(`{"ConfigurationMode":"ApplyAndMonitor"}`)
		f.Close()
		return exec.CommandContext(ctx, "cmd", "/C", "type", f.Name())
	})
	res, err := r.Run(context.Background(), Script{Name: "lcm", Args: []string{"get"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Value["ConfigurationMode"] != "ApplyAndMonitor" {
		t.Fatalf("Value = %v", res.Value)
	}
	if len(captured) == 0 {
		t.Fatalf("no args captured")
	}
	joined := strings.Join(captured, " ")
	if !strings.Contains(joined, "-File") || !strings.Contains(joined, ".ps1") {
		t.Fatalf("args = %v, want -File <script.ps1>", captured)
	}
	if !strings.Contains(joined, "get") {
		t.Fatalf("args = %v, want 'get'", captured)
	}
}

func TestRunValidReportScript(t *testing.T) {
	r := New(0)
	r.SetCommand(fakeCmd(`{"Status":"OK"}`))
	res, err := r.Run(context.Background(), Script{Name: "report", Args: []string{"json"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Value["Status"] != "OK" {
		t.Fatalf("Value = %v", res.Value)
	}
}

func TestNonJSONStdoutIsError(t *testing.T) {
	r := New(0)
	r.SetCommand(fakeCmd("not json at all"))
	_, err := r.Run(context.Background(), Script{Name: "report", Args: []string{"json"}})
	if err == nil {
		t.Fatalf("Run should fail on non-JSON stdout")
	}
	if !strings.Contains(err.Error(), "non-JSON") {
		t.Fatalf("err = %v", err)
	}
}

func TestEmptyStdoutIsError(t *testing.T) {
	r := New(0)
	r.SetCommand(fakeCmd(""))
	_, err := r.Run(context.Background(), Script{Name: "report", Args: []string{"json"}})
	if err == nil {
		t.Fatalf("Run should fail on empty stdout")
	}
}
