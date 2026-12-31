// poller_redis_pending.go — the entries a Redis Streams trigger has read and
// not settled, the group's position and its lag (ADR-20261231180000).

package sched

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const (
	// redisPendingPage is how many pending IDs one XPENDING returns.
	redisPendingPage = 500
	// redisPendingMax stops reading new entries while this many wait for a
	// retry. They hold no memory here beyond their IDs.
	redisPendingMax = 10_000
	// redisLagCountMax bounds how many entries the lag of a group is counted
	// over when Redis does not know it.
	redisLagCountMax = 1000
)

// duePending returns up to limit entries of this consumer's pending list that
// are not waiting for a retry, oldest first, and how many it looked at.
func (r *redisPoller) duePending(ctx context.Context, limit int64) ([]string, int, error) {
	var due []string
	start, seen, now := "-", 0, time.Now()
	listed, complete := map[string]bool{}, false
	for seen < redisPendingMax {
		page, err := r.client.XPendingExt(ctx, &redis.XPendingExtArgs{
			Stream: r.stream, Group: r.group, Start: start, End: "+", Count: redisPendingPage, Consumer: r.consumer,
		}).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return nil, seen, fmt.Errorf("redis_poller: read pending entries: %w", err)
		}
		r.mu.Lock()
		for _, entry := range page {
			// A page starts at the last one's end: Redis 5 has no exclusive
			// range.
			if entry.ID == start {
				continue
			}
			seen++
			listed[entry.ID] = true
			if !now.Before(r.held[entry.ID]) && int64(len(due)) < limit {
				due = append(due, entry.ID)
			}
		}
		r.mu.Unlock()
		if len(page) < redisPendingPage {
			complete = true
			break
		}
		if int64(len(due)) >= limit {
			break
		}
		start = page[len(page)-1].ID
	}
	if complete {
		due = r.appendDroppedHeld(due, listed, now, limit)
	}
	return due, seen, nil
}

// appendDroppedHeld adds the entries whose retry is due but which are no
// longer in the pending list: Redis 7 drops a trimmed entry from it on any
// claim, such as the one that renews a delivery's lease.
func (r *redisPoller) appendDroppedHeld(due []string, listed map[string]bool, now time.Time, limit int64) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, until := range r.held {
		if int64(len(due)) >= limit {
			break
		}
		if !listed[id] && !now.Before(until) {
			due = append(due, id)
		}
	}
	return due
}

// readPending appends the entries ids name to out. One the stream no longer
// has (it was trimmed or deleted) comes back as a missing record: Redis
// returns such an entry without fields, which used to reach the app as null.
func (r *redisPoller) readPending(ctx context.Context, out []SourceRecord, ids []string) ([]SourceRecord, error) {
	if len(ids) == 0 {
		return out, nil
	}
	reads := make([]*redis.XMessageSliceCmd, len(ids))
	if _, err := r.client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for i, id := range ids {
			reads[i] = pipe.XRange(ctx, r.stream, id, id)
		}
		return nil
	}); err != nil && !errors.Is(err, redis.Nil) {
		return nil, fmt.Errorf("redis_poller: read pending entries: %w", err)
	}
	for i, id := range ids {
		if msgs := reads[i].Val(); len(msgs) > 0 {
			out = append(out, r.record(msgs[0]))
			continue
		}
		out = append(out, r.missing(id))
	}
	return out, nil
}

func (r *redisPoller) missing(id string) SourceRecord {
	return SourceRecord{ItemIdentifier: id, StableIdentifier: id, Missing: true, ReceivedAt: time.Now(),
		Metadata: map[string]any{"stream": r.stream, "group": r.group}}
}

// redisNoGroup reports the error of a stream or group that no longer exists.
func redisNoGroup(err error) bool {
	return err != nil && strings.Contains(err.Error(), "NOGROUP")
}

