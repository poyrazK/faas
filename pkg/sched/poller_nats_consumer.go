// poller_nats_consumer.go — the durable consumer behind a NATS trigger: how it
// is opened, and where it goes on after it was deleted (ADR-20261231200000).

package sched

import (
	"context"
	"errors"
	"fmt"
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
	want := natsConsumerConfig(cfg)
	existing, err := broker.js.Consumer(ctx, cfg.Stream, cfg.Durable)
	if err != nil && !errors.Is(err, jetstream.ErrConsumerNotFound) {
		return nil, fmt.Errorf("nats_poller: open consumer %s/%s: %w", cfg.Stream, cfg.Durable, err)
	}
	if err == nil {
		info := existing.CachedInfo()
		if info.Config.Durable != "" {
			have := info.Config
			have.FilterSubject, have.FilterSubjects = want.FilterSubject, nil
			have.AckWait, have.MaxDeliver, have.BackOff = want.AckWait, want.MaxDeliver, nil
			have.InactiveThreshold = 0
			consumer, err := broker.js.UpdateConsumer(ctx, cfg.Stream, have)
			return checkNATSConsumer(consumer, err, cfg)
		}
		// Releases before ADR-20261101093512 created an ephemeral one, which
		// the server still removes when idle after it is made durable.
		broker.setPosition(cfg.Stream, cfg.Durable, natsPosition{next: info.AckFloor.Stream + 1, at: time.Now()})
		if err := broker.js.DeleteConsumer(ctx, cfg.Stream, cfg.Durable); err != nil && !errors.Is(err, jetstream.ErrConsumerNotFound) {
			return nil, fmt.Errorf("nats_poller: replace consumer %s/%s: %w", cfg.Stream, cfg.Durable, err)
		}
	}
	if start := natsResumeSequence(ctx, broker, cfg); start > 0 {
		want.DeliverPolicy, want.OptStartSeq = jetstream.DeliverByStartSequencePolicy, start
	}
	consumer, err := broker.js.CreateConsumer(ctx, cfg.Stream, want)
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
// stream, when that is not known or the stream itself was created again.
func natsResumeSequence(ctx context.Context, broker *natsBroker, cfg natsConfig) uint64 {
	position, ok := broker.position(cfg.Stream, cfg.Durable)
	if !ok {
		return 0
	}
	stream, err := broker.js.Stream(ctx, cfg.Stream)
	if err != nil {
		return 0
	}
	info := stream.CachedInfo()
	if info.Created.After(position.at) || info.State.LastSeq+1 < position.next {
		return 0
	}
	return position.next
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
