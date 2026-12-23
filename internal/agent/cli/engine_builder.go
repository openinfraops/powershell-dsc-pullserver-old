package cli

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/certstore"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/dscpm"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/engine"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/enrol"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/lcm"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/logx"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/modules"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/netclient"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/paths"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/psrun"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/reboot"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/version"
)

// certProvider adapts a certstore.Store (whose Signer returns a tls.Certificate)
// to the netclient.ClientCertProvider interface so the HTTP client can present
// the agent certificate for mTLS (WP5).
type certProvider struct {
	store *certstore.Store
}

func (c *certProvider) Provision() (tls.Certificate, error) {
	tlsCert, _, err := c.store.Signer()
	return tlsCert, err
}

// certSource adapts a certstore.Store to the enrol.CertSource interface so the
// registration payload can carry the node certificate identity (WP4).
type certSource struct {
	store *certstore.Store
}

func (c *certSource) CertInfo() (dscpm.CertInfo, error) {
	cert, err := c.store.Ensure()
	if err != nil {
		return dscpm.CertInfo{}, err
	}
	return dscpm.CertInfo{
		Thumbprint:   cert.Thumbprint,
		Subject:      cert.Subject,
		Issuer:       cert.Issuer,
		NotBefore:    cert.NotBefore,
		NotAfter:     cert.NotAfter,
		PublicKey:    cert.PublicKey,
		KeyAlgorithm: cert.KeyAlgorithm,
	}, nil
}

// buildClient builds the netclient + dscpm client and the certificate store from
// the config. It is shared by newEngine (the run loop) and newEnrolFlow (the
// registration flow) so both use the exact same TLS/proxy/CA settings (F2).
func (a *App) buildClient(cfg config.Config) (*dscpm.Client, *certstore.Store, error) {
	dir := filepath.Dir(a.ConfigPath)
	certs := certstore.NewStore(filepath.Join(dir, "certs"), hostname(), 2048, 365*24*time.Hour, 30)
	hc, err := netclient.New(netclient.Options{
		ServerURL:        cfg.ServerURL,
		ProxyURL:         cfg.Proxy.URL,
		ProxyBypass:      cfg.Proxy.Bypass,
		CAFile:           cfg.ServerCAFile,
		ConnectTimeout:   30 * time.Second,
		ResponseTimeout:  30 * time.Second,
		MaxResponseBytes: int64(cfg.Policy.MaxDownloadMB) * 1024 * 1024,
		UserAgent:        "dsc-agent",
		CertProvider:     &certProvider{store: certs},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("run: build http client: %w", err)
	}
	return dscpm.New(hc, cfg.ServerURL), certs, nil
}

// newEnrolFlow assembles an enrol.Flow from the config, certificate and LCM. It
// is used by the enrolment attempt (enroll and the service retry). The agent id
// comes from the LCM, never from this builder (WP4 / §5).
func (a *App) newEnrolFlow() (*enrol.Flow, error) {
	cfg, err := config.Load(a.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("enroll: load config: %w", err)
	}
	client, certs, err := a.buildClient(cfg)
	if err != nil {
		return nil, err
	}
	// The LCM manager writes its embedded scripts into the protected directory
	// (review S2), so a local user cannot replace them between hash-verify and run.
	lcm.SetScriptDir(a.protectedScriptDir())
	return &enrol.Flow{
		Registrar: client,
		LCM:       a.lcmManager(),
		Certs:     &certSource{store: certs},
		Hostname:  hostname,
		AgentVers: version.Short(),
	}, nil
}

// protectedScriptDir returns the directory the embedded PowerShell scripts are
// written to before execution (review S2). It lives under the agent data
// directory, which is hardened to SYSTEM/Administrators only.
func (a *App) protectedScriptDir() string {
	return filepath.Join(filepath.Dir(a.ConfigPath), "scripts")
}

// newEngine builds the engine and all of its dependencies from the config file
// and the agent data directory. It is the single place that assembles the
// run-time object graph for `dsc-agent run`.
func (a *App) newEngine(logger *logx.Logger) (*engine.Engine, error) {
	cfg, err := config.Load(a.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("run: load config: %w", err)
	}
	stStore := a.stateStore()
	st, err := stStore.Load()
	if err != nil {
		return nil, fmt.Errorf("run: load state: %w", err)
	}
	if !st.Enrolled || st.AgentID == "" {
		return nil, fmt.Errorf("run: agent is not enrolled (run `dsc-agent enroll`)")
	}

	client, certs, err := a.buildClient(cfg)
	if err != nil {
		return nil, err
	}

	// The executor for the embedded PowerShell scripts (WP6). The scripts are
	// written into the agent's protected directory so a local user cannot replace
	// a script between verification and execution (review S2).
	runner := psrun.New(15 * time.Minute)
	runner.SetScriptDir(a.protectedScriptDir())

	// The on-disk layout (brief §7.4). The MOF target node name is the machine
	// host name. VERIFY(T9): whether this server's MOFs need <computername>.mof or
	// localhost.mof for Start-DscConfiguration -Path.
	work, err := paths.New(filepath.Join(filepath.Dir(a.ConfigPath), "work"), hostname())
	if err != nil {
		return nil, fmt.Errorf("run: build work layout: %w", err)
	}

	eng := engine.New(
		st.AgentID,
		cfg,
		work,
		engine.NewPuller(client),
		engine.NewScripter(runner),
		modules.NewInstaller(psModuleRoot(), cfg.Policy.AllowModuleOverwrite),
		stStore,
		logger,
	)
	// R9: sign the applied-configuration checksum with the agent certificate key
	// (brief §7.4). It is the portable software key today; the Windows
	// non-exportable LocalMachine\My key is spike-gated (review S1, V-036).
	eng.Signer = buildMofSigner(certs)
	eng.AgentVers = version.Short()
	// Wire reboot detection/triggering (WP9).
	eng.Reboot = &rebootHandler{logger: logger}
	return eng, nil
}

// buildMofSigner adapts the certificate store to the engine's MofSigner using
// the agent certificate key. It returns nil when the certificate/key cannot be
// loaded, so the engine degrades to the hash-only integrity check.
func buildMofSigner(certs *certstore.Store) engine.MofSigner {
	if certs == nil {
		return nil
	}
	_, key, err := certs.Signer()
	if err != nil {
		return nil
	}
	c, err := certs.Ensure()
	if err != nil {
		return nil
	}
	der, err := base64.StdEncoding.DecodeString(c.DER)
	if err != nil {
		return nil
	}
	xc, err := x509.ParseCertificate(der)
	if err != nil {
		return nil
	}
	return engine.NewMofSigner(key, xc)
}

// psModuleRoot is the PowerShell module path the LCM reads modules from. The
// server's MOFs require modules here, so the agent installs to the system
// location (review F9) rather than a private cache. VERIFY(T10): the exact path
// on Server 2016/2019/2022/2025 and that the LCM finds modules installed there.
func psModuleRoot() string {
	return `C:\Program Files\WindowsPowerShell\Modules`
}

// rebootHandler adapts the reboot package (trigger + resume) to the engine's
// RebootHandler interface. The engine decides whether to reboot from the run's
// own requested-reboot flag (S5); it never consults the OS pending-reboot state.
type rebootHandler struct {
	logger *logx.Logger
}

func (h *rebootHandler) TriggerReboot(ctx context.Context) error {
	return reboot.Reboot(ctx)
}

func (h *rebootHandler) Resume(ctx context.Context) error {
	return reboot.ResumeAfterReboot(ctx)
}

// hostname returns the machine hostname for the certificate CN.
func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "localhost"
	}
	return h
}
