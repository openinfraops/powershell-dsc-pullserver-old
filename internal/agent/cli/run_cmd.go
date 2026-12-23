package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"sync"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/config"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/engine"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/installer"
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
// apply, report) driven by the scheduler. The LCM is NOT neutralised/restored
// here (review F6): enrolment neutralises it once and persists the previous
// settings; the service only observes at each cycle that it is still neutral.
func (a *App) runService(ctx context.Context) error {
	logger, closeLogger, err := a.newLogger()
	if err != nil {
		fmt.Fprintf(a.Stderr, "run: cannot init logger: %v\n", err)
		return err
	}
	defer closeLogger()

	logger.Info("svc", "service started", nil)

	// Ensure enrolment before running any cycle (F1, §7.2). The service retries
	// while a pending key exists; once enrolled it never registers again.
	if err := a.waitEnrolled(ctx, logger); err != nil {
		logger.Error("svc", "enrolment never completed", map[string]any{"error": err.Error()})
		return err
	}

	// Build the run dependencies from the config and state file.
	engine, err := a.newEngine(logger)
	if err != nil {
		logger.Error("svc", "run: build engine", map[string]any{"error": err.Error()})
		return err
	}

	// Drive refresh and consistency cycles with ONE scheduler so they share a
	// single process-wide run lock and never apply concurrently (review F7). The
	// policy is re-read from the config before each run so changes take effect at
	// the next cycle, not only at service start.
	sch := sched.New()
	sch.SetClock(time.Now, time.Now().UnixNano())

	refreshJob := sched.Job{
		Name:     "refresh",
		Interval: time.Duration(engine.Config.Policy.RefreshIntervalMinutes) * time.Minute,
		Timeout:  engine.RunTimeout(),
		Jitter:   refreshJitter,
	}
	consistJob := sched.Job{
		Name:     "consistency",
		Interval: time.Duration(engine.Config.Policy.ConsistencyIntervalMinutes) * time.Minute,
		Timeout:  engine.RunTimeout(),
		Jitter:   refreshJitter,
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = sch.Run(ctx, refreshJob, func(ctx context.Context) error {
			a.reloadPolicy(engine, logger)
			return engine.Run(ctx)
		})
	}()

	// ApplyOnly never runs a consistency check (WP5 / review F7).
	if engine.Config.Policy.ConfigurationMode != "ApplyOnly" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = sch.Run(ctx, consistJob, func(ctx context.Context) error {
				a.reloadPolicy(engine, logger)
				return engine.RunConsistency(ctx)
			})
		}()
	}

	// Watch that the LCM is still neutralised and report (do not fight) if it is
	// changed behind the agent (WP8).
	stopCheck := make(chan struct{})
	go a.runLcmNeutralCheck(ctx, logger, stopCheck)
	defer close(stopCheck)

	<-ctx.Done()
	wg.Wait()
	logger.Info("svc", "service stopped", nil)
	return nil
}

// reloadPolicy re-reads the config into the engine so a changed policy (mode,
// intervals, reboot flag) takes effect at the next cycle without a restart
// (review F7). A reload failure is logged and the previous policy is kept.
func (a *App) reloadPolicy(eng *engine.Engine, logger *logx.Logger) {
	cfg, err := config.Load(a.ConfigPath)
	if err != nil {
		logger.Warn("svc", "policy reload failed; using previous policy", map[string]any{"error": err.Error()})
		return
	}
	eng.Config = cfg
}

// runLcmNeutralCheck periodically verifies the LCM stayed neutralised.
func (a *App) runLcmNeutralCheck(ctx context.Context, logger *logx.Logger, stop <-chan struct{}) {
	t := time.NewTicker(lcmNeutralCheckInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-t.C:
			a.checkLcmNeutral(ctx, logger)
		}
	}
}

// lcmNeutralCheckInterval is how often the service re-checks the LCM neutrality.
const lcmNeutralCheckInterval = 5 * time.Minute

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
	var w io.Writer
	var closeFn func()
	rw, err := logx.NewRotatingWriter(filepath.Join(logDir, "agent.log"), int64(cfg.LogMaxMB)*1024*1024, cfg.LogFiles)
	if err != nil {
		// Logging must never stop the service (brief §7.5): fall back to the event
		// log with a no-op file writer and record the problem for `status`.
		a.LogProblem = "log directory unusable: " + err.Error()
		w = io.Discard
		closeFn = func() {}
	} else {
		w = rw
		closeFn = func() { _ = rw.Close() }
	}
	sink, _ := logx.NewEventSink(installer.EventSource) // best-effort
	l := logx.New(w, logx.ParseLevel(cfg.LogLevel), sink)
	return l, closeFn, nil
}
