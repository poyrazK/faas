package buildcache

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
)

// RunStats writes the collected counts every few seconds, and once more when
// ctx ends.
func (h *Handler) RunStats(ctx context.Context) {
	t := time.NewTicker(api.BuildCacheStatsInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.BuildCacheStatsInterval)
			defer cancel()
			h.FlushStats(last)
			return
		case <-t.C:
			h.FlushStats(ctx)
		}
	}
}

// FlushStats writes the collected counts. Counts that cannot be written are
// kept for the next time.
func (h *Handler) FlushStats(ctx context.Context) {
	for accountID, a := range h.stats.take() {
		if err := h.index.Record(ctx, accountID, a); err != nil {
			h.stats.add(accountID, a)
			h.warn("build cache counts not written", err, "account_id", accountID)
		}
	}
}

// RunSweep deletes files nobody needs every minute, and every quarter of an
// hour brings each account back to its plan.
func (h *Handler) RunSweep(ctx context.Context) {
	t := time.NewTicker(api.BuildCacheSweepInterval)
	defer t.Stop()
	var trimmed time.Time
	for {
		if time.Since(trimmed) >= api.BuildCacheTrimInterval {
			h.Trim(ctx)
			trimmed = time.Now()
		}
		h.DeleteFiles(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Trim removes idle entries, entries past a plan that shrank, and everything
// of accounts that are gone.
func (h *Handler) Trim(ctx context.Context) {
	h.warn("build cache uploads not abandoned", h.index.Abandon(ctx, api.BuildCacheUploadExpiry))
	h.warn("build cache counts not pruned", h.index.Prune(ctx, api.BuildCacheStatsKept))
	for after := ""; ; {
		accounts, err := h.index.Accounts(ctx, after)
		if err != nil {
			h.warn("build cache accounts not listed", err)
			return
		}
		for _, a := range accounts {
			after = a.ID
			if _, err := h.index.Trim(ctx, a.ID, api.BuildCacheMaxBytes(api.Plan(a.Plan)), api.BuildCacheIdle); err != nil {
				h.warn("build cache not trimmed", err, "account_id", a.ID)
			} else if a.Plan == "" {
				h.warn("build cache account not forgotten", h.index.Forget(ctx, a.ID), "account_id", a.ID)
			}
		}
		if len(accounts) < api.BuildCacheSweepBatch {
			return
		}
	}
}

// DeleteFiles deletes the files of removed entries. It stops at the first
// failure, which is most likely the storage's, until the next sweep.
func (h *Handler) DeleteFiles(ctx context.Context) {
	for {
		files, err := h.index.Deleted(ctx, api.BuildCacheDeleteGrace)
		if err != nil || len(files) == 0 {
			h.warn("deleted build cache files not listed", err)
			return
		}
		blobs, err := h.blobs(ctx)
		if err != nil {
			h.warn("build cache storage not opened", err)
			return
		}
		for _, f := range files {
			err := blobs.Delete(ctx, blobKey(f.AccountID, f.ID))
			if err == nil || storage.IsNotFound(err) {
				err = h.index.Remove(ctx, f.ID)
			}
			if err != nil {
				h.warn("build cache file not deleted", err, "entry_id", f.ID)
				return
			}
		}
	}
}
