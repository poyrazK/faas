package agentd

// adr: 20261122132055 §8 — the sweep meters the bytes paused sessions keep
// stored, per UTC hour and account. §8 amendment 1: every sweep records and
// a row keeps the hour's peak; hours no sweep ran in
// (agentd was down) are filled, up to storageBackfillHours, from what the
// first sweep after them sees.
// Metered dark: nothing bills it until its price is set.
//
// adr: 20261209094558 §1.6, §2.6 — volume bytes count each account's
// distinct chunks once across its paused sessions, checkpoints and named
// volume versions: the sweep reads their manifests (immutable, so parsed
// chunk sets are cached) and passes the totals. A manifest it cannot read
// (not uploaded yet) counts its data chunks, as the per-backup sum did.

import (
	"context"
	"encoding/hex"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/volbackup"
)

// storageBackfillHours caps the hours a sweep fills after agentd was down:
// stored bytes change only through agentd, so the first sweep after a gap
// sees what was stored during it.
const storageBackfillHours = 24

// meterStorage runs on every sweep. It records the current hour (a row
// keeps its peak) and, first, every hour since the last recorded sweep,
// then records this sweep's hour.
func (s *Sandboxes) meterStorage(ctx context.Context) error {
	dedup, err := s.dedupVolumeBytes(ctx)
	if err != nil {
		s.log.Warn("agentd: sandbox storage dedup failed; volume bytes are summed per backup", "err", err)
		dedup = nil
	}
	now := s.now().UTC().Truncate(time.Hour)
	last, ok, err := s.store.LastSandboxStorageSweep(ctx)
	if err != nil {
		return err
	}
	for _, hour := range storageHoursToMeter(last, ok, now) {
		n, err := s.store.RecordSandboxStorageHour(ctx, hour, dedup)
		if err != nil {
			return err
		}
		if n > 0 {
			s.log.Info("agentd: metered sandbox storage", "hour", hour, "accounts", n)
		}
	}
	return s.store.RecordSandboxStorageSweep(ctx, now)
}

// storageHoursToMeter is the hours a sweep at now records: the missed hours
// after last (at most storageBackfillHours, the newest kept), then now.
// Before the first recorded sweep there is nothing to fill.
func storageHoursToMeter(last time.Time, ok bool, now time.Time) []time.Time {
	var hours []time.Time
	if ok {
		from := last.Add(time.Hour)
		if earliest := now.Add(-storageBackfillHours * time.Hour); from.Before(earliest) {
			from = earliest
		}
		for h := from; h.Before(now); h = h.Add(time.Hour) {
			hours = append(hours, h)
		}
	}
	return append(hours, now)
}

// dedupVolumeBytes is each metered account's volume bytes, every distinct
// chunk counted once.
func (s *Sandboxes) dedupVolumeBytes(ctx context.Context) (map[string]int64, error) {
	if s.scfg.Workspaces == nil {
		return nil, nil
	}
	refs, err := s.store.MeteredSandboxVolumeManifests(ctx)
	if err != nil {
		return nil, err
	}
	distinct := map[string]map[[32]byte]struct{}{}
	unread := map[string]int64{}
	for _, r := range refs {
		chunks, ok := s.manifests.chunks(ctx, s, r.AccountID, r.OwnerID, r.ManifestID)
		if !ok {
			unread[r.AccountID] += int64(r.DataChunks)
			continue
		}
		set := distinct[r.AccountID]
		if set == nil {
			set = map[[32]byte]struct{}{}
			distinct[r.AccountID] = set
		}
		for _, c := range chunks {
			set[c] = struct{}{}
		}
	}
	out := make(map[string]int64, len(distinct)+len(unread))
	for acct, set := range distinct {
		out[acct] = int64(len(set)) * volbackup.ChunkBytes
	}
	for acct, n := range unread {
		out[acct] += n * volbackup.ChunkBytes
	}
	return out, nil
}

// manifestChunkCacheMax bounds the chunk hashes the cache holds (32 bytes
// each).
const manifestChunkCacheMax = 2 << 20

// manifestChunkCache keeps the data chunks of manifests the meter read;
// a manifest never changes once stored. It forgets the oldest entries past
// manifestChunkCacheMax hashes.
type manifestChunkCache struct {
	mu      sync.Mutex
	entries map[string][][32]byte
	order   []string
	total   int
}

func (c *manifestChunkCache) chunks(ctx context.Context, s *Sandboxes, accountID, ownerID, manifestID string) ([][32]byte, bool) {
	key := volbackup.ManifestKey(accountID, ownerID, manifestID)
	c.mu.Lock()
	got, ok := c.entries[key]
	c.mu.Unlock()
	if ok {
		return got, true
	}
	m, err := volbackup.ReadManifest(ctx, s.scfg.Workspaces, accountID, ownerID, manifestID)
	if err != nil {
		return nil, false
	}
	out := make([][32]byte, 0, len(m.Chunks))
	for _, h := range m.Chunks {
		var b [32]byte
		// "" is a chunk of zeros, never stored.
		if len(h) != 2*len(b) {
			continue
		}
		if _, err := hex.Decode(b[:], []byte(h)); err != nil {
			continue
		}
		out = append(out, b)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string][][32]byte{}
	}
	if _, ok := c.entries[key]; !ok {
		c.entries[key] = out
		c.order = append(c.order, key)
		c.total += len(out)
		for c.total > manifestChunkCacheMax && len(c.order) > 1 {
			old := c.order[0]
			c.order = c.order[1:]
			c.total -= len(c.entries[old])
			delete(c.entries, old)
		}
	}
	return out, true
}
