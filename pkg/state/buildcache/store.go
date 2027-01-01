// Package buildcache indexes the shared build cache (ADR-20270101141700):
// which files an account's cache holds, when each was last used, and how much
// the cache saved. The files themselves are in platform storage.
package buildcache

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/buildcache/sqlc"
)

// The build tools the cache serves. Each has its own keys.
const (
	ToolTurborepo = "turborepo"
	ToolSccache   = "sccache"
	ToolGo        = "go"
	ToolGradle    = "gradle"
	ToolBazel     = "bazel"
	ToolNx        = "nx"
	ToolCcache    = "ccache"
)

// ErrNotFound means the cache has no such entry.
var ErrNotFound = errors.New("build cache: no such entry")

// noAccount sorts before every account in the sweep.
const noAccount = "00000000-0000-0000-0000-000000000000"

// Entry is one cached file.
type Entry struct {
	ID, AccountID, Tool, Key string
	// SizeBytes is 0 for an entry without a file.
	SizeBytes int64
	// TaskDurationMS is how long the cached task ran, as the uploader said.
	TaskDurationMS int64
	// Tag is the client's note on the file, such as a signature; the cache
	// never reads it.
	Tag        string
	LastUsedAt time.Time
}

// Activity counts what an account's builds did with the cache.
type Activity struct {
	Hits, Misses, Uploads, DownloadedBytes, UploadedBytes, SavedMS int64
}

// Usage is what an account's cache holds and did in the last days.
type Usage struct {
	Bytes, Entries int64
	Activity       Activity
}

// Deleted names a file whose entry is gone.
type Deleted struct{ ID, AccountID string }

// Account is one account with a cache. Plan is empty once it was deleted.
type Account struct{ ID, Plan string }

// Store reads and writes the index.
type Store struct {
	pool *pgxpool.Pool
	q    *sqlc.Queries
}

// New returns a Store on pool.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool, q: sqlc.New()} }

// Begin records a file before it is uploaded, so a crash leaves a row the
// sweep can clean up after.
func (s *Store) Begin(ctx context.Context, e Entry) error {
	if err := s.q.InsertUploading(ctx, s.pool, sqlc.InsertUploadingParams{ID: e.ID, AccountID: e.AccountID, Tool: e.Tool,
		CacheKey: e.Key, SizeBytes: e.SizeBytes, TaskDurationMs: e.TaskDurationMS, Tag: e.Tag}); err != nil {
		return fmt.Errorf("record build cache upload: %w", err)
	}
	return nil
}

// Discard gives up an upload; the sweep deletes whatever was stored.
func (s *Store) Discard(ctx context.Context, id string) error {
	if err := s.q.DiscardUpload(ctx, s.pool, id); err != nil {
		return fmt.Errorf("discard build cache upload: %w", err)
	}
	return nil
}

