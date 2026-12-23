package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/installer"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/lcm"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/logx"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/sched"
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

// runService is the service loop. WP7 wires the engine cycle (pull, download,
// apply, report) driven by the scheduler.
func (a *App) runService(ctx context.Context) error {
	logger, closeLogger, err := a.newLogger()
	if err != nil {
		fmt.Fprintf(a.Stderr, "run: cannot init logger: %v\n", err)
		return err
	}
	defer closeLogger()

	logger.Info("svc", "service started", nil)

	// Neutralise the LCM so the agent is the sole actor (WP8). Restore it on
	// shutdown. A neutralise failure is logged but not fatal: the agent can still
	// run, it just races with the LCM which keeps pulling.
	lcmMgr := lcm.NewManager()
	if err := lcmMgr.Neutralise(ctx); err != nil {
		logger.Warn("svc", "lcm neutralise failed", map[string]any{"error": err.Error()})
	}
	defer func() {
		if err := lcmMgr.Restore(context.Background()); err != nil {
			logger.Warn("svc", "lcm restore failed", map[string]any{"error": err.Error()})
		}
	}()

	// Build the run dependencies from the config and state file.
	engine, err := a.newEngine(logger)
	if err != nil {
		logger.Error("svc", "run: build engine", map[string]any{"error": err.Error()})
		return err
	}

	// Drive refresh and consistency cycles with jitter (WP5) and the engine as
	// the run body (WP7). A per-run timeout bounds a slow LCM apply.
	refresh := sched.New()
	refresh.SetClock(time.Now, time.Now().UnixNano())
	consist := sched.New()
	consist.SetClock(time.Now, time.Now().UnixNano()^0x9e3779b9)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = refresh.Run(ctx, sched.Job{
			Name:     "refresh",
			Interval: time.Duration(engine.Config.Policy.RefreshIntervalMinutes) * time.Minute,
			Timeout:  engine.RunTimeout(),
			Jitter:   refreshJitter,
		}, engine.Run)
	}()
	go func() {
		defer wg.Done()
		_ = consist.Run(ctx, sched.Job{
			Name:     "consistency",
			Interval: time.Duration(engine.Config.Policy.ConsistencyIntervalMinutes) * time.Minute,
			Timeout:  engine.RunTimeout(),
			Jitter:   refreshJitter,
		}, engine.Run)
	}()

	<-ctx.Done()
	wg.Wait()
	logger.Info("svc", "service stopped", nil)
	return nil
}

// refreshJitter spreads many agents away from a synchronized first tick.
const refreshJitter = 90 * time.Second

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