// restoreGroup creates the consumer group again where it had read to, after
// the stream or the group was deleted. The group's pending list went with it,
// so the entries waiting for a retry are returned as missing: their records
// go on from storage.
func (r *redisPoller) restoreGroup(ctx context.Context) ([]SourceRecord, error) {
	r.mu.Lock()
	position := r.position
	r.mu.Unlock()
	if position == "" {
		position = "0-0"
	}
	// A new stream may number its entries below the old one's.
	if info, err := r.client.XInfoStream(ctx, r.stream).Result(); err == nil && redisIDLess(info.LastGeneratedID, position) {
		position = "0-0"
	}
	if err := r.client.XGroupCreateMkStream(ctx, r.stream, r.group, position).Err(); err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return nil, fmt.Errorf("redis_poller: create group %s/%s again: %w", r.stream, r.group, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.position, r.reclaimCursor = position, ""
	lost := make([]SourceRecord, 0, len(r.held))
	for id := range r.held {
		lost = append(lost, r.missing(id))
	}
	clear(r.held)
	return lost, nil
}

// redisGroupPosition is the newest entry the group has read.
func redisGroupPosition(ctx context.Context, client *redis.Client, stream, group string) (string, error) {
	groups, err := client.XInfoGroups(ctx, stream).Result()
	if err != nil {
		return "", fmt.Errorf("redis_poller: read group %s/%s: %w", stream, group, err)
	}
	for _, g := range groups {
		if g.Name == group {
			return g.LastDeliveredID, nil
		}
	}
	return "", nil
}

// redisIDLess orders two stream entry IDs (<ms>-<sequence>).
func redisIDLess(a, b string) bool {
	aMs, aSeq := redisIDParts(a)
	bMs, bSeq := redisIDParts(b)
	return aMs < bMs || (aMs == bMs && aSeq < bSeq)
}

func redisIDParts(id string) (ms, seq uint64) {
	first, second, _ := strings.Cut(id, "-")
	ms, _ = strconv.ParseUint(first, 10, 64)
	seq, _ = strconv.ParseUint(second, 10, 64)
	return ms, seq
}

// BrokerStats reports the group's lag: the entries it has not read yet.
func (r *redisPoller) BrokerStats(ctx context.Context, _ sqlc.Trigger) BrokerStats {
	if r == nil || r.client == nil {
		return BrokerStats{Available: false}
	}
	groups, err := r.client.XInfoGroups(ctx, r.stream).Result()
	if err != nil {
		return BrokerStats{Available: false}
	}
	for _, g := range groups {
		if g.Name != r.group {
			continue
		}
		lag := g.Lag
		if lag <= 0 {
			if lag, err = r.countUnread(ctx, g.LastDeliveredID); err != nil {
				return BrokerStats{Available: false}
			}
		}
		return BrokerStats{Lag: lag, Depth: lag + g.Pending, Available: true}
	}
	return BrokerStats{Available: false}
}

// redisCountUnread counts on the server, so no entry crosses the network.
var redisCountUnread = redis.NewScript(`
local entries = redis.call('XRANGE', KEYS[1], ARGV[1], '+', 'COUNT', ARGV[2])
local n = #entries
if n > 0 and entries[1][1] == ARGV[1] then n = n - 1 end
return n`)

// countUnread counts the entries after position, up to redisLagCountMax.
// Redis reports no lag before version 7, which go-redis reads as 0, nor after
// an unread entry was deleted, which it reads as -1.
func (r *redisPoller) countUnread(ctx context.Context, position string) (int64, error) {
	info, err := r.client.XInfoStream(ctx, r.stream).Result()
	if err != nil {
		return 0, fmt.Errorf("redis_poller: read stream %s: %w", r.stream, err)
	}
	if !redisIDLess(position, info.LastGeneratedID) {
		return 0, nil
	}
	n, err := redisCountUnread.Run(ctx, r.client, []string{r.stream}, position, redisLagCountMax+1).Int64()
	if err != nil {
		return 0, fmt.Errorf("redis_poller: count unread entries: %w", err)
	}
	return min(n, redisLagCountMax), nil
}
