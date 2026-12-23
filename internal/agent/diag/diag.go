// Package diag runs read-only diagnostics (dsc-agent diagnose) over the LCM,
// proxy, connectivity, certificate, pending reboot and agent self-check (WP10).
package diag

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Probe is one diagnostic check. It returns a result and an optional error.
type Probe func(ctx context.Context) (string, error)

// Result is a single diagnostic line: the name, an OK/WARN/FAIL verdict, a
// detail message, and the raw error (if any).
type Result struct {
	Name    string
	Verdict string // "OK", "WARN", "FAIL"
	Detail  string
	Err     error
}

// Report is the set of diagnostic results from a Diagnose call.
type Report struct {
	CollectedAt time.Time
	Results     []Result
}

// Diagnoser runs a set of probes.
type Diagnoser struct {
	probes []namedProbe
}

type namedProbe struct {
	name  string
	probe Probe
}

// New returns a Diagnoser with no probes; use Add to register them.
func New() *Diagnoser {
	return &Diagnoser{}
}

// Add registers a named probe.
func (d *Diagnoser) Add(name string, p Probe) *Diagnoser {
	d.probes = append(d.probes, namedProbe{name: name, probe: p})
	return d
}

// Run executes every probe and collects the results. A returned error is a
// framework error (e.g. a probe panicked); individual probe failures are
// recorded as FAIL results.
func (d *Diagnoser) Run(ctx context.Context) Report {
	rep := Report{CollectedAt: time.Now().UTC()}
	for _, np := range d.probes {
		detail, err := func() (detail string, err error) {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("probe panic: %v", r)
					detail = ""
				}
			}()
			return np.probe(ctx)
		}()
		res := Result{Name: np.name, Detail: detail, Err: err}
		switch {
		case err != nil:
			res.Verdict = "FAIL"
		case detail == "":
			res.Verdict = "WARN"
		default:
			res.Verdict = "OK"
		}
		rep.Results = append(rep.Results, res)
	}
	return rep
}

// String renders a Report as human-readable text for `dsc-agent diagnose`.
func (r Report) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "diagnose collected at %s\n", r.CollectedAt.UTC().Format(time.RFC3339))
	for _, res := range r.Results {
		line := fmt.Sprintf("%-24s %-4s %s", res.Name, res.Verdict, res.Detail)
		if res.Err != nil {
			line += ": " + res.Err.Error()
		}
		fmt.Fprintln(&b, line)
	}
	return b.String()
}

// Doer performs a single HTTP request. Both *http.Client and *netclient.Client
// satisfy it (the latter adds hardening); the connectivity probe uses it so the
// diagnostics can reuse the hardened client without exposing its internals.
type Doer interface {
	Do(ctx context.Context, req *http.Request) (*http.Response, error)
}

// Standard returns a Diagnoser pre-populated with the default probe set used by
// `dsc-agent diagnose`. hc is the outbound HTTP client (may be nil, which causes
// connectivity to report a warning). The lcm/cert/reboot probes are optional
// (nil skips them).
func Standard(serverURL string, hc Doer, lcmProbe Probe, certProbe Probe, rebootProbe Probe) *Diagnoser {
	d := New()
	d.Add("config", func(ctx context.Context) (string, error) {
		if serverURL == "" {
			return "", fmt.Errorf("server_url is empty")
		}
		return serverURL, nil
	})
	d.Add("connectivity", connectivityProbe(serverURL, hc))
	if lcmProbe != nil {
		d.Add("lcm", lcmProbe)
	}
	if certProbe != nil {
		d.Add("certificate", certProbe)
	}
	if rebootProbe != nil {
		d.Add("pending_reboot", rebootProbe)
	}
	return d
}

// connectivityProbe performs a read-only HEAD/GET against the server and reports
// reachability.
func connectivityProbe(serverURL string, hc Doer) Probe {
	return func(ctx context.Context) (string, error) {
		if hc == nil {
			return "", fmt.Errorf("no http client")
		}
		u, err := url.Parse(serverURL)
		if err != nil {
			return "", err
		}
		// Do a GET to the service root; a 2xx/3xx/401/404 all prove reachability.
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return "", err
		}
		resp, err := hc.Do(ctx, req)
		if err != nil {
			return "", err
		}
		resp.Body.Close()
		if resp.StatusCode >= 500 {
			return "", fmt.Errorf("server returned %d", resp.StatusCode)
		}
		return fmt.Sprintf("reachable (HTTP %d)", resp.StatusCode), nil
	}
}
