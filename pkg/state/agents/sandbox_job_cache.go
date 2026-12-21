package agents

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// The lookup digest and the internal archive reference are never log fields.
type SandboxJobCacheProgress struct {
	Result     api.SandboxJobCacheResult `json:"result"`
	Digest     string                    `json:"digest,omitempty"`
	SnapshotID string                    `json:"snapshot_id,omitempty"`
	Attempted  bool                      `json:"attempted,omitempty"`
}

func (s *Store) LookupSandboxJobCache(ctx context.Context, account, key string) (string, error) {
	id, err := s.q.TouchSandboxJobCache(ctx, s.pool, sqlc.TouchSandboxJobCacheParams{AccountID: account, CacheKey: key, RestoreSeconds: api.SandboxJobCacheOperationSec})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// sandboxJobCachePublishTimeout bounds the terminal checkpoint's cache
// transaction, which waits for the account lock and may trim the cache. One
// second was short enough that a job's first cache fill on prod fell back to
// saving the job without its cache.
const sandboxJobCachePublishTimeout = 5 * time.Second

// Publish immutable entries in the terminal checkpoint's transaction. A
// cancelled job or a worker with an expired lease can never populate a cache.
func (s *Store) finishCachedJob(ctx context.Context, j SandboxJob, delay time.Duration, release bool) error {
	if !slices.ContainsFunc(j.Progress.Cache, func(c SandboxJobCacheProgress) bool { return c.SnapshotID != "" }) {
		return s.saveJob(ctx, s.pool, j, delay, release)
	}
	cached := j
	cached.Progress.Cache = slices.Clone(j.Progress.Cache)
	narrow, cancel := context.WithTimeout(ctx, sandboxJobCachePublishTimeout)
	defer cancel()
	err := s.locked(narrow, j.AccountID, func(tx pgx.Tx) error {
		if err := s.q.PruneSandboxJobCache(narrow, tx, j.AccountID); err != nil {
			return err
		}
		for i, c := range cached.Progress.Cache {
			if c.SnapshotID == "" {
				continue
			}
			rows, err := s.q.PutSandboxJobCache(narrow, tx, sqlc.PutSandboxJobCacheParams{
				AccountID: j.AccountID, SandboxID: j.SandboxID, SnapshotID: c.SnapshotID, CacheKey: c.Digest,
			})
			if err != nil {
				return err
			}
			cached.Progress.Cache[i].Result.Saved = rows == 1
			if rows == 0 {
				// A concurrent successful job may have populated the same immutable key.
				winner, err := s.q.TouchSandboxJobCache(narrow, tx, sqlc.TouchSandboxJobCacheParams{AccountID: j.AccountID, CacheKey: c.Digest, RestoreSeconds: api.SandboxJobCacheOperationSec})
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				if winner != "" && winner != c.SnapshotID {
					if _, err = s.q.RequestSandboxSnapshotDelete(narrow, tx, sqlc.RequestSandboxSnapshotDeleteParams{AccountID: j.AccountID, SnapshotID: c.SnapshotID}); err != nil {
						return err
					}
				}
			}
		}
		evicted, err := s.trimSandboxCache(narrow, tx, j.AccountID)
		if err != nil {
			return err
		}
		for i := range cached.Progress.Cache {
			if slices.Contains(evicted, cached.Progress.Cache[i].SnapshotID) {
				cached.Progress.Cache[i].Result.Saved = false
			}
		}
		return s.saveJob(narrow, tx, cached, delay, release)
	})
	if err == nil || errors.Is(err, ErrSandboxJobLeaseLost) {
		return err
	}
	// A cache failure must not turn a successful command into a failed job,
	// but it leaves the next run without its cache: say why. The archives
	// stay unreferenced and expire with the account's snapshots.
	s.logger().Warn("agents: sandbox job cache not published", "account_id", j.AccountID, "job_id", j.ID, "err", err)
	return s.saveJob(ctx, s.pool, j, delay, release)
}
