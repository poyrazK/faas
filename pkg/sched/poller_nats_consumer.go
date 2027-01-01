// poller_nats_consumer.go — the durable consumer behind a NATS trigger: how it
// is opened, and where it goes on after it was deleted (ADR-20261231200000).

package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// natsPosition is where a consumer goes on when it has to be created again:
// next is the first stream sequence not settled, at when that was known.
type natsPosition struct {
	next uint64
	at   time.Time
}

func natsPositionKey(stream, durable string) string { return stream + "/" + durable }

func (b *natsBroker) position(stream, durable string) (natsPosition, bool) {
	b.positionsMu.Lock()
	defer b.positionsMu.Unlock()
	p, ok := b.positions[natsPositionKey(stream, durable)]
	return p, ok
}

func (b *natsBroker) setPosition(stream, durable string, p natsPosition) {
	b.positionsMu.Lock()
	defer b.positionsMu.Unlock()
	if b.positions == nil {
		b.positions = map[string]natsPosition{}
	}
	b.positions[natsPositionKey(stream, durable)] = p
}

// openNATSConsumer opens the trigger's durable consumer, or creates it.
//
// One that exists keeps its settings except those the trigger depends on. It
// used to be updated with the trigger's own start, which the server refuses
// for a consumer its owner had created to start elsewhere.
func openNATSConsumer(ctx context.Context, broker *natsBroker, cfg natsConfig) (jetstream.Consumer, error) {
	lookup, cancel := context.WithTimeout(ctx, natsLookupTimeout)
	existing, err := broker.js.Consumer(lookup, cfg.Stream, cfg.Durable)
	cancel()
	switch {
	case err == nil:
		return adoptNATSConsumer(ctx, broker, cfg, existing.CachedInfo())
	case errors.Is(err, jetstream.ErrConsumerNotFound):
		return createNATSConsumer(ctx, broker, cfg)
	case natsAPIDenied(broker.conn, "$JS.API.CONSUMER.INFO."+cfg.Stream+"."+cfg.Durable, err):
		return upsertNATSConsumer(ctx, broker, cfg)
	}
	return nil, fmt.Errorf("nats_poller: open consumer %s/%s: %w", cfg.Stream, cfg.Durable, err)
}

// adoptNATSConsumer takes over the consumer info describes.
func adoptNATSConsumer(ctx context.Context, broker *natsBroker, cfg natsConfig, info *jetstream.ConsumerInfo) (jetstream.Consumer, error) {
	// With "all", settling one message settles those before it that are not
	// stored yet; with "none", the server forgets a message as it sends it.
	if info.Config.AckPolicy != jetstream.AckExplicitPolicy {
		return nil, fmt.Errorf("nats_poller: consumer %s/%s has ack policy %q; a trigger needs \"explicit\", or it could lose messages",
			cfg.Stream, cfg.Durable, info.Config.AckPolicy)
	}
	if info.Config.Durable == "" {
		// Releases before ADR-20261101093512 created an ephemeral one, which
		// the server still removes when idle after it is made durable.
		broker.setPosition(cfg.Stream, cfg.Durable, natsPosition{next: info.AckFloor.Stream + 1, at: time.Now()})
		if err := broker.js.DeleteConsumer(ctx, cfg.Stream, cfg.Durable); err != nil && !errors.Is(err, jetstream.ErrConsumerNotFound) {
			return nil, fmt.Errorf("nats_poller: replace consumer %s/%s: %w", cfg.Stream, cfg.Durable, err)
		}
		return createNATSConsumer(ctx, broker, cfg)
	}
	want, have := natsConsumerConfig(cfg), info.Config
	have.FilterSubject, have.FilterSubjects = want.FilterSubject, nil
	have.AckWait, have.MaxDeliver, have.BackOff = want.AckWait, want.MaxDeliver, nil
	have.InactiveThreshold = 0
	consumer, err := broker.js.UpdateConsumer(ctx, cfg.Stream, have)
	return checkNATSConsumer(consumer, err, cfg)
}

// createNATSConsumer creates the consumer where a deleted one left off, or at
// the start of the stream.
func createNATSConsumer(ctx context.Context, broker *natsBroker, cfg natsConfig) (jetstream.Consumer, error) {
	want := natsConsumerConfig(cfg)
	start, err := natsResumeSequence(ctx, broker, cfg)
	if err != nil {
		return nil, err
	}
	if start > 0 {
		want.DeliverPolicy, want.OptStartSeq = jetstream.DeliverByStartSequencePolicy, start
	}
	consumer, err := broker.js.CreateConsumer(ctx, cfg.Stream, want)
	return checkNATSConsumer(consumer, err, cfg)
}

