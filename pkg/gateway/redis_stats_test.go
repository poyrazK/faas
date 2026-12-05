package gateway

import (
	"context"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

const testRedisRunID = "0123456789abcdef0123456789abcdef01234567"

// pruneStore counts deletes and reports full batches until it runs out.
type pruneStore struct {
	statsStore
	batches []int64
	calls   int
}

func (p *pruneStore) DeleteManagedValkeyCacheSamplesBefore(context.Context, time.Time, int) (int64, error) {
	p.calls++
	if len(p.batches) == 0 {
		return 0, nil
	}
	n := p.batches[0]
	p.batches = p.batches[1:]
	return n, nil
}

// Review finding: one 5000-row delete an hour fell behind past ~83 busy
// caches; pruning now repeats while batches come back full.
func TestRedisStatsPruneRepeatsFullBatches(t *testing.T) {
	store := &pruneStore{batches: []int64{redisStatsPruneBatch, redisStatsPruneBatch, 12}}
	NewRedisStatsRecorder(store, nil).prune(context.Background())
	if store.calls != 3 {
		t.Fatalf("prune ran %d batches, want 3 (two full, one short)", store.calls)
	}
	endless := &pruneStore{}
	for range redisStatsPruneMaxBatches + 10 {
		endless.batches = append(endless.batches, redisStatsPruneBatch)
	}
	NewRedisStatsRecorder(endless, nil).prune(context.Background())
	if endless.calls != redisStatsPruneMaxBatches {
		t.Fatalf("prune ran %d batches, want the cap %d", endless.calls, redisStatsPruneMaxBatches)
	}
}

var testRedisInfo = strings.Join([]string{
	"# Server",
	"run_id:" + testRedisRunID,
	"uptime_in_seconds:42",
	"# Clients",
	"connected_clients:3",
	"# Memory",
	"used_memory:1048576",
	"used_memory_rss:4194304",
	"maxmemory:2097152",
	"# Stats",
	"expired_keys:5",
	"evicted_keys:7",
	"keyspace_hits:90",
	"keyspace_misses:10",
	"# Keyspace",
	"db0:keys=12,expires=1,avg_ttl=0",
	"db3:keys=4,expires=0,avg_ttl=0",
	"",
}, "\r\n")

// statsStore is a ManagedValkeyStatsStore the recorder can be built on; the
// tests read samples from the recorder's queue instead.
type statsStore struct{}

func (statsStore) RecordManagedValkeyCacheSample(context.Context, state.ManagedValkeyCacheSample) error {
	return nil
}

func (statsStore) LatestManagedValkeyCacheSample(context.Context, string) (state.ManagedValkeyCacheSample, error) {
	return state.ManagedValkeyCacheSample{}, state.ErrNotFound
}

func (statsStore) ManagedValkeyCacheWindowStats(context.Context, string, time.Time, time.Time) (state.ManagedValkeyCacheWindowStats, error) {
	return state.ManagedValkeyCacheWindowStats{}, nil
}

func (statsStore) DeleteManagedValkeyCacheSamplesBefore(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}

func newTestStatsRecorder(t *testing.T) *RedisStatsRecorder {
	t.Helper()
	r := NewRedisStatsRecorder(statsStore{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if r == nil {
		t.Fatal("recorder is nil for a stats store")
	}
	return r
}

func TestParseRedisInfo(t *testing.T) {
	resp2 := "$" + strconv.Itoa(len(testRedisInfo)) + "\r\n" + testRedisInfo + "\r\n"
	resp3 := "=" + strconv.Itoa(len(testRedisInfo)+4) + "\r\ntxt:" + testRedisInfo + "\r\n"
	for _, tc := range []struct {
		name string
		raw  string
		ok   bool
	}{
		{"resp2 bulk", resp2, true},
		{"resp3 verbatim", resp3, true},
		{"error", "-ERR unknown\r\n", false},
		{"no run id", "$22\r\nused_memory:1048576\r\n\r\n", false},
		{"bad run id", "$40\r\nrun_id:xyz\r\nused_memory:1048576\r\n\r\n", false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseRedisInfo([]byte(tc.raw))
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if !ok {
				return
			}
			want := state.ManagedValkeyCacheSample{
				RunID: testRedisRunID, UptimeSeconds: 42, ConnectedClients: 3,
				UsedMemoryBytes: 1 << 20, RSSBytes: 4 << 20, MaxmemoryBytes: 2 << 20,
				ExpiredKeys: 5, EvictedKeys: 7, KeyspaceHits: 90, KeyspaceMisses: 10, Keys: 16,
			}
			if got != want {
				t.Fatalf("sample = %+v\nwant     %+v", got, want)
			}
		})
	}
}

func TestRedisStatsRecorderNilWithoutStore(t *testing.T) {
	if r := NewRedisStatsRecorder(struct{}{}, nil); r != nil {
		t.Fatal("recorder built on a store without samples")
	}
	var r *RedisStatsRecorder
	if r.claim("app") {
		t.Fatal("nil recorder claimed a sample")
	}
	r.record("app", ServiceEndpoint{}, nil)
	r.Run(context.Background())
}

func TestRedisStatsClaimOncePerInterval(t *testing.T) {
	r := newTestStatsRecorder(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	if !r.claim("a") {
		t.Fatal("first claim refused")
	}
	if r.claim("a") {
		t.Fatal("second claim within the interval allowed")
	}
	if !r.claim("b") {
		t.Fatal("another cache shares the limit")
	}
	if r.claim("") {
		t.Fatal("claimed a sample without an app")
	}
	now = now.Add(redisStatsInterval)
	if !r.claim("a") {
		t.Fatal("claim after the interval refused")
	}
}

func startSampledRedisSession(t *testing.T, f *fakeRedis) (*redisTestClient, *RedisStatsRecorder) {
	t.Helper()
	c, s, _ := startRedisSession(t, f, time.Hour)
	r := newTestStatsRecorder(t)
	s.stats, s.statsAppID = r, "cache-app"
	s.setEndpoint(ServiceEndpoint{DeploymentID: "dep-1", InstanceID: "inst-1"})
	return c, r
}

func TestRedisSessionSamplesOnAttachedLegWithoutForwarding(t *testing.T) {
	f := newFakeRedis()
	c, r := startSampledRedisSession(t, f)
	// The first command attaches the leg.
	if got := c.do("SET", "k", "v"); got != "+OK\r\n" {
		t.Fatalf("SET = %q", got)
	}
	// Later commands ride an attached leg; once nothing is outstanding INFO
	// goes first and its reply never reaches the client.
	var sample state.ManagedValkeyCacheSample
	for got := false; !got; {
		if reply := c.do("GET", "k"); reply != "$1\r\nv\r\n" {
			t.Fatalf("GET = %q", reply)
		}
		select {
		case sample = <-r.queue:
			got = true
		case <-time.After(20 * time.Millisecond):
			if legs, _ := f.snapshot(); len(legs[0]) > 20 {
				t.Fatalf("no sample recorded: %v", legs[0])
			}
		}
	}
	if sample.AppID != "cache-app" || sample.RunID != testRedisRunID || sample.Keys != 16 ||
		sample.DeploymentID != "dep-1" || sample.InstanceID != "inst-1" {
		t.Fatalf("sample = %+v", sample)
	}
	for range 3 {
		if reply := c.do("GET", "k"); reply != "$1\r\nv\r\n" {
			t.Fatalf("GET after sample = %q", reply)
		}
	}
	legs, _ := f.snapshot()
	infos := 0
	for _, cmd := range legs[0] {
		if strings.HasPrefix(cmd, "INFO") {
			infos++
		}
	}
	if infos != 1 {
		t.Fatalf("INFO sent %d times in one interval: %v", infos, legs[0])
	}
}

func TestRedisSessionDoesNotSampleInsideMulti(t *testing.T) {
	f := newFakeRedis()
	c, r := startSampledRedisSession(t, f)
	var clock atomic.Int64
	clock.Store(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC).UnixNano())
	r.now = func() time.Time { return time.Unix(0, clock.Load()) }
	// A command on a fresh leg may be sampled before it is forwarded.
	c.do("MULTI")
	// Due again, but inside the transaction: no INFO may join it.
	clock.Add(int64(2 * redisStatsInterval))
	c.do("SET", "k", "v")
	c.do("SET", "k2", "v")
	legs, _ := f.snapshot()
	inMulti := false
	for _, cmd := range legs[0] {
		switch {
		case cmd == "MULTI":
			inMulti = true
		case inMulti && strings.HasPrefix(cmd, "INFO"):
			t.Fatalf("INFO sent inside MULTI: %v", legs[0])
		}
	}
	if !inMulti {
		t.Fatalf("MULTI not forwarded: %v", legs[0])
	}
}

// Review finding: the pump used to pick a reply's destination while
// blocked, before maybeSample raised capture, so on an idle leg the INFO
// reply reached the client as the reply to its own command.
func TestRedisSessionSampleOnIdleLegKeepsClientReplies(t *testing.T) {
	f := newFakeRedis()
	c, r := startSampledRedisSession(t, f)
	var clock atomic.Int64
	clock.Store(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).UnixNano())
	r.now = func() time.Time { return time.Unix(0, clock.Load()) }
	if got := c.do("SET", "k", "v"); got != "+OK\r\n" {
		t.Fatalf("SET = %q", got)
	}
	for i := range 5 {
		// Let the pump block on the idle leg, then make a sample due.
		time.Sleep(20 * time.Millisecond)
		clock.Add(int64(2 * redisStatsInterval))
		if got := c.do("GET", "k"); got != "$1\r\nv\r\n" {
			t.Fatalf("GET %d after an idle leg = %q, want the value", i, got)
		}
		select {
		case sample := <-r.queue:
			if sample.RunID != testRedisRunID {
				t.Fatalf("sample %d = %+v", i, sample)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no sample %d recorded", i)
		}
	}
}
