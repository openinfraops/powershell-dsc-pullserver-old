package cli

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/installer"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/logx"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/svc"
)

// runServiceCommand runs as the Windows service (the binary is invoked by the
// service control manager with the "run" argument).
func (a *App) runServiceCommand(args []string) int {
	err := svc.Run(installer.ServiceName, func(ctx context.Context) error {
		return a.runService(ctx)
	})
	if err != nil {
		a.errorf("run: %v", err)
		return 1
	}
	return 0
}

// runService is the service loop. WP2 ships a minimal loop (log start, block,
// log stop); WP7 replaces the loop body with the engine cycle.
func (a *App) runService(ctx context.Context) error {
	logger, closeLogger, err := a.newLogger()
	if err != nil {
		fmt.Fprintf(a.Stderr, "run: cannot init logger: %v\n", err)
		return err
	}
	defer closeLogger()

	logger.Info("svc", "service started", nil)
	<-ctx.Done()
	logger.Info("svc", "service stopped", nil)
	return nil
}

// newLogger builds the file + event-log logger for the run loop. Logging is
// best-effort: if the log directory is unusable the service degrades to the
// event log and reports the problem in status.
func (a *App) newLogger() (*logx.Logger, func(), error) {
	cfg := config.Default()
	if c, err := config.Load(a.ConfigPath); err == nil {
		cfg = c
	}
	logDir := filepath.Join(filepath.Dir(a.ConfigPath), "logs")
	w, err := logx.NewRotatingWriter(filepath.Join(logDir, "agent.log"), int64(cfg.LogMaxMB)*1024*1024, cfg.LogFiles)
	if err != nil {
		return nil, nil, err
	}
	sink, _ := logx.NewEventSink(installer.EventSource) // best-effort
	l := logx.New(w, logx.ParseLevel(cfg.LogLevel), sink)
	return l, func() { _ = w.Close() }, nil
}
