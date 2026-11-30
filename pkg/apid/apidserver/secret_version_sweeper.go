package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

const secretVersionSweepInterval = time.Hour

// runSecretVersionSweeper deletes retained secret versions older than 30
// days (ADR-20261128195037 §2). The recording trigger keeps at most 10 per
// key; this bounds their age, including keys that never change again.
func (s *server) runSecretVersionSweeper(ctx context.Context) {
	store, ok := s.store.(state.SecretVersionStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(secretVersionSweepInterval)
	defer ticker.Stop()
	for {
		sweepSecretVersions(ctx, store, time.Now().UTC(), func(msg string, args ...any) {
			if s.log != nil {
				s.log.Warn(msg, args...)
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sweepSecretVersions deletes expired versions in batches until a batch
// comes back short.
func sweepSecretVersions(ctx context.Context, store state.SecretVersionStore, now time.Time, warn func(string, ...any)) {
	before := now.Add(-state.SecretVersionRetention)
	for ctx.Err() == nil {
		n, err := store.SweepSecretVersions(ctx, before)
		if err != nil {
			if ctx.Err() == nil {
				warn("secret version sweep failed", "err", err)
			}
			return
		}
		if n < 1000 {
			return
		}
	}
}
