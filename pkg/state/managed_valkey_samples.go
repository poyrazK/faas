package state

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ManagedValkeyCacheSample is one INFO sample of a managed Redis cache
// (ADR-20261116192126 amendment 2). The counters are Valkey's own, since the
// run started.
type ManagedValkeyCacheSample struct {
	AppID            string
	SampledAt        time.Time
	DeploymentID     string
	InstanceID       string
	RunID            string
	UsedMemoryBytes  int64
	RSSBytes         int64
	MaxmemoryBytes   int64
	Keys             int64
	EvictedKeys      int64
	ExpiredKeys      int64
	KeyspaceHits     int64
	KeyspaceMisses   int64
	ConnectedClients int
	UptimeSeconds    int64
}

// ManagedValkeyCacheWindowStats are a cache's alert metrics over a window.
type ManagedValkeyCacheWindowStats struct {
	// MaxUsedPct is the highest used_memory as a percentage of maxmemory.
	MaxUsedPct float64
	// EvictedKeys is the evictions in the window.
	EvictedKeys int64
	// Resets is how many times Valkey restarted empty on the same
	// deployment: no resize or update moved it.
	Resets  int64
	Samples int64
}

// ManagedValkeyCacheSampleRetention is how long samples are kept.
const ManagedValkeyCacheSampleRetention = 7 * 24 * time.Hour

// ManagedValkeyStatsStore records and reads cache usage samples. It is
// optional: gatewayd-internal skips sampling on a store without it, apid
// shows no usage, and the evaluator degrades cache alert rules.
type ManagedValkeyStatsStore interface {
	// RecordManagedValkeyCacheSample stores one sample; a second sample of
	// the same cache at the same instant is dropped.
	RecordManagedValkeyCacheSample(ctx context.Context, sample ManagedValkeyCacheSample) error
	// LatestManagedValkeyCacheSample returns ErrNotFound for a cache with
	// no sample.
	LatestManagedValkeyCacheSample(ctx context.Context, appID string) (ManagedValkeyCacheSample, error)
	// ManagedValkeyCacheWindowStats summarises the samples in [since, until].
	ManagedValkeyCacheWindowStats(ctx context.Context, appID string, since, until time.Time) (ManagedValkeyCacheWindowStats, error)
	// DeleteManagedValkeyCacheSamplesBefore deletes up to maxRows samples
	// taken before cutoff.
	DeleteManagedValkeyCacheSamplesBefore(ctx context.Context, cutoff time.Time, maxRows int) (int64, error)
}

var (
	_ ManagedValkeyStatsStore = (*PgStore)(nil)
	_ ManagedValkeyStatsStore = (*MemStore)(nil)
)

// RecordManagedValkeyCacheSample runs the sqlc InsertManagedValkeyCacheSample
// query, which works out the eviction delta and the reset flag.
func (s *PgStore) RecordManagedValkeyCacheSample(ctx context.Context, sample ManagedValkeyCacheSample) error {
	_, err := sqlc.New().InsertManagedValkeyCacheSample(ctx, s.pool, sqlc.InsertManagedValkeyCacheSampleParams{
		AppID:            uuidToPgtype(sample.AppID),
		SampledAt:        pgtype.Timestamptz{Time: sample.SampledAt, Valid: true},
		DeploymentID:     sample.DeploymentID,
		InstanceID:       sample.InstanceID,
		RunID:            sample.RunID,
		UsedMemoryBytes:  sample.UsedMemoryBytes,
		RssBytes:         sample.RSSBytes,
		MaxmemoryBytes:   sample.MaxmemoryBytes,
		Keys:             sample.Keys,
		EvictedKeys:      sample.EvictedKeys,
		ExpiredKeys:      sample.ExpiredKeys,
		KeyspaceHits:     sample.KeyspaceHits,
		KeyspaceMisses:   sample.KeyspaceMisses,
		ConnectedClients: int32(min(sample.ConnectedClients, 1<<31-1)), //nolint:gosec // clamped
		UptimeSeconds:    sample.UptimeSeconds,
	})
	return mapErr(err)
}

