package cli

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"path/filepath"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/certstore"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/diag"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/lcm"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/netclient"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/reboot"
)

// runDiagnose runs the read-only diagnostics over the LCM, proxy, connectivity,
// certificate, pending reboot and agent self-check (WP10). It always exits 0
// unless the diagnostics themselves cannot be gathered.
func (a *App) runDiagnose(args []string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	cfg, err := config.Load(a.ConfigPath)
	if err != nil {
		a.errorf("diagnose: load config: %v", err)
		return 1
	}
	dir := filepath.Dir(a.ConfigPath)

	// Outbound client for the connectivity probe.
	hc, err := netclient.New(netclient.Options{
		ServerURL:        cfg.ServerURL,
		ProxyURL:         cfg.Proxy.URL,
		ProxyBypass:      cfg.Proxy.Bypass,
		CAFile:           filepath.Join(dir, "ca.pem"),
		ConnectTimeout:   20 * time.Second,
		ResponseTimeout:  30 * time.Second,
		MaxResponseBytes: int64(cfg.Policy.MaxDownloadMB) * 1024 * 1024,
		UserAgent:        "dsc-agent",
	})
	if err != nil {
		a.errorf("diagnose: build http client: %v", err)
		return 1
	}

	certs := certstore.NewStore(filepath.Join(dir, "certs"), hostname(), 2048, 365*24*time.Hour, 30)
	lcmMgr := lcm.NewManager()
	detector := reboot.NewDetector()

	// The standard probe set; the optional probes are provided here.
	d := diag.Standard(
		cfg.ServerURL,
		hc,
		diag.Probe(lcmProbe(lcmMgr)),
		diag.Probe(certProbe(certs)),
		diag.Probe(rebootProbe(detector)),
	)
	// Agent self-check: config validity and enrolment state.
	d.Add("agent", agentSelfCheck(a, cfg))

	fmt.Fprint(a.Stdout, d.Run(ctx).String())
	return 0
}

// lcmProbe reads the LCM settings and reports configuration mode + reachability.
func lcmProbe(m lcm.Manager) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		s, err := m.Read(ctx)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("mode=%s refresh=%s", s.ConfigurationMode, s.RefreshMode), nil
	}
}

// certProbe verifies the agent certificate is present and not expired.
func certProbe(s *certstore.Store) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		cert, _, err := s.Signer()
		if err != nil {
			return "", err
		}
		if len(cert.Certificate) == 0 {
			return "", fmt.Errorf("no certificate")
		}
		leaf, err := parseLeaf(cert)
		if err != nil {
			return "", err
		}
		now := time.Now()
		if now.Before(leaf.NotBefore) {
			return "", fmt.Errorf("certificate not yet valid until %s", leaf.NotBefore)
		}
		if now.After(leaf.NotAfter) {
			return "", fmt.Errorf("certificate expired at %s", leaf.NotAfter)
		}
		return fmt.Sprintf("valid until %s", leaf.NotAfter.UTC().Format(time.RFC3339)), nil
	}
}

// parseLeaf extracts the leaf certificate from the presented chain.
func parseLeaf(cert tls.Certificate) (*x509.Certificate, error) {
	if len(cert.Certificate) == 0 {
		return nil, fmt.Errorf("empty certificate chain")
	}
	der := cert.Certificate[0]
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse certificate: %w", err)
	}
	return parsed, nil
}

// rebootProbe reports whether a reboot is pending.
func rebootProbe(d reboot.Detector) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		pending, err := d.Pending(ctx)
		if err != nil {
			return "", err
		}
		if pending {
			return "pending", nil
		}
		return "none", nil
	}
}

// agentSelfCheck validates config and reports enrolment state.
func agentSelfCheck(a *App, cfg config.Config) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		st, err := a.stateStore().Load()
		if err != nil {
			return "", err
		}
		detail := fmt.Sprintf("enrolled=%v agent_id=%q", st.Enrolled, st.AgentID)
		if cfg.ServerURL == "" {
			return detail, fmt.Errorf("server_url is empty")
		}
		return detail, nil
	}
}
