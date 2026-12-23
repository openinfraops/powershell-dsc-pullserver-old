package diag

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRunCollectsResults(t *testing.T) {
	d := New()
	d.Add("a", func(ctx context.Context) (string, error) {
		return "ok", nil
	})
	d.Add("b", func(ctx context.Context) (string, error) {
		return "", errors.New("boom")
	})
	d.Add("c", func(ctx context.Context) (string, error) {
		return "", nil
	})
	rep := d.Run(context.Background())
	if len(rep.Results) != 3 {
		t.Fatalf("results = %d, want 3", len(rep.Results))
	}
	if rep.Results[0].Verdict != "OK" {
		t.Fatalf("a verdict = %q", rep.Results[0].Verdict)
	}
	if rep.Results[1].Verdict != "FAIL" {
		t.Fatalf("b verdict = %q", rep.Results[1].Verdict)
	}
	if rep.Results[2].Verdict != "WARN" {
		t.Fatalf("c verdict = %q", rep.Results[2].Verdict)
	}
}

func TestRunRecoversPanic(t *testing.T) {
	d := New()
	d.Add("panic", func(ctx context.Context) (string, error) {
		panic("ugh")
	})
	rep := d.Run(context.Background())
	if len(rep.Results) != 1 {
		t.Fatalf("results = %d", len(rep.Results))
	}
	if rep.Results[0].Verdict != "FAIL" {
		t.Fatalf("panic verdict = %q", rep.Results[0].Verdict)
	}
	if rep.Results[0].Err == nil {
		t.Fatalf("panic should record an error")
	}
}

func TestReportString(t *testing.T) {
	d := New()
	d.Add("a", func(ctx context.Context) (string, error) { return "detail", nil })
	d.Add("b", func(ctx context.Context) (string, error) { return "", errors.New("err") })
	s := d.Run(context.Background()).String()
	if !strings.Contains(s, "a") || !strings.Contains(s, "OK") {
		t.Fatalf("string missing OK result: %s", s)
	}
	if !strings.Contains(s, "b") || !strings.Contains(s, "FAIL") {
		t.Fatalf("string missing FAIL result: %s", s)
	}
}

func TestStandardConfigProbe(t *testing.T) {
	// Empty server URL -> config probe FAILs.
	d := Standard("", nil, nil, nil, nil)
	var configSeen bool
	for _, r := range d.Run(context.Background()).Results {
		if r.Name == "config" {
			configSeen = true
			if r.Verdict != "FAIL" {
				t.Fatalf("config verdict = %q, want FAIL", r.Verdict)
			}
		}
	}
	if !configSeen {
		t.Fatalf("config probe not found")
	}
}

func TestStandardIncludesConfiguredProbes(t *testing.T) {
	d := Standard("https://example.com", nil, func(ctx context.Context) (string, error) {
		return "lcm ok", nil
	}, nil, func(ctx context.Context) (string, error) {
		return "no reboot", nil
	})
	var names []string
	for _, r := range d.Run(context.Background()).Results {
		names = append(names, r.Name)
	}
	joined := strings.Join(names, ",")
	for _, want := range []string{"config", "connectivity", "lcm", "pending_reboot"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing probe %q in %q", want, joined)
		}
	}
	// certificate probe not provided -> absent
	if strings.Contains(joined, "certificate") {
		t.Fatalf("certificate probe should be absent, got %q", joined)
	}
}