// Publish makes an uploaded file the entry for its key, in place of the one
// before, and drops the least recently used entries past capBytes.
func (s *Store) Publish(ctx context.Context, e Entry, capBytes int64) error {
	err := s.change(ctx, e.AccountID, func(tx pgx.Tx, t *totals) error {
		replaced, err := s.q.ReplaceLive(ctx, tx, sqlc.ReplaceLiveParams{AccountID: e.AccountID, Tool: e.Tool, CacheKey: e.Key})
		if err != nil {
			return err
		}
		t.remove(replaced)
		size, err := s.q.PublishUpload(ctx, tx, sqlc.PublishUploadParams{ID: e.ID, AccountID: e.AccountID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		t.bytes += size
		t.entries++
		return s.evict(ctx, tx, e.AccountID, capBytes, t)
	})
	if err != nil {
		return fmt.Errorf("publish build cache entry: %w", err)
	}
	return nil
}

// Find returns the live entry for key, or ErrNotFound.
func (s *Store) Find(ctx context.Context, accountID, tool, key string) (Entry, error) {
	row, err := s.q.FindLive(ctx, s.pool, sqlc.FindLiveParams{AccountID: accountID, Tool: tool, CacheKey: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, fmt.Errorf("find build cache entry: %w", err)
	}
	return Entry{ID: row.ID, AccountID: accountID, Tool: tool, Key: key, SizeBytes: row.SizeBytes, TaskDurationMS: row.TaskDurationMs,
		Tag: row.Tag, LastUsedAt: row.LastUsedAt.Time}, nil
}

// Touch marks an entry used now.
func (s *Store) Touch(ctx context.Context, id string) error {
	if err := s.q.TouchLive(ctx, s.pool, id); err != nil {
		return fmt.Errorf("touch build cache entry: %w", err)
	}
	return nil
}

// Drop removes one entry, as when its file is missing from storage.
func (s *Store) Drop(ctx context.Context, accountID, id string) error {
	err := s.change(ctx, accountID, func(tx pgx.Tx, t *totals) error {
		sizes, err := s.q.DeleteLive(ctx, tx, sqlc.DeleteLiveParams{ID: id, AccountID: accountID})
		t.remove(sizes)
		return err
	})
	if err != nil {
		return fmt.Errorf("drop build cache entry: %w", err)
	}
	return nil
}

// Clear removes every entry of the account and returns how many there were.
func (s *Store) Clear(ctx context.Context, accountID string) (int64, error) {
	return s.trim(ctx, accountID, 0, 0)
}

// Trim removes entries unused for idle and the least recently used ones past
// capBytes, and returns how many it removed.
func (s *Store) Trim(ctx context.Context, accountID string, capBytes int64, idle time.Duration) (int64, error) {
	return s.trim(ctx, accountID, capBytes, idle)
}

func (s *Store) trim(ctx context.Context, accountID string, capBytes int64, idle time.Duration) (int64, error) {
	var removed int64
	err := s.change(ctx, accountID, func(tx pgx.Tx, t *totals) error {
		before := t.entries
		for idle > 0 {
			sizes, err := s.q.DeleteIdle(ctx, tx, sqlc.DeleteIdleParams{AccountID: accountID, IdleSeconds: idle.Seconds(), Batch: api.BuildCacheSweepBatch})
			if err != nil {
				return err
			}
			t.remove(sizes)
			if len(sizes) < api.BuildCacheSweepBatch {
				break
			}
		}
		err := s.evict(ctx, tx, accountID, capBytes, t)
		removed = before - t.entries
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("trim build cache: %w", err)
	}
	return removed, nil
}

// evict drops the least recently used entries until the account holds at
// most capBytes. A cap of 0 also drops the entries without a file.
func (s *Store) evict(ctx context.Context, tx pgx.Tx, accountID string, capBytes int64, t *totals) error {
	for t.bytes > capBytes || capBytes == 0 && t.entries > 0 {
		sizes, err := s.q.DeleteOldest(ctx, tx, sqlc.DeleteOldestParams{AccountID: accountID, NeedBytes: max(t.bytes-capBytes, 1), Batch: api.BuildCacheSweepBatch})
		if err != nil {
			return err
		}
		if len(sizes) == 0 {
			return fmt.Errorf("the account's total is %d bytes with no entry left", t.bytes)
		}
		t.remove(sizes)
	}
	return nil
}

// totals are an account's live totals while its row is locked.
type totals struct{ bytes, entries int64 }

func (t *totals) remove(sizes []int64) {
	for _, n := range sizes {
		t.bytes -= n
		t.entries--
	}
}

// change runs fn with the account's row locked and stores the new totals.
func (s *Store) change(ctx context.Context, accountID string, fn func(pgx.Tx, *totals) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.EnsureAccount(ctx, tx, accountID); err != nil {
			return err
		}
		row, err := s.q.LockAccount(ctx, tx, accountID)
		if err != nil {
			return err
		}
		t := totals{bytes: row.LiveBytes, entries: row.LiveEntries}
		if err := fn(tx, &t); err != nil {
			return err
		}
		return s.q.SetAccountTotals(ctx, tx, sqlc.SetAccountTotalsParams{LiveBytes: t.bytes, LiveEntries: t.entries, AccountID: accountID})
	})
}

// Accounts lists accounts with a cache after the given ID, in ID order; an
// empty after starts from the first.
func (s *Store) Accounts(ctx context.Context, after string) ([]Account, error) {
	if after == "" {
		after = noAccount
	}
	rows, err := s.q.ListAccounts(ctx, s.pool, sqlc.ListAccountsParams{After: after, Batch: api.BuildCacheSweepBatch})
	if err != nil {
		return nil, fmt.Errorf("list build cache accounts: %w", err)
	}
	out := make([]Account, 0, len(rows))
	for _, r := range rows {
		out = append(out, Account{ID: r.AccountID, Plan: r.Plan})
	}
	return out, nil
}

// Forget removes the totals and counts of a deleted account whose cache is
// empty.
func (s *Store) Forget(ctx context.Context, accountID string) error {
	if err := s.q.ForgetAccount(ctx, s.pool, accountID); err != nil {
		return fmt.Errorf("forget build cache account: %w", err)
	}
	return nil
}

// Abandon gives up uploads that started more than older ago.
func (s *Store) Abandon(ctx context.Context, older time.Duration) error {
	if _, err := s.q.AbandonUploads(ctx, s.pool, older.Seconds()); err != nil {
		return fmt.Errorf("abandon build cache uploads: %w", err)
	}
	return nil
}

// Deleted lists files whose entries went more than grace ago.
func (s *Store) Deleted(ctx context.Context, grace time.Duration) ([]Deleted, error) {
	rows, err := s.q.ListDeleted(ctx, s.pool, sqlc.ListDeletedParams{GraceSeconds: grace.Seconds(), Batch: api.BuildCacheSweepBatch})
	if err != nil {
		return nil, fmt.Errorf("list deleted build cache files: %w", err)
	}
	out := make([]Deleted, 0, len(rows))
	for _, r := range rows {
		out = append(out, Deleted{ID: r.ID, AccountID: r.AccountID})
	}
	return out, nil
}

// Remove forgets a deleted entry whose file is gone.
func (s *Store) Remove(ctx context.Context, id string) error {
	if err := s.q.RemoveDeleted(ctx, s.pool, id); err != nil {
		return fmt.Errorf("remove build cache entry: %w", err)
	}
	return nil
}

// Record adds to the account's counts of today.
func (s *Store) Record(ctx context.Context, accountID string, a Activity) error {
	if err := s.q.AddDaily(ctx, s.pool, sqlc.AddDailyParams{AccountID: accountID, Hits: a.Hits, Misses: a.Misses, Uploads: a.Uploads,
		DownloadedBytes: a.DownloadedBytes, UploadedBytes: a.UploadedBytes, SavedMs: a.SavedMS}); err != nil {
		return fmt.Errorf("record build cache activity: %w", err)
	}
	return nil
}

// Prune deletes counts older than days.
func (s *Store) Prune(ctx context.Context, days int) error {
	if err := s.q.PruneDaily(ctx, s.pool, int32(days)); err != nil { //nolint:gosec // a constant number of days.
		return fmt.Errorf("prune build cache activity: %w", err)
	}
	return nil
}

// Usage is what the account's cache holds, and its activity in the last days.
func (s *Store) Usage(ctx context.Context, accountID string, days int) (Usage, error) {
	t, err := s.q.AccountTotals(ctx, s.pool, accountID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Usage{}, fmt.Errorf("read build cache totals: %w", err)
	}
	d, err := s.q.SumDaily(ctx, s.pool, sqlc.SumDailyParams{AccountID: accountID, Days: int32(days)}) //nolint:gosec // a constant number of days.
	if err != nil {
		return Usage{}, fmt.Errorf("read build cache activity: %w", err)
	}
	return Usage{Bytes: t.LiveBytes, Entries: t.LiveEntries, Activity: Activity{Hits: d.Hits, Misses: d.Misses, Uploads: d.Uploads,
		DownloadedBytes: d.DownloadedBytes, UploadedBytes: d.UploadedBytes, SavedMS: d.SavedMs}}, nil
}
