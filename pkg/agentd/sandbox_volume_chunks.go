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
	// volumeChunksEvery how long it leaves one alone. Replicas take turns on
	// an account (CollectSandboxVolumeChunks' lock).
	volumeChunksTick  = time.Minute
	volumeChunksEvery = 6 * time.Hour
	// volumeChunksTimeout bounds one account.
	volumeChunksTimeout = 30 * time.Minute
)

func (s *Sandboxes) collectVolumeChunks(ctx context.Context) {
	if !s.scfg.CollectVolumeChunks || s.scfg.Workspaces == nil {
		return
	}
	tick := time.NewTicker(volumeChunksTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		s.CollectVolumeChunksOnce(ctx)
	}
}

// CollectVolumeChunksOnce collects each account not collected lately. One
// call runs at a time.
func (s *Sandboxes) CollectVolumeChunksOnce(ctx context.Context) {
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
		if at, ok := s.chunksCollected[account]; ok && now.Sub(at) < volumeChunksEvery {
			continue
		}
		// A failed account waits its turn too, so it cannot starve others.
		s.chunksCollected[account] = now
		s.collectAccountChunks(ctx, account, now)
	}
}

func (s *Sandboxes) collectAccountChunks(ctx context.Context, account string, now time.Time) {
	ctx, cancel := context.WithTimeout(ctx, volumeChunksTimeout)
	defer cancel()
	var got volbackup.Collected
	mine, err := s.store.CollectSandboxVolumeChunks(ctx, account, func(ctx context.Context) error {
		// Read before the store is listed: every one of these must be listed.
		refs, err := s.store.StoredSandboxVolumeManifests(ctx, account)
		if err != nil {
			return err
		}
		expect := make([]string, 0, len(refs))
		for _, r := range refs {
			expect = append(expect, volbackup.ManifestKey(account, r.VolumeID, r.VersionID))
		}
		got, err = volbackup.Collect(ctx, s.scfg.Workspaces, account, expect, now)
		return err
	})
	if err == nil && !mine {
		return // another replica collects it
	}
	s.metrics.volumeChunksCollected(got.Deleted, err)
	if err != nil {
		s.log.Warn("agentd: volume chunks not collected", "account_id", account, "err", err)
		return
	}
	s.log.Info("agentd: volume chunks collected", "account_id", account, "manifests", got.Manifests, "chunks", got.Chunks,
		"unreferenced", got.Unreferenced, "deleted", got.Deleted, "took_ms", s.now().Sub(now).Milliseconds())
}