// LatestManagedValkeyCacheSample runs the sqlc LatestManagedValkeyCacheSample
// query.
func (s *PgStore) LatestManagedValkeyCacheSample(ctx context.Context, appID string) (ManagedValkeyCacheSample, error) {
	row, err := sqlc.New().LatestManagedValkeyCacheSample(ctx, s.pool, uuidToPgtype(appID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ManagedValkeyCacheSample{}, ErrNotFound
	}
	if err != nil {
		return ManagedValkeyCacheSample{}, mapErr(err)
	}
	return ManagedValkeyCacheSample{
		AppID: appID, SampledAt: row.SampledAt.Time,
		UsedMemoryBytes: row.UsedMemoryBytes, RSSBytes: row.RssBytes, MaxmemoryBytes: row.MaxmemoryBytes,
		Keys: row.Keys, EvictedKeys: row.EvictedKeys, ExpiredKeys: row.ExpiredKeys,
		KeyspaceHits: row.KeyspaceHits, KeyspaceMisses: row.KeyspaceMisses,
		ConnectedClients: int(row.ConnectedClients), UptimeSeconds: row.UptimeSeconds,
	}, nil
}

// ManagedValkeyCacheWindowStats runs the sqlc ManagedValkeyCacheWindowStats
// query.
func (s *PgStore) ManagedValkeyCacheWindowStats(ctx context.Context, appID string, since, until time.Time) (ManagedValkeyCacheWindowStats, error) {
	row, err := sqlc.New().ManagedValkeyCacheWindowStats(ctx, s.pool, sqlc.ManagedValkeyCacheWindowStatsParams{
		AppID: uuidToPgtype(appID),
		Since: pgtype.Timestamptz{Time: since, Valid: true},
		Until: pgtype.Timestamptz{Time: until, Valid: true},
	})
	if err != nil {
		return ManagedValkeyCacheWindowStats{}, mapErr(err)
	}
	return ManagedValkeyCacheWindowStats{MaxUsedPct: row.MaxUsedPct, EvictedKeys: row.EvictedKeys, Resets: row.Resets, Samples: row.Samples}, nil
}

// DeleteManagedValkeyCacheSamplesBefore runs the sqlc
// DeleteManagedValkeyCacheSamplesBefore query.
func (s *PgStore) DeleteManagedValkeyCacheSamplesBefore(ctx context.Context, cutoff time.Time, maxRows int) (int64, error) {
	n, err := sqlc.New().DeleteManagedValkeyCacheSamplesBefore(ctx, s.pool, sqlc.DeleteManagedValkeyCacheSamplesBeforeParams{
		Cutoff:  pgtype.Timestamptz{Time: cutoff, Valid: true},
		MaxRows: int32(min(maxRows, 1<<31-1)), //nolint:gosec // clamped
	})
	return n, mapErr(err)
}

// managedValkeySampleLog is MemStore's sample table.
type managedValkeySampleLog struct {
	mu   sync.Mutex
	rows map[string][]memValkeySample // app id -> samples, oldest first
}

type memValkeySample struct {
	ManagedValkeyCacheSample
	evictedDelta int64
	reset        bool
}

// RecordManagedValkeyCacheSample implements ManagedValkeyStatsStore with the
// same delta and reset rules as the SQL query.
func (m *MemStore) RecordManagedValkeyCacheSample(_ context.Context, sample ManagedValkeyCacheSample) error {
	log := &m.managedValkeySamples
	log.mu.Lock()
	defer log.mu.Unlock()
	if log.rows == nil {
		log.rows = map[string][]memValkeySample{}
	}
	rows := log.rows[sample.AppID]
	row := memValkeySample{ManagedValkeyCacheSample: sample}
	sameRun, otherRunOnDeployment := false, false
	var lastSameRun *memValkeySample
	for i := range rows {
		prev := &rows[i]
		if prev.SampledAt.Equal(sample.SampledAt) {
			return nil
		}
		if prev.RunID == sample.RunID {
			sameRun = true
			if prev.SampledAt.Before(sample.SampledAt) && (lastSameRun == nil || prev.SampledAt.After(lastSameRun.SampledAt)) {
				lastSameRun = prev
			}
		} else if sample.DeploymentID != "" && prev.DeploymentID == sample.DeploymentID {
			otherRunOnDeployment = true
		}
	}
	// The first sample of a run has no baseline and counts no evictions.
	if lastSameRun != nil {
		row.evictedDelta = max(sample.EvictedKeys-lastSameRun.EvictedKeys, 0)
	}
	row.reset = !sameRun && otherRunOnDeployment
	// Re-base the run's next later sample on this one (out-of-order writes).
	var next *memValkeySample
	for i := range rows {
		if rows[i].RunID == sample.RunID && rows[i].SampledAt.After(sample.SampledAt) &&
			(next == nil || rows[i].SampledAt.Before(next.SampledAt)) {
			next = &rows[i]
		}
	}
	if next != nil {
		next.evictedDelta = max(next.EvictedKeys-sample.EvictedKeys, 0)
	}
	rows = append(rows, row)
	sort.Slice(rows, func(i, j int) bool { return rows[i].SampledAt.Before(rows[j].SampledAt) })
	log.rows[sample.AppID] = rows
	return nil
}

// LatestManagedValkeyCacheSample implements ManagedValkeyStatsStore.
func (m *MemStore) LatestManagedValkeyCacheSample(_ context.Context, appID string) (ManagedValkeyCacheSample, error) {
	log := &m.managedValkeySamples
	log.mu.Lock()
	defer log.mu.Unlock()
	rows := log.rows[appID]
	if len(rows) == 0 {
		return ManagedValkeyCacheSample{}, ErrNotFound
	}
	return rows[len(rows)-1].ManagedValkeyCacheSample, nil
}

// ManagedValkeyCacheWindowStats implements ManagedValkeyStatsStore.
func (m *MemStore) ManagedValkeyCacheWindowStats(_ context.Context, appID string, since, until time.Time) (ManagedValkeyCacheWindowStats, error) {
	log := &m.managedValkeySamples
	log.mu.Lock()
	defer log.mu.Unlock()
	var out ManagedValkeyCacheWindowStats
	var window []memValkeySample
	for _, row := range log.rows[appID] {
		if row.SampledAt.Before(since) || row.SampledAt.After(until) {
			continue
		}
		window = append(window, row)
		out.Samples++
		out.EvictedKeys += row.evictedDelta
		if row.reset {
			out.Resets++
		}
	}
	// Memory counts only the newest deployment's samples (rows are sorted).
	if len(window) > 0 {
		newest := window[len(window)-1].DeploymentID
		for _, row := range window {
			if row.DeploymentID == newest && row.MaxmemoryBytes > 0 {
				out.MaxUsedPct = max(out.MaxUsedPct, float64(row.UsedMemoryBytes)*100/float64(row.MaxmemoryBytes))
			}
		}
	}
	return out, nil
}

// DeleteManagedValkeyCacheSamplesBefore implements ManagedValkeyStatsStore.
func (m *MemStore) DeleteManagedValkeyCacheSamplesBefore(_ context.Context, cutoff time.Time, maxRows int) (int64, error) {
	log := &m.managedValkeySamples
	log.mu.Lock()
	defer log.mu.Unlock()
	var n int64
	for appID, rows := range log.rows {
		kept := rows[:0]
		for _, row := range rows {
			if row.SampledAt.Before(cutoff) && n < int64(maxRows) {
				n++
				continue
			}
			kept = append(kept, row)
		}
		log.rows[appID] = kept
	}
	return n, nil
}