// upsertNATSConsumer opens the consumer for a NATS user that may not look it
// up. The server refuses one whose start or ack policy is not the trigger's.
func upsertNATSConsumer(ctx context.Context, broker *natsBroker, cfg natsConfig) (jetstream.Consumer, error) {
	want := natsConsumerConfig(cfg)
	consumer, err := broker.js.CreateOrUpdateConsumer(ctx, cfg.Stream, want)
	if err == nil && consumer.CachedInfo().Config.InactiveThreshold > 0 {
		// An ephemeral consumer made durable keeps its inactivity limit until
		// it is updated again.
		consumer, err = broker.js.UpdateConsumer(ctx, cfg.Stream, want)
	}
	return checkNATSConsumer(consumer, err, cfg)
}

func checkNATSConsumer(consumer jetstream.Consumer, err error, cfg natsConfig) (jetstream.Consumer, error) {
	if err != nil {
		return nil, fmt.Errorf("nats_poller: create consumer %s/%s: %w", cfg.Stream, cfg.Durable, err)
	}
	if consumer.CachedInfo().Config.InactiveThreshold > 0 {
		return nil, fmt.Errorf("nats_poller: stream %s consumer inactivity limit must be disabled for durable triggers", cfg.Stream)
	}
	return consumer, nil
}

// natsResumeSequence is where a consumer deleted while its trigger was
// running goes on, so nothing already handled runs again. It is 0, the whole
// stream, when that is not known or the stream itself was created again. A
// lookup that fails is an error, for the next tick to try again.
func natsResumeSequence(ctx context.Context, broker *natsBroker, cfg natsConfig) (uint64, error) {
	position, ok := broker.position(cfg.Stream, cfg.Durable)
	if !ok {
		return 0, nil
	}
	lookup, cancel := context.WithTimeout(ctx, natsLookupTimeout)
	defer cancel()
	stream, err := broker.js.Stream(lookup, cfg.Stream)
	if natsAPIDenied(broker.conn, "$JS.API.STREAM.INFO."+cfg.Stream, err) {
		// Whether the stream is still the same one cannot be told.
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("nats_poller: look up stream %s: %w", cfg.Stream, err)
	}
	info := stream.CachedInfo()
	if info.Created.After(position.at) || info.State.LastSeq+1 < position.next {
		return 0, nil
	}
	return position.next, nil
}

// natsLookupTimeout bounds one lookup. The server does not answer one the
// NATS user may not make.
const natsLookupTimeout = 5 * time.Second

// natsAPIDenied reports that a request to subject got no answer, err, because
// the NATS user may not publish there. The server says so on the connection.
func natsAPIDenied(conn *nats.Conn, subject string, err error) bool {
	if conn == nil || !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, nats.ErrTimeout) {
		return false
	}
	last := conn.LastError()
	return errors.Is(last, nats.ErrPermissionViolation) && strings.Contains(last.Error(), `"`+subject+`"`)
}

// startAtLocked takes over the consumer as info describes it. Messages it
// handed out before and that are not settled are unknown to this poller, so
// its position stays at the server's until they are.
func (n *natsPoller) startAtLocked(info *jetstream.ConsumerInfo) {
	n.floor, n.last = info.AckFloor.Stream, info.AckFloor.Stream
	if info.NumAckPending > 0 {
		n.handedOut = info.Delivered.Stream
	}
	n.broker.setPosition(n.stream, n.durable, natsPosition{next: n.floor + 1, at: time.Now()})
}

// settledToLocked notes that the server has every message up to floor
// settled. That includes those the stream dropped, which are never read
// again. Caller holds n.mu.
func (n *natsPoller) settledToLocked(floor uint64) {
	if floor <= n.floor {
		return
	}
	n.floor, n.last = floor, max(n.last, floor)
	for id, seq := range n.open {
		if seq <= floor {
			delete(n.open, id)
		}
	}
	n.rememberPositionLocked()
}

// readLocked notes a message read from the stream. Caller holds n.mu.
func (n *natsPoller) readLocked(id, stableID string, meta map[string]any) {
	seq, _ := meta["sequence"].(uint64)
	if stableID == "" || seq == 0 {
		return
	}
	if n.open == nil {
		n.open = map[string]uint64{}
	}
	n.open[id] = seq
	n.last = max(n.last, seq)
}

// rememberPositionLocked keeps the first sequence not settled on the broker
// connection, which outlives this poller. Caller holds n.mu.
func (n *natsPoller) rememberPositionLocked() {
	if n.broker == nil || n.last == 0 {
		return
	}
	next := n.last + 1
	for _, seq := range n.open {
		next = min(next, seq)
	}
	if n.floor < n.handedOut {
		next = min(next, n.floor+1)
	}
	n.broker.setPosition(n.stream, n.durable, natsPosition{next: next, at: time.Now()})
}

// natsConsumerGone reports that the consumer or its stream does not exist.
func natsConsumerGone(err error) bool {
	return errors.Is(err, jetstream.ErrConsumerNotFound) || errors.Is(err, jetstream.ErrStreamNotFound)
}

// natsConnError is why conn is not connected.
func natsConnError(conn *nats.Conn) error {
	if err := conn.LastError(); err != nil {
		return err
	}
	return nats.ErrDisconnected
}
