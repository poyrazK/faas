package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

func storageMB(bytes int64) float64 { return float64(bytes) / (1 << 20) }

func (s *Store) cacheSettings(ctx context.Context, tx pgx.Tx, account string) (*api.SandboxCachePolicy, sqlc.SandboxCacheSettingsRow, error) {
	row, err := s.q.SandboxCacheSettings(ctx, tx, account)
	if err != nil {
		return nil, row, err
	}
	var policy *api.SandboxCachePolicy
	if err := json.Unmarshal(row.Policy, &policy); err != nil {
		return nil, row, err
	}
	if policy != nil {
		if err := policy.Validate(); err != nil {
			return nil, row, err
		}
	}
	return policy, row, nil
}

// A preview observes a single quota snapshot. It never locks cache entries,
// touches their last-use times or exposes their keys and archive references.
func (s *Store) SandboxStorageInsights(ctx context.Context, account string, quota int64, proposed *api.SandboxCachePolicy) (api.SandboxStorageInsights, error) {
	var out api.SandboxStorageInsights
	if proposed != nil {
		if err := proposed.Validate(); err != nil {
			return out, err
		}
	}
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		b, err := s.q.SandboxStorageBreakdown(ctx, tx, account)
		if err != nil {
			return err
		}
		profiles, err := s.q.SandboxBrowserProfileBytesUsed(ctx, tx, account)
		if err != nil {
			return err
		}
		out.ActivePolicy, _, err = s.cacheSettings(ctx, tx, account)
		if err != nil {
			return err
		}
		rows, err := s.q.SandboxCacheInventory(ctx, tx, account)
		if err != nil {
			return err
		}
		out.Breakdown = api.SandboxStorageBreakdown{
			DependencyCacheMB: storageMB(b.Caches), ArtifactsMB: storageMB(b.Artifacts),
			SourceSnapshotsMB: storageMB(b.Sources), OtherSnapshotsMB: storageMB(b.Workspaces),
			BrowserProfilesMB: storageMB(profiles), PendingUploadsMB: storageMB(b.Pending), AwaitingSweepMB: storageMB(b.Deleting),
		}
		used := b.Caches + b.Artifacts + b.Sources + b.Workspaces + profiles + b.Pending + b.Deleting
		out.QuotaMB, out.UsedMB, out.AvailableMB = storageMB(quota), storageMB(used), storageMB(max(0, quota-used))
		out.CacheEntries = len(rows)
		for _, row := range rows {
			if row.Protected {
				out.ProtectedEntries++
				out.ProtectedMB += storageMB(row.SizeBytes)
			} else {
				out.ReclaimableMB += storageMB(row.SizeBytes)
			}
		}
		policy := proposed
		if policy == nil {
			policy = out.ActivePolicy
		}
		if policy != nil {
			plan, _ := planCacheCleanup(rows, *policy)
			out.Cleanup = &plan
		}
		return nil
	})
	return out, err
}

// The policy becomes due on the next worker pass. Updates, removal and
// enforcement share the same account lock as job admission and publication.
func (s *Store) SetSandboxCachePolicy(ctx context.Context, account string, policy *api.SandboxCachePolicy) error {
	if policy != nil {
		if err := policy.Validate(); err != nil {
			return err
		}
	}
	return s.locked(ctx, account, func(tx pgx.Tx) error {
		if policy == nil {
			return s.q.DeleteSandboxCachePolicy(ctx, tx, account)
		}
		data, err := json.Marshal(policy)
		if err != nil {
			return err
		}
		return s.q.PutSandboxCachePolicy(ctx, tx, sqlc.PutSandboxCachePolicyParams{AccountID: account, Policy: data})
	})
}

