// kafka_reader.go — the consumer-group client behind a Kafka trigger
// (ADR-20261231180000).
//
// It is franz-go, not kafka-go, whose group reader cannot serve a trigger:
// it hands transaction markers and the records of aborted transactions to the
// application, and it never reads a partition or topic created after it
// joined the group. The poller keeps its kafkaBrokerOp interface.

package sched

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	kafka "github.com/segmentio/kafka-go"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sasl"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"
)

const (
	kafkaClientID = "gregale-schedd"
	// kafkaMetadataMaxAge bounds how long a new partition or a topic created
	// after its trigger stays unread.
	kafkaMetadataMaxAge = 30 * time.Second
	// kafkaFetchMaxBytes bounds what one broker returns per fetch. A record
	// larger than it is still returned, alone.
	kafkaFetchMaxBytes = 10_000_000
	// kafkaPollMaxRecords bounds the records one client poll moves into
	// buffer.
	kafkaPollMaxRecords = 100
	// kafkaCommitTimeout bounds one offset commit.
	kafkaCommitTimeout = 10 * time.Second
)

// kafkaPartitionTracker is what a poller learns from its reader besides
// records. A reader without it (a test's) has a fixed assignment.
type kafkaPartitionTracker interface {
	// takeRevoked returns the partitions the group took away since the last
	// call. What the poller holds of them is another consumer's now, or is
	// read again from the committed offset.
	takeRevoked() []int
	// takeMarkers returns the transaction markers read since the last call:
	// offsets that carry no record and only have to be committed past.
	takeMarkers() []kafka.Message
}

// kafkaGroupReader adapts a franz-go group consumer to kafkaBrokerOp.
type kafkaGroupReader struct {
	client *kgo.Client

	mu      sync.Mutex
	buffer  []kafka.Message
	markers []kafka.Message
	owned   map[int]bool
	revoked map[int]bool
}

// newKafkaGroupReader builds the consumer. It connects in the background, so
// an unreachable broker shows in health, not here. extra options come last, so
// a test can shorten an interval.
func newKafkaGroupReader(cfg kafkaConfig, dialer *kafka.Dialer, health *kafkaGroupHealth, extra ...kgo.Opt) (*kafkaGroupReader, error) {
	r := &kafkaGroupReader{owned: map[int]bool{}, revoked: map[int]bool{}}
	dial := dialer.DialFunc
	if dial == nil {
		dial = (&net.Dialer{Timeout: dialer.Timeout}).DialContext
	}
	opts := []kgo.Opt{
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ClientID(kafkaClientID),
		kgo.Dialer(brokerTLSDial("kafka_poller", dial, dialer.TLS)),
		kgo.ConsumerGroup(cfg.Group),
		kgo.ConsumeTopics(cfg.Topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		// The assignors kafka-go used, so a consumer of an earlier release and
		// this one can share the group during a rollout.
		kgo.Balancers(kgo.RangeBalancer(), kgo.RoundRobinBalancer()),
		kgo.FetchIsolationLevel(kgo.ReadCommitted()),
		// Markers are kept to commit past them: otherwise the group's lag
		// never reaches zero on a topic written with transactions.
		kgo.KeepControlRecords(),
		kgo.DisableAutoCommit(),
		// A partition cannot be revoked between a poll and the buffering of
		// its records.
		kgo.BlockRebalanceOnPoll(),
		kgo.OnPartitionsAssigned(r.assigned),
		kgo.OnPartitionsRevoked(r.dropped),
		kgo.OnPartitionsLost(r.dropped),
		kgo.MetadataMaxAge(kafkaMetadataMaxAge),
		kgo.FetchMaxWait(500 * time.Millisecond),
		kgo.FetchMaxBytes(kafkaFetchMaxBytes),
		kgo.FetchMaxPartitionBytes(kafkaFetchMaxBytes / 2),
		kgo.WithHooks(kafkaHealthHooks{health}),
	}
	if cfg.SASL != nil {
		mechanism, err := kafkaGroupSASL(cfg.SASL)
		if err != nil {
			return nil, err
		}
		opts = append(opts, kgo.SASL(mechanism))
	}
	client, err := kgo.NewClient(append(opts, extra...)...)
	if err != nil {
		return nil, fmt.Errorf("kafka_poller: build consumer: %w", err)
	}
	r.client = client
	return r, nil
}

func kafkaGroupSASL(s *kafkaSASLConfig) (sasl.Mechanism, error) {
	switch s.Mechanism {
	case "PLAIN":
		return plain.Auth{User: s.Username, Pass: s.Password}.AsMechanism(), nil
	case "SCRAM-SHA-256":
		return scram.Auth{User: s.Username, Pass: s.Password}.AsSha256Mechanism(), nil
	case "SCRAM-SHA-512":
		return scram.Auth{User: s.Username, Pass: s.Password}.AsSha512Mechanism(), nil
	}
	return nil, fmt.Errorf("kafka_poller: unsupported sasl.mechanism=%q", s.Mechanism)
}

func (r *kafkaGroupReader) assigned(_ context.Context, _ *kgo.Client, topics map[string][]int32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, partitions := range topics {
		for _, p := range partitions {
			r.owned[int(p)] = true
		}
	}
}

// dropped runs on the client's goroutine, so it only notes the partitions:
// the poller may be waiting on this client while it holds its own lock.
func (r *kafkaGroupReader) dropped(_ context.Context, _ *kgo.Client, topics map[string][]int32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, partitions := range topics {
		for _, p := range partitions {
			delete(r.owned, int(p))
			r.revoked[int(p)] = true
			r.buffer = withoutKafkaPartition(r.buffer, int(p))
			r.markers = withoutKafkaPartition(r.markers, int(p))
		}
	}
}

func withoutKafkaPartition(msgs []kafka.Message, partition int) []kafka.Message {
	var kept []kafka.Message
	for _, msg := range msgs {
		if msg.Partition != partition {
			kept = append(kept, msg)
		}
	}
	return kept
}

func (r *kafkaGroupReader) takeRevoked() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]int, 0, len(r.revoked))
	for p := range r.revoked {
		out = append(out, p)
	}
	clear(r.revoked)
	return out
}

