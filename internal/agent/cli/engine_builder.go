package cli

import (
	"context"
	"crypto/tls"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/certstore"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/dscpm"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/engine"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/logx"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/modules"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/netclient"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/paths"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/psrun"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/reboot"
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

// newEngine builds the engine and all of its dependencies from the config file
// and the agent data directory. It is the single place that assembles the
// run-time object graph for `dsc-agent run`.
func (a *App) newEngine(logger *logx.Logger) (*engine.Engine, error) {
	cfg, err := config.Load(a.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("run: load config: %w", err)
	}
	dir := filepath.Dir(a.ConfigPath)
	stStore := a.stateStore()
	st, err := stStore.Load()
	if err != nil {
		return nil, fmt.Errorf("run: load state: %w", err)
	}
	if !st.Enrolled || st.AgentID == "" {
		return nil, fmt.Errorf("run: agent is not enrolled (run `dsc-agent enroll`)")
	}

	// The agent certificate backs mTLS (WP5).
	certs := certstore.NewStore(filepath.Join(dir, "certs"), hostname(), 2048, 365*24*time.Hour, 30)

	// The executor for the embedded PowerShell scripts (WP6).
	runner := psrun.New(15 * time.Minute)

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
		return nil, fmt.Errorf("run: build http client: %w", err)
	}
	client := dscpm.New(hc, cfg.ServerURL)

	// The on-disk layout (brief §7.4). The MOF target node name is the machine
	// host name. VERIFY(T9): whether this server's MOFs need <computername>.mof or
	// localhost.mof for Start-DscConfiguration -Path.
	work, err := paths.New(filepath.Join(dir, "work"), hostname())
	if err != nil {
		return nil, fmt.Errorf("run: build work layout: %w", err)
	}
	modRoot := filepath.Join(dir, "modules")

	eng := engine.New(
		st.AgentID,
		cfg,
		st.BoundConfigs(),
		work,
		engine.NewPuller(client),
		engine.NewScripter(runner),
		modules.NewInstaller(modRoot, false),
		stStore,
		logger,
	)
	// Wire reboot detection/triggering (WP9).
	eng.Reboot = &rebootHandler{detector: reboot.NewDetector(), logger: logger}
	return eng, nil
}

// rebootHandler adapts the reboot package (detect + trigger + resume) to the
// engine's RebootHandler interface.
type rebootHandler struct {
	detector reboot.Detector
	logger   *logx.Logger
}

func (h *rebootHandler) Pending(ctx context.Context) (bool, error) {
	return h.detector.Pending(ctx)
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