// Rows arrive oldest first, with snapshot ID as the tie-breaker. Drop idle
// entries and individually oversized fills before displacing useful caches.
// The zero policy preserves the original count limit for all accounts.
func planCacheCleanup(rows []sqlc.SandboxCacheInventoryRow, policy api.SandboxCachePolicy) (api.SandboxCacheCleanup, []string) {
	plan := api.SandboxCacheCleanup{Policy: policy}
	var limit, remaining, removed int64
	if policy.MaxCacheMB != nil {
		limit = int64(*policy.MaxCacheMB) << 20
	}
	var evict []string
	drop := func(r sqlc.SandboxCacheInventoryRow) {
		evict = append(evict, r.SnapshotID)
		remaining -= r.SizeBytes
		removed += r.SizeBytes
	}
	for _, r := range rows {
		remaining += r.SizeBytes
		if r.Protected {
			continue
		}
		if policy.CacheIdleDays != nil && int(r.IdleDays) >= *policy.CacheIdleDays {
			drop(r)
			plan.IdleEntries++
		} else if limit > 0 && r.SizeBytes > limit {
			drop(r)
		}
	}
	for _, r := range rows {
		if len(rows)-len(evict) <= api.SandboxJobCacheEntriesMax && (limit == 0 || remaining <= limit) {
			break
		}
		if !r.Protected && !slices.Contains(evict, r.SnapshotID) {
			drop(r)
		}
	}
	plan.WouldDeleteEntries = len(evict)
	plan.OverBudgetEntries = len(evict) - plan.IdleEntries
	plan.WouldDeleteMB, plan.RemainingMB = storageMB(removed), storageMB(remaining)
	if limit > 0 {
		plan.OverBudgetMB = storageMB(max(0, remaining-limit))
	}
	return plan, evict
}

// Called under the account lock. Take locks before reading eligibility so a
// concurrent restore either holds a lease or misses the evicted key.
func (s *Store) trimSandboxCache(ctx context.Context, tx pgx.Tx, account string) ([]string, error) {
	policy, stats, err := s.cacheSettings(ctx, tx, account)
	if err != nil || stats.Entries == 0 {
		return nil, err
	}
	if policy == nil {
		policy = &api.SandboxCachePolicy{}
	}
	// Most fills fit. Avoid scanning any session, job or plan references
	// unless at least one limit can actually trigger an eviction.
	if stats.Entries <= api.SandboxJobCacheEntriesMax &&
		(policy.MaxCacheMB == nil || stats.TotalBytes <= int64(*policy.MaxCacheMB)<<20) &&
		(policy.CacheIdleDays == nil || int(stats.OldestDays) < *policy.CacheIdleDays) {
		return nil, nil
	}
	if err := s.q.LockSandboxCacheEntries(ctx, tx, account); err != nil {
		return nil, err
	}
	rows, err := s.q.SandboxCacheInventory(ctx, tx, account)
	if err != nil {
		return nil, err
	}
	_, ids := planCacheCleanup(rows, *policy)
	if len(ids) == 0 {
		return nil, nil
	}
	n, err := s.q.EvictSandboxJobCache(ctx, tx, sqlc.EvictSandboxJobCacheParams{AccountID: account, SnapshotIds: ids})
	if err != nil {
		return nil, err
	}
	if n != int64(len(ids)) {
		return nil, fmt.Errorf("cache cleanup changed %d of %d snapshots", n, len(ids))
	}
	return ids, nil
}

// Bound work on the existing job maintenance loop. Competing replicas
// recheck the due time under the lock, and failed transactions remain due.
func (s *Store) pruneSandboxCachePolicies(ctx context.Context) error {
	accounts, err := s.q.DueSandboxCachePolicies(ctx, s.pool, 8)
	if err != nil {
		return err
	}
	var errs []error
	for _, account := range accounts {
		err := s.locked(ctx, account, func(tx pgx.Tx) error {
			n, err := s.q.ClaimSandboxCachePolicy(ctx, tx, account)
			if err != nil || n == 0 {
				return err
			}
			if err := s.q.PruneSandboxJobCache(ctx, tx, account); err != nil {
				return err
			}
			_, err = s.trimSandboxCache(ctx, tx, account)
			return err
		})
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
