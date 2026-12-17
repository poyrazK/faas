package builderd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

const sourceObjectPrefix = "sources/"

// SourceGCSweepOnce removes expired source handoffs when their builds finish
// or the recovery window passes without a build.
func SourceGCSweepOnce(ctx context.Context, backend storage.StorageBackend, store state.Store, maxAge time.Duration, now time.Time, log *slog.Logger) (int, error) {
	if backend == nil {
		return 0, nil
	}
	if store == nil {
		return 0, errors.New("builderd: source gc: nil state store")
	}
	if maxAge <= 0 {
		return 0, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	if log == nil {
		log = slog.Default()
	}

	lister, ok := backend.(storage.LocalArtifactLister)
	if !ok {
		return 0, errors.New("builderd: source gc: storage backend does not support List")
	}
	keys, err := lister.List(ctx, sourceObjectPrefix)
	if err != nil {
		return 0, fmt.Errorf("builderd: source gc: list: %w", err)
	}

	var candidates []string
	for _, key := range keys {
		collectible, err := state.SourceArchiveCollectible(ctx, store, key, now, maxAge)
		if err != nil {
			// Do not delete anything from a pass that could not check references.
			return 0, fmt.Errorf("builderd: source gc: lookup source %s: %w", key, err)
		}
		if collectible {
			candidates = append(candidates, key)
		}
	}

	var deleteErrs []error
	deleted := 0
	for _, key := range candidates {
		removed, err := state.DeleteSourceArchive(ctx, store, key, now, maxAge, func() error { return backend.Delete(ctx, key) })
		if err != nil {
			deleteErrs = append(deleteErrs, fmt.Errorf("%s: %w", key, err))
			continue
		}
		if !removed {
			continue
		}
		deleted++
		log.Info("builderd: removed expired source archive", "key", key, "cutoff", now.Add(-maxAge).Format(time.RFC3339))
	}
	if len(deleteErrs) != 0 {
		return deleted, fmt.Errorf("builderd: source gc: delete: %w", errors.Join(deleteErrs...))
	}
	return deleted, nil
}

// SourceGCSweepLoop runs source-object retention on a fixed cadence. It is
// separate from cache GC because source cleanup is registry/DB I/O while
// cache cleanup is local filesystem work.
func SourceGCSweepLoop(ctx context.Context, backend storage.StorageBackend, store state.Store, interval, maxAge time.Duration, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		n, err := SourceGCSweepOnce(ctx, backend, store, maxAge, time.Now(), log)
		if err != nil {
			log.Warn("builderd: source gc sweep", "err", err, "deleted", n)
		}
	}
}
