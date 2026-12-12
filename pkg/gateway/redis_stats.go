package gateway

import (
	"bytes"
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// Usage samples of managed Redis caches (ADR-20261116192126 amendment 2).
// A redisSession that is already attached and has nothing outstanding sends
// the cache one INFO, at most once per redisStatsInterval per cache on this
// node, and reads the reply itself. Sampling rides on a client's own leg, so
// it never wakes a parked cache, never opens a connection and never counts as
// activity: a cache nobody uses is not sampled, and its memory cannot grow.

// redisStatsInterval is the shortest gap between two samples of one cache.
const redisStatsInterval = time.Minute

// redisStatsCommand asks for the sections a sample reads.
var redisStatsCommand = respCommandBytes("INFO", "server", "memory", "stats", "clients", "keyspace")

// redisStatsMaxReply bounds a captured INFO reply; the sections asked for
// are a few kilobytes.
const redisStatsMaxReply = 64 << 10

// redisStatsPruneEvery is how often the recorder deletes old samples.
const redisStatsPruneEvery = time.Hour

func respCommandBytes(args ...string) []byte {
	var b bytes.Buffer
	b.WriteString("*" + strconv.Itoa(len(args)) + "\r\n")
	for _, a := range args {
		b.WriteString("$" + strconv.Itoa(len(a)) + "\r\n" + a + "\r\n")
	}
	return b.Bytes()
}

// RedisStatsRecorder rate-limits cache samples and writes them to the
// store off the session path. A nil recorder samples nothing.
type RedisStatsRecorder struct {
	store state.ManagedValkeyStatsStore
	log   *slog.Logger
	now   func() time.Time

	mu   sync.Mutex
	last map[string]time.Time // cache app id -> last sample sent

	queue chan state.ManagedValkeyCacheSample
}

// NewRedisStatsRecorder returns a recorder writing to store; nil when the
// store cannot hold samples.
func NewRedisStatsRecorder(store any, log *slog.Logger) *RedisStatsRecorder {
	stats, ok := store.(state.ManagedValkeyStatsStore)
	if !ok {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	return &RedisStatsRecorder{
		store: stats, log: log, now: time.Now,
		last:  map[string]time.Time{},
		queue: make(chan state.ManagedValkeyCacheSample, 256),
	}
}

// Run writes queued samples and prunes old ones until ctx ends.
func (r *RedisStatsRecorder) Run(ctx context.Context) {
	if r == nil {
		return
	}
	prune := time.NewTicker(redisStatsPruneEvery)
	defer prune.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case sample := <-r.queue:
			wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if err := r.store.RecordManagedValkeyCacheSample(wctx, sample); err != nil {
				r.log.Warn("gateway: record redis cache sample", "app_id", sample.AppID, "err", err)
			}
			cancel()
		case <-prune.C:
			r.prune(ctx)
		}
	}
}

// Pruning deletes in batches until a batch comes back short, so it keeps
// up however many caches are sampled (one node writes up to 60 rows an hour
// per cache), with a per-tick cap so one tick cannot run unbounded.
const (
	redisStatsPruneBatch      = 5000
	redisStatsPruneMaxBatches = 100
)

// prune deletes samples older than the retention.
func (r *RedisStatsRecorder) prune(ctx context.Context) {
	cutoff := r.now().Add(-state.ManagedValkeyCacheSampleRetention)
	for range redisStatsPruneMaxBatches {
		wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		n, err := r.store.DeleteManagedValkeyCacheSamplesBefore(wctx, cutoff, redisStatsPruneBatch)
		cancel()
		if err != nil {
			r.log.Warn("gateway: prune redis cache samples", "err", err)
			return
		}
		if n < redisStatsPruneBatch {
			return
		}
	}
}

// claim reports whether appID is due a sample and, if so, marks it taken so
// other sessions on this node wait for the next interval.
func (r *RedisStatsRecorder) claim(appID string) bool {
	if r == nil || appID == "" {
		return false
	}
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if last, ok := r.last[appID]; ok && now.Sub(last) < redisStatsInterval {
		return false
	}
	r.last[appID] = now
	if len(r.last) > 4096 {
		for id, at := range r.last {
			if now.Sub(at) > 10*redisStatsInterval {
				delete(r.last, id)
			}
		}
	}
	return true
}

// record parses an INFO reply and queues the sample; a full queue drops it.
func (r *RedisStatsRecorder) record(appID string, endpoint ServiceEndpoint, reply []byte) {
	if r == nil {
		return
	}
	sample, ok := parseRedisInfo(reply)
	if !ok {
		return
	}
	sample.AppID, sample.SampledAt = appID, r.now().UTC().Truncate(time.Millisecond)
	sample.DeploymentID, sample.InstanceID = endpoint.DeploymentID, endpoint.InstanceID
	select {
	case r.queue <- sample:
	default:
	}
}

// parseRedisInfo reads a sample from a raw INFO reply: a RESP2 bulk string
// or a RESP3 verbatim string. It needs at least run_id and used_memory.
func parseRedisInfo(raw []byte) (state.ManagedValkeyCacheSample, bool) {
	var out state.ManagedValkeyCacheSample
	if len(raw) == 0 || (raw[0] != '$' && raw[0] != '=') {
		return out, false
	}
	verbatim := raw[0] == '='
	nl := bytes.Index(raw, []byte("\r\n"))
	if nl < 0 {
		return out, false
	}
	body := string(raw[nl+2:])
	if verbatim {
		body = strings.TrimPrefix(body, "txt:")
	}
	var runID, usedMemory bool
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		key, value, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		n, _ := strconv.ParseInt(value, 10, 64)
		n = max(n, 0)
		switch {
		case key == "run_id":
			if len(value) == 40 && strings.Trim(value, "0123456789abcdef") == "" {
				out.RunID, runID = value, true
			}
		case key == "uptime_in_seconds":
			out.UptimeSeconds = n
		case key == "used_memory":
			out.UsedMemoryBytes, usedMemory = n, true
		case key == "used_memory_rss":
			out.RSSBytes = n
		case key == "maxmemory":
			out.MaxmemoryBytes = n
		case key == "evicted_keys":
			out.EvictedKeys = n
		case key == "expired_keys":
			out.ExpiredKeys = n
		case key == "keyspace_hits":
			out.KeyspaceHits = n
		case key == "keyspace_misses":
			out.KeyspaceMisses = n
		case key == "connected_clients":
			out.ConnectedClients = int(min(n, 1<<31-1))
		case strings.HasPrefix(key, "db"):
			// db0:keys=12,expires=0,avg_ttl=0
			for _, field := range strings.Split(value, ",") {
				if k, v, ok := strings.Cut(field, "="); ok && k == "keys" {
					keys, _ := strconv.ParseInt(v, 10, 64)
					out.Keys += max(keys, 0)
				}
			}
		}
	}
	return out, runID && usedMemory
}

// boundedBuffer keeps the first limit bytes written to it.
type boundedBuffer struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.Len(); room < len(p) {
		b.overflow = true
		if room > 0 {
			b.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return b.Buffer.Write(p)
}
