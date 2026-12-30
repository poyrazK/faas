// adr: 20261026181418 — a starting imaged stages a base again when another
// node's release changed it, instead of exiting.
package imaged

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

const (
	// startupBaseRetryEvery is the pause before a base is staged again. It
	// is short because the other node has already published: waiting longer
	// only gives it time to publish once more.
	startupBaseRetryEvery = 5 * time.Second
	// startupBaseRetryWindow bounds the retries of one start, counted from
	// its first conflict and shared by every base. The unit's
	// TimeoutStartSec is 45 min, and the slowest start that restaged every
	// base took 18 (rc.415).
	startupBaseRetryWindow = 20 * time.Minute
)

// startupBaseRetry is the retry budget of one imaged start. Only the startup
// goroutine uses it. A nil value retries nothing.
type startupBaseRetry struct {
	now   func() time.Time
	wait  func(context.Context, time.Duration) error
	first time.Time
}

func newStartupBaseRetry() *startupBaseRetry {
	return &startupBaseRetry{now: time.Now, wait: waitContext}
}

// again reports whether the start may stage a conflicting base once more. The
// first conflict opens the window.
func (r *startupBaseRetry) again() bool {
	if r == nil {
		return false
	}
	now := r.now()
	if r.first.IsZero() {
		r.first = now
	}
	return now.Sub(r.first) < startupBaseRetryWindow
}

// RetryStaleBase runs stage, a boot-critical base staging of this imaged's
// start, and runs it again while it fails because another node published a
// different base for the same key. During a rollout two releases pin different
// base images and share the catalogue's current producer, so a deploy on the
// node not yet updated can take a parent away while this node builds on it
// (production-us, 2026-12-24, rc.421: bhs-2's imaged exited on this and
// stopped the rollout). Staging is idempotent, and one attempt that the other
// node does not interrupt is enough. Any other error returns at once.
func (h *Handler) RetryStaleBase(ctx context.Context, base string, stage func() error) error {
	for attempt := 1; ; attempt++ {
		err := stage()
		if !errors.Is(err, state.ErrApplicationStandardRuntimeStale) || !h.startupBaseRetry.again() {
			return err
		}
		h.log.Warn("imaged: another node changed a base while it was staged; staging it again",
			"base", base, "attempt", attempt, "retry_in", startupBaseRetryEvery, "err", err)
		if h.startupBaseRetry.wait(ctx, startupBaseRetryEvery) != nil {
			return err
		}
	}
}

func waitContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
