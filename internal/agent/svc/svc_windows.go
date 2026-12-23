//go:build windows

// Package svc runs the dsc-agent Windows service lifecycle (start, stop,
// shutdown) via golang.org/x/sys/windows/svc. Crash recovery (failure actions)
// is configured by the installer, not here.
package svc

import (
	"context"

	"golang.org/x/sys/windows/svc"
)

// Run executes the service control loop for the named service. run is the
// worker, called with a context cancelled on stop/shutdown. It blocks until the
// service stops.
func Run(name string, run func(ctx context.Context) error) error {
	return svc.Run(name, &serviceHandler{run: run})
}

// serviceHandler implements svc.Handler.
type serviceHandler struct {
	run func(ctx context.Context) error
}

// Execute drives the service until a stop/shutdown request arrives or the run
// loop returns, then reports the final status.
func (h *serviceHandler) Execute(_ []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	changes <- svc.Status{State: svc.StartPending}
	done := make(chan error, 1)
	go func() { done <- h.run(ctx) }()

	changes <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}

	for {
		select {
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				changes <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				cancel()
				<-done
				return false, 0
			}
		case <-done:
			return false, 0
		}
	}
}
