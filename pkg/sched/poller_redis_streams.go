// poller_redis_streams.go — Redis Streams consumer-group poller
// (issue #757 / ADR-0NN, commit #11 of feat-triggers-mega).
//
// One redis/go-redis/v9 client per kind=redis_streams trigger
// (Redis has no connection multiplexing across consumers; one
// trigger = one XReadGroup consumer = one client). Pulls entries
// via XReadGroup, hands them to the dispatch tick as
// SourceRecord slices.
//
// Ack: XAck(stream, group, ids...) — moves the entries from the
// consumer's pending-entries-list (PEL) to the "Acked" side of
// the stream so they won't be redelivered.
//
// Nack: XClaim after the visibility-timeout — the broker's PEL
// re-entry primitive. We don't try to mutate the message; we
// tell Redis to re-deliver it to the same consumer (or anyone in
// the group) after the idle window expires.
//
// poison_record becomes a no-op Ack (the dispatcher has already
// recorded the dead-letter row — redelivery would just create
// duplicates).

package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// redisPoller wraps a redis.Client + the per-trigger consumer
// name. The trigger's config gives us stream+group; the consumer
// name is a stable identifier per trigger so multiple schedd
// instances can share the group.
type redisPoller struct {
	client     *redis.Client
	stream     string
	group      string
	consumer   string
	addr       string
	batchMax   int
	visibility time.Duration

	mu            sync.Mutex
	inFlight      map[string]string // id → original stream value (for header passthrough)
	reclaimCursor string
	// held keeps a retried entry back until it is due (NackUntil).
	held map[string]time.Time
	// position is the newest entry the group has read: where it is put
	// again if the stream or the group is deleted.
	position string

	// closeOnce serializes Close calls. redismock's ExpectClose
	// allows at most one matched Close per expected client;
	// wrapping in sync.Once avoids surfacing that error twice
	// for callers (leakcheck's TestTriggerPollers_*) which
	// expect Close#2 == nil.
	closeOnce sync.Once
	closeErr  error
}

