package cli

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/certstore"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/enrol"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/enrolment"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/lcm"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/logx"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/state"
)

// randInt63 returns a non-negative pseudo-random int64 used for retry jitter.
func randInt63() int64 { return rand.Int63() }

// enrolRetryInterval is the initial backoff between enrolment retries. The
// service doubles it up to enrolRetryMax (brief 7.2: retry every 15 minutes
// with backoff; brief 11: start 30s, double, cap 15 min, 20% jitter).
const (
	enrolRetryStart = 30 * time.Second
	enrolRetryMax   = 15 * time.Minute
)

// certStore returns the certificate store rooted under the agent data dir.
func (a *App) certStore() *certstore.Store {
	dir := filepath.Join(filepath.Dir(a.ConfigPath), "certs")
	return certstore.NewStore(dir, hostname(), 2048, 365*24*time.Hour, 30)
}

// currentCertID returns the agent certificate thumbprint used to keep the LCM
// pointing at the agent certificate when it is neutralised (WP8).
func (a *App) currentCertID() (string, error) {
	c, err := a.certStore().Ensure()
	if err != nil {
		return "", err
	}
	if c.Thumbprint == "" {
		return "", fmt.Errorf("certificate thumbprint is empty")
	}
	return c.Thumbprint, nil
}

// neutraliseLCM persists the current LCM settings (so restore works after a
// restart) and then neutralises the LCM. It is idempotent: if the LCM is already
// neutral it only re-applies the neutral settings without overwriting the saved
// previous settings (WP8, review F6).
func (a *App) neutraliseLCM(ctx context.Context, certID string) error {
	m := a.lcmManager()
	cur, err := m.Read(ctx)
	if err != nil {
		return fmt.Errorf("read LCM settings before neutralising: %w", err)
	}
	if !lcm.IsNeutral(cur, certID) {
		stStore := a.stateStore()
		if err := stStore.Update(func(st *state.State) error {
			if st.LCMPrevious == nil {
				st.LCMPrevious = &cur
			}
			return nil
		}); err != nil {
			return fmt.Errorf("persist previous LCM settings: %w", err)
		}
	}
	if err := m.Neutralise(ctx, certID); err != nil {
		return fmt.Errorf("neutralise LCM: %w", err)
	}
	return nil
}

// completeEnrolment records the enrolment in state (so the service never
// re-registers) and then neutralises the LCM. Enrolment is recorded first so an
// LCM neutralise failure is reported but does not leave the node unenrolled
// with a live pending key (§7.2).
func (a *App) completeEnrolment(ctx context.Context, agentID string) error {
	if err := a.stateStore().Update(func(st *state.State) error {
		st.Enrolled = true
		st.AgentID = agentID
		st.Enrolment = "enrolled"
		return nil
	}); err != nil {
		return fmt.Errorf("record enrolment: %w", err)
	}
	certID, err := a.currentCertID()
	if err != nil {
		return fmt.Errorf("read agent certificate for LCM neutralise: %w", err)
	}
	return a.neutraliseLCM(ctx, certID)
}

// ensureEnrolled attempts to reach the enrolled state. It returns true when the
// node is enrolled (so the service can run cycles), false when it must keep
// waiting, and an error only on a hard failure. It never registers again once
// enrolled and never holds a key after success or expiry (§7.2).
func (a *App) ensureEnrolled(ctx context.Context, logger *logx.Logger) (bool, error) {
	stStore := a.stateStore()
	st, err := stStore.Load()
	if err != nil {
		return false, fmt.Errorf("load state: %w", err)
	}
	if st.Enrolled {
		return true, nil
	}

	store := a.enrolmentStore()
	key, err := store.Get()
	if err == enrolment.ErrExpired {
		// Expired: destroy the file and mark expired; an admin must re-enroll.
		_ = store.Clear()
		_ = stStore.Update(func(s *state.State) error { s.Enrolment = "expired"; return nil })
		logger.Warn("svc", "enrolment key expired; run `dsc-agent enroll`", nil)
		return false, nil
	}
	if errors.Is(err, os.ErrNotExist) || store.State() == enrolment.StateNone {
		logger.Info("svc", "not enrolled and no pending key; run `dsc-agent enroll`", nil)
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read pending enrolment key: %w", err)
	}

	res, rerr := a.attemptEnrol(ctx, key)
	if rerr != nil {
		// Network or internal failure: keep the pending key and retry later.
		logger.Warn("svc", "enrolment attempt failed; will retry", map[string]any{"error": rerr.Error()})
		return false, nil
	}
	if res.Outcome == enrol.OutcomeEnrolled {
		if err := store.Clear(); err != nil {
			logger.Warn("svc", "could not delete pending key after enrolment", map[string]any{"error": err.Error()})
		}
		if err := a.completeEnrolment(ctx, res.AgentID); err != nil {
			logger.Warn("svc", "enrolled but LCM neutralise failed", map[string]any{"error": err.Error()})
		} else {
			logger.Info("svc", "enrolled", map[string]any{"agent_id": res.AgentID})
		}
		return true, nil
	}
	logger.Warn("svc", "enrolment not accepted yet; will retry", map[string]any{"outcome": res.Outcome.String()})
	return false, nil
}

// waitEnrolled retries enrolment until the node is enrolled, using exponential
// backoff with jitter, or until the context is cancelled. When there is no
// pending key and the node is not enrolled it keeps waiting for the
// administrator to run `dsc-agent enroll` (§7.2).
func (a *App) waitEnrolled(ctx context.Context, logger *logx.Logger) error {
	backoff := enrolRetryStart
	for {
		done, err := a.ensureEnrolled(ctx, logger)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		// Exponential backoff with 20% jitter (brief 11).
		wait := backoff + time.Duration(int64(backoff/5)*(randInt63()%5))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		backoff *= 2
		if backoff > enrolRetryMax {
			backoff = enrolRetryMax
		}
	}
}

// checkLcmNeutral verifies the LCM is still neutralised at each cycle and reports
// (does not fight) when someone changed it (WP8). It is the service's "state
// change" guard: it never re-applies, it only observes and logs.
func (a *App) checkLcmNeutral(ctx context.Context, logger *logx.Logger) {
	certID, err := a.currentCertID()
	if err != nil {
		logger.Warn("svc", "cannot check LCM neutrality: no certificate", map[string]any{"error": err.Error()})
		return
	}
	s, err := a.lcmManager().Read(ctx)
	if err != nil {
		logger.Warn("svc", "cannot read LCM to check neutrality", map[string]any{"error": err.Error()})
		return
	}
	if !lcm.IsNeutral(s, certID) {
		logger.Warn("svc", "LCM is no longer neutral; run `dsc-agent lcm restore` or re-install", map[string]any{"mode": s.ConfigurationMode, "refresh": s.RefreshMode})
	}
}