func (r *kafkaGroupReader) takeMarkers() []kafka.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.markers
	r.markers = nil
	return out
}

// FetchMessage returns the next record, waiting for one until ctx ends.
func (r *kafkaGroupReader) FetchMessage(ctx context.Context) (kafka.Message, error) {
	for {
		if msg, ok := r.next(); ok {
			return msg, nil
		}
		fetches := r.client.PollRecords(ctx, kafkaPollMaxRecords)
		r.take(fetches)
		r.client.AllowRebalance()
		if fetches.IsClientClosed() {
			return kafka.Message{}, io.EOF
		}
		if msg, ok := r.next(); ok {
			return msg, nil
		}
		if err := ctx.Err(); err != nil {
			return kafka.Message{}, err
		}
		if err := fetches.Err(); err != nil {
			return kafka.Message{}, err
		}
	}
}

func (r *kafkaGroupReader) next() (kafka.Message, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.buffer) == 0 {
		return kafka.Message{}, false
	}
	msg := r.buffer[0]
	r.buffer[0] = kafka.Message{}
	r.buffer = r.buffer[1:]
	return msg, true
}

func (r *kafkaGroupReader) take(fetches kgo.Fetches) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fetches.EachPartition(func(p kgo.FetchTopicPartition) {
		for _, rec := range p.Records {
			msg := kafkaMessage(rec, p.HighWatermark)
			if rec.Attrs.IsControl() {
				r.markers = append(r.markers, kafka.Message{Topic: msg.Topic, Partition: msg.Partition, Offset: msg.Offset})
				continue
			}
			r.buffer = append(r.buffer, msg)
		}
	})
}

func kafkaMessage(rec *kgo.Record, highWatermark int64) kafka.Message {
	msg := kafka.Message{Topic: rec.Topic, Partition: int(rec.Partition), Offset: rec.Offset,
		HighWaterMark: highWatermark, Key: rec.Key, Value: rec.Value}
	for _, h := range rec.Headers {
		msg.Headers = append(msg.Headers, kafka.Header{Key: h.Key, Value: h.Value})
	}
	// A record without a timestamp has none in its ID either (kafkaRecordID),
	// as it did under kafka-go.
	if rec.Timestamp.UnixMilli() > 0 {
		msg.Time = rec.Timestamp.UTC()
	}
	return msg
}

// CommitMessages commits past the highest of msgs in each partition. One the
// group has taken away is left out: its commits are its new consumer's, and
// this one would move them back.
func (r *kafkaGroupReader) CommitMessages(ctx context.Context, msgs ...kafka.Message) error {
	records := make([]*kgo.Record, 0, len(msgs))
	r.mu.Lock()
	for _, msg := range msgs {
		if r.owned[msg.Partition] {
			records = append(records, &kgo.Record{Topic: msg.Topic, Partition: int32(msg.Partition), //nolint:gosec // G115: partition came from an int32
				Offset: msg.Offset, LeaderEpoch: -1})
		}
	}
	r.mu.Unlock()
	if len(records) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, kafkaCommitTimeout)
	defer cancel()
	if err := r.client.CommitRecords(ctx, records...); err != nil {
		return fmt.Errorf("commit offsets: %w", err)
	}
	return nil
}

func (r *kafkaGroupReader) Stats() kafka.ReaderStats { return kafka.ReaderStats{} }

// Close leaves the group and closes the connections.
func (r *kafkaGroupReader) Close() error {
	r.client.CloseAllowingRebalance()
	return nil
}

// kafkaHealthHooks passes the client's connection and group failures, which
// it retries on its own, to the trigger's health.
type kafkaHealthHooks struct{ health *kafkaGroupHealth }

func (h kafkaHealthHooks) OnBrokerConnect(meta kgo.BrokerMetadata, _ time.Duration, _ net.Conn, err error) {
	if err != nil && !errors.Is(err, kgo.ErrClientClosed) {
		h.health.observe(fmt.Sprintf("connect to broker %s: %v", net.JoinHostPort(meta.Host, fmt.Sprint(meta.Port)), err))
	}
}

func (h kafkaHealthHooks) OnGroupManageError(err error) {
	if !errors.Is(err, kgo.ErrClientClosed) {
		h.health.observe(fmt.Sprintf("group session: %v", err))
	}
}