// redisConfig is the per-kind config blob.
//
// Schema (validated in pkg/gregalemanifest.validateKindConfig):
//
//	{
//	  "addr":     "redis:6379",
//	  "stream":   "cacheinvalids",
//	  "group":    "faas-cache",
//	  "username": "default",
//	  "password": "secret",
//	  "tls":      true
//	}
type redisConfig struct {
	Addr     string `json:"addr"`
	Stream   string `json:"stream"`
	Group    string `json:"group"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	TLS      bool   `json:"tls,omitempty"`
}

func decodeRedisConfig(t sqlc.Trigger) (redisConfig, error) {
	var cfg redisConfig
	if len(t.Config) == 0 {
		return cfg, fmt.Errorf("redis_poller: trigger missing config")
	}
	if err := json.Unmarshal(t.Config, &cfg); err != nil {
		return cfg, fmt.Errorf("redis_poller: decode config: %w", err)
	}
	if cfg.Addr == "" {
		return cfg, fmt.Errorf("redis_poller: trigger missing addr")
	}
	if cfg.Stream == "" {
		return cfg, fmt.Errorf("redis_poller: trigger missing stream")
	}
	if cfg.Group == "" {
		return cfg, fmt.Errorf("redis_poller: trigger missing group")
	}
	return cfg, nil
}

// newRedisPoller constructs the poller and ensures the consumer
// group exists (creates it with MKSTREAM if missing).
//
// Consumer name: "faas-<trigger-id>". Unique per trigger so
// multiple schedd replicas load-balance across the group.
//
// Visibility / claim idle: 30s. An entry of another consumer that has been
// idle for 30s is taken over (reclaimIdle).
func newRedisPoller(t sqlc.Trigger) (triggerSource, error) {
	cfg, err := decodeRedisConfig(t)
	if err != nil {
		return nil, err
	}
	return newRedisPollerWithClient(redis.NewClient(redisTriggerOptions(cfg)), t, cfg)
}

// newRedisPollerWithClient checks client's connection, creates the consumer
// group when it is missing, and takes ownership of client.
func newRedisPollerWithClient(client *redis.Client, t sqlc.Trigger, cfg redisConfig) (triggerSource, error) {
	// Verify the connection up-front — a misconfigured addr is a
	// startup failure, not a per-tick surprise.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis_poller: ping %s: %w", cfg.Addr, err)
	}
	consumer := "faas-" + strings.ReplaceAll(t.ID.String(), "-", "")
	// Create the group if missing. BUSYGROUP error means the
	// group already exists — that's fine.
	if err := client.XGroupCreateMkStream(ctx, cfg.Stream, cfg.Group, "$").Err(); err != nil &&
		!strings.Contains(err.Error(), "BUSYGROUP") {
		_ = client.Close()
		return nil, fmt.Errorf("redis_poller: create group %s/%s: %w", cfg.Stream, cfg.Group, err)
	}
	position, err := redisGroupPosition(ctx, client, cfg.Stream, cfg.Group)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	return &redisPoller{
		client:     client,
		stream:     cfg.Stream,
		group:      cfg.Group,
		consumer:   consumer,
		addr:       cfg.Addr,
		batchMax:   100,
		visibility: 30 * time.Second,
		inFlight:   map[string]string{},
		position:   position,
	}, nil
}

// Kind returns the trigger kind this poller handles.
func (r *redisPoller) Kind() string { return "redis_streams" }

// Poll reads up to batchMax entries: first those the consumer still has
// pending (read earlier, not acknowledged) that are due, then ones an
// abandoned consumer left, then new ones. An entry whose retry is cooling is
// passed over, so a batch's worth of failing entries does not keep newer ones
// waiting (ADR-20261231180000).
func (r *redisPoller) Poll(ctx context.Context, t sqlc.Trigger) PollResult {
	limit := int64(r.batchMax)
	if t.BatchSizeMax > 0 && int32(limit) > t.BatchSizeMax {
		limit = int64(t.BatchSizeMax)
	}
	out, err := r.poll(ctx, limit)
	if !redisNoGroup(err) {
		return PollResult{Records: out, Error: err}
	}
	lost, err := r.restoreGroup(ctx)
	if err != nil {
		return PollResult{Error: err}
	}
	if len(lost) > 0 {
		return PollResult{Records: lost}
	}
	out, err = r.poll(ctx, limit)
	return PollResult{Records: out, Error: err}
}

func (r *redisPoller) poll(ctx context.Context, limit int64) ([]SourceRecord, error) {
	out := make([]SourceRecord, 0, limit)
	ids, pending, err := r.duePending(ctx, limit)
	if err != nil {
		return nil, err
	}
	if out, err = r.readPending(ctx, out, ids); err != nil {
		return nil, err
	}
	if int64(len(out)) < limit {
		reclaimed, err := r.reclaimIdle(ctx, limit-int64(len(out)))
		if err != nil {
			return nil, err
		}
		if out, err = r.readPending(ctx, out, reclaimed); err != nil {
			return nil, err
		}
	}
	// Count must stay positive: go-redis drops a COUNT of 0 and reads the
	// whole backlog into memory (ADR-20261101093512).
	if int64(len(out)) >= limit || pending >= redisPendingMax {
		return out, nil
	}
	res, err := r.client.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group:    r.group,
		Consumer: r.consumer,
		Streams:  []string{r.stream, ">"},
		Count:    limit - int64(len(out)),
		Block:    250 * time.Millisecond,
	}).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		if len(out) > 0 {
			// The entries read above still go out; the next poll reports it.
			return out, nil
		}
		return nil, fmt.Errorf("redis_poller: xreadgroup: %w", err)
	}
	for _, stream := range res {
		for _, msg := range stream.Messages {
			out = append(out, r.record(msg))
			r.mu.Lock()
			r.position = msg.ID
			r.mu.Unlock()
		}
	}
	return out, nil
}

// record turns an entry into a SourceRecord and notes it as in flight.
// Convention: a field named "payload" is the body and every other field is a
// header; without it the whole entry is the body, as JSON.
func (r *redisPoller) record(msg redis.XMessage) SourceRecord {
	hdrs := map[string]string{}
	payload, hasPayload := msg.Values["payload"]
	for k, v := range msg.Values {
		if k == "payload" {
			continue
		}
		hdrs[k] = fmt.Sprint(v)
	}
	body := []byte(fmt.Sprint(payload))
	if !hasPayload {
		// Marshal the whole map as the payload — better
		// than dropping data.
		if b, err := json.Marshal(msg.Values); err == nil {
			body = b
		}
	}
	r.mu.Lock()
	r.inFlight[msg.ID] = msg.ID
	r.mu.Unlock()
	return SourceRecord{
		ItemIdentifier:   msg.ID,
		StableIdentifier: msg.ID,
		Payload:          body,
		Headers:          hdrs,
		Metadata: map[string]any{
			"stream":         r.stream,
			"group":          r.group,
			"delivery_count": msg.DeliveredCount,
			"idle_ms":        msg.MillisElapsedFromDelivery,
		},
		ReceivedAt: time.Now(),
	}
}

// Ack removes the entries from the consumer's PEL via XAck.
func (r *redisPoller) Ack(ctx context.Context, _ sqlc.Trigger, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := r.client.XAck(ctx, r.stream, r.group, ids...).Err(); err != nil {
		return fmt.Errorf("redis_poller: xack: %w", err)
	}
	r.forget(ids)
	return nil
}

func (r *redisPoller) forget(ids []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		delete(r.inFlight, id)
		delete(r.held, id)
	}
}

// Nack settles or keeps each entry by reason.
//
// A terminal reason (poison_record, max_attempts) acknowledges it: the
// dispatch tick has already recorded the dead-letter row. Any other leaves it
// in the consumer's pending list, where the next Poll finds it. It used to
// XCLAIM the entry, which changed nothing for one this consumer had just
// read, except that Redis 7 drops a trimmed entry from the pending list on a
// claim: a record waiting for its retry was then never seen again.
func (r *redisPoller) Nack(ctx context.Context, _ sqlc.Trigger, ids []string, reason string) error {
	if len(ids) == 0 {
		return nil
	}
	if reason == triggerReasonPoisonRecord || reason == triggerReasonMaxAttempts {
		if err := r.client.XAck(ctx, r.stream, r.group, ids...).Err(); err != nil {
			return fmt.Errorf("redis_poller: xack (poison): %w", err)
		}
	}
	r.forget(ids)
	return nil
}

// NackUntil leaves retried entries pending and passes over them until their
// retry is due (until[i] for ids[i]).
func (r *redisPoller) NackUntil(_ context.Context, _ sqlc.Trigger, ids []string, until []time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.held == nil {
		r.held = map[string]time.Time{}
	}
	for i, id := range ids {
		delete(r.inFlight, id)
		r.held[id] = until[i]
	}
	return nil
}

// Close closes the redis client.
//
// Idempotent (review finding #7): the underlying redis.Client
// uses atomic.CompareAndSwapUint32 on its Close path and
// returns redis.ErrClosed on the second call. schedd can
// hit Close twice on the same instance (trigger delete +
// schedd shutdown unwind race), so we guard behind a
// sync.Once inside the per-instance mutex. The mutex
// ordering is mu, then Once — Close always holds mu until
// the underlying Close() has returned, so concurrent
// first-call Close + parallel cleanup observers can't
// race on the in-flight map.
func (r *redisPoller) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.inFlight {
		delete(r.inFlight, k)
	}
	r.closeOnce.Do(func() {
		r.closeErr = r.client.Close()
	})
	return r.closeErr
}

func init() {
	registerPoller("redis_streams", func(t sqlc.Trigger) (triggerSource, error) {
		return newRedisPoller(t)
	})
}
