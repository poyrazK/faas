package agentd

// adr: 20261227150000 §3 — a volume backup stores only the chunks its account
// does not have yet, and deleting a backup deletes its manifest alone. This
// loop deletes the chunks no manifest names any more, one account at a time.

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/volbackup"
)

const (
	// volumeChunksTick is how often the loop looks for the next account and
	// volumeChunksEvery how long it leaves one alone. Replicas may collect
	// one account at once: each fences its deletes.
	volumeChunksTick  = time.Minute
	volumeChunksEvery = 6 * time.Hour
	// volumeChunksTimeout bounds one account.
	volumeChunksTimeout = 30 * time.Minute
)

func (s *Sandboxes) collectVolumeChunks(ctx context.Context) {
	if !s.scfg.CollectVolumeChunks || s.scfg.Workspaces == nil {
		return
	}
	last := map[string]time.Time{}
	tick := time.NewTicker(volumeChunksTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		s.collectDueAccounts(ctx, last)
	}
}

// collectDueAccounts collects each account not collected lately; last is
// when each was.
func (s *Sandboxes) collectDueAccounts(ctx context.Context, last map[string]time.Time) {
	accounts, err := s.store.SandboxVolumeAccounts(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("agentd: volume chunk collection", "err", err)
		}
		return
	}
	for _, account := range accounts {
		if ctx.Err() != nil {
			return
		}
		now := s.now()
		if at, ok := last[account]; ok && now.Sub(at) < volumeChunksEvery {
			continue
		}
		// A failed account waits its turn too, so it cannot starve others.
		last[account] = now
		s.collectAccountChunks(ctx, account, now)
	}
}

func (s *Sandboxes) collectAccountChunks(ctx context.Context, account string, now time.Time) {
	ctx, cancel := context.WithTimeout(ctx, volumeChunksTimeout)
	defer cancel()
	// Read before the store is listed: every one of these must be listed.
	refs, err := s.store.StoredSandboxVolumeManifests(ctx, account)
	var got volbackup.Collected
	if err == nil {
		expect := make([]string, 0, len(refs))
		for _, r := range refs {
			expect = append(expect, volbackup.ManifestKey(account, r.VolumeID, r.VersionID))
		}
		got, err = volbackup.Collect(ctx, s.scfg.Workspaces, account, expect, now)
	}
	s.metrics.volumeChunksCollected(got.Deleted, err)
	if err != nil {
		s.log.Warn("agentd: volume chunks not collected", "account_id", account, "err", err)
		return
	}
	s.log.Info("agentd: volume chunks collected", "account_id", account, "manifests", got.Manifests, "chunks", got.Chunks,
		"unreferenced", got.Unreferenced, "deleted", got.Deleted, "took_ms", s.now().Sub(now).Milliseconds())
}
