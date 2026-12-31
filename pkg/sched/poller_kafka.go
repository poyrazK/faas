// poller_kafka.go — Kafka consumer-group poller
// (issue #757 / ADR-0NN, commit #10 of feat-triggers-mega).
//
// One consumer-group reader (kafka_reader.go) per kind=kafka trigger. Pulls
// messages via FetchMessage (non-committing read; commit is a separate
// explicit CommitMessages call) and hands them to the dispatch tick as
// SourceRecord slices.
//
// Ack settles a record; a terminal Nack (attempts exhausted, a poison
// record under the "commit" strategy) settles it too. A consumer group
// commits per partition, and committing an offset commits every offset
// before it, so a partition commits only settled records below its
// lowest record still open.
//
// A retryable Nack keeps the record and hands it back on the next Poll.
// A consumer-group Reader cannot SetOffset, so rewinding did nothing and
// the next commit skipped the failed record. The record stays open, so
// nothing past it commits and a restart redelivers it from the broker.
// NackUntil keeps a cooling retry back until it is due, and Defer hands a
// record the batch left out back first in the next Poll.
//
// Record IDs are topic/partition/offset@timestamp, the same on every
// redelivery, so attempts carry over; the topic and the record timestamp
// keep a new topic or a recreated one from reusing an old record's ID
// (ADR-20261101093512). Records stored before that used partition-offset.
//
// Connection sharing: one reader per trigger, which follows the group's
// partition assignment. Many kind=kafka triggers → many readers → many
// connections. The connection budget is
// bounded by the per-account trigger cap (Hobby 2, Pro 10,
// Scale 50 — see pkg/api/limits.go TriggerLimitPerAccount).

package sched

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	kafka "github.com/segmentio/kafka-go"
	kafkaSASL "github.com/segmentio/kafka-go/sasl"
	kafkaSASLPlain "github.com/segmentio/kafka-go/sasl/plain"
	kafkaSASLScram "github.com/segmentio/kafka-go/sasl/scram"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// kafkaBrokerOp is the minimal broker-side surface the poller's
// Ack/Nack methods need. Defined as an interface so unit tests
// can drive fetch, retry and commit without a broker — the test
// injects a stub that records the commits and asserts on them.
// Production wires a *kafkaGroupReader in newKafkaPoller.
type kafkaBrokerOp interface {
	FetchMessage(ctx context.Context) (kafka.Message, error)
	CommitMessages(ctx context.Context, msgs ...kafka.Message) error
	Stats() kafka.ReaderStats
	Close() error
}

// kafkaPoller wraps a consumer-group reader. One per
// kind=kafka trigger.
//
// inFlight holds the records handed to the dispatcher, by record ID.
// retry holds records a retryable Nack or Defer keeps for a later Poll;
// heldUntil holds back the ones NackUntil scheduled. open holds, per
// partition, every offset fetched and not yet settled; settled holds
// settled records waiting for the offsets below them.
type kafkaPoller struct {
	reader   kafkaBrokerOp
	brokers  []string
	topic    string
	groupID  string
	batchMax int
	// lag reads the group's committed lag; group keeps the consumer-group
	// errors kafka-go logs (kafka_broker_health.go). Either may be nil.
	lag   *kafkaLagReader
	group *kafkaGroupHealth

	mu        sync.Mutex
	inFlight  map[string]kafka.Message
	retry     []kafka.Message
	heldUntil map[string]time.Time
	open      map[int]map[int64]bool
	settled   map[int][]kafka.Message
}

// kafkaRecordID identifies a record across redeliveries: its topic,
// partition and offset, plus the record timestamp as the topic's
// generation, so a recreated topic whose offsets restart does not reuse an
// earlier record's ID (ADR-20261101093512). A record without a timestamp
// has none.
func kafkaRecordID(msg kafka.Message) string {
	id := fmt.Sprintf("%s/%d/%d", msg.Topic, msg.Partition, msg.Offset)
	if !msg.Time.IsZero() {
		id += fmt.Sprintf("@%d", msg.Time.UnixMilli())
	}
	return id
}

// kafkaLegacyRecordIDs are the IDs earlier releases stored msg under: the
// record ID (partition-offset) and, for work-bound triggers, the stable ID
// (topic/partition/offset).
func kafkaLegacyRecordIDs(msg kafka.Message) []string {
	return []string{fmt.Sprintf("%d-%d", msg.Partition, msg.Offset),
		fmt.Sprintf("%s/%d/%d", msg.Topic, msg.Partition, msg.Offset)}
}

// kafkaTLSConfig mirrors pkg/gregalemanifest.TLSConfig for the
// runtime side. The reason it lives here, not imported from the
// manifest package: pkg/gregalemanifest imports pkg/sched
// (sched.ParseSchedule); pkg/sched cannot import
// pkg/gregalemanifest without a cycle (same rationale as the
// parallel FilterClause in pkg/sched/filter.go). The validator
// in pkg/gregalemanifest is the load-time gate; the poller just
// decodes + builds a *tls.Config at dial time.
type kafkaTLSConfig struct {
	CACert     string `json:"ca_cert,omitempty"`
	ClientCert string `json:"client_cert,omitempty"`
	ClientKey  string `json:"client_key,omitempty"`
	SkipVerify bool   `json:"skip_verify,omitempty"`
}

// kafkaSASLConfig mirrors pkg/gregalemanifest.SASLConfig for the
// same reason as kafkaTLSConfig (cycle avoidance). The Mechanism
// string carries the closed-vocab value {PLAIN, SCRAM-SHA-256,
// SCRAM-SHA-512}; decodeSASLMechanism is the only place that
// maps the string onto a segmentio/kafka-go sasl.Mechanism.
type kafkaSASLConfig struct {
	Mechanism string `json:"mechanism"`
	Username  string `json:"username"`
	Password  string `json:"password"`
}

// kafkaConfig is the per-kind config blob decoded from
// trigger.Config json.RawMessage.
//
// Schema (validated in pkg/gregalemanifest.validateKindConfig,
// commit 2):
//
//	{
//	  "brokers": ["broker:9092", "broker2:9092"],
//	  "topic":   "orders.v1",
//	  "group":   "faas-orders",   // consumer group id
//	  "tls":    { ca_cert: ..., client_cert: ..., client_key: ..., skip_verify: ... }  // optional
//	  "sasl":   { mechanism: "PLAIN", username: ..., password: ... }                  // optional
//	}
type kafkaConfig struct {
	Brokers []string         `json:"brokers"`
	Topic   string           `json:"topic"`
	Group   string           `json:"group"`
	TLS     *kafkaTLSConfig  `json:"tls,omitempty"`
	SASL    *kafkaSASLConfig `json:"sasl,omitempty"`
}

func decodeKafkaConfig(t sqlc.Trigger) (kafkaConfig, error) {
	var cfg kafkaConfig
	if len(t.Config) == 0 {
		return cfg, fmt.Errorf("kafka_poller: trigger missing config")
	}
	if err := json.Unmarshal(t.Config, &cfg); err != nil {
		return cfg, fmt.Errorf("kafka_poller: decode config: %w", err)
	}
	if len(cfg.Brokers) == 0 {
		return cfg, fmt.Errorf("kafka_poller: trigger missing brokers")
	}
	if cfg.Topic == "" {
		return cfg, fmt.Errorf("kafka_poller: trigger missing topic")
	}
	if cfg.Group == "" {
		return cfg, fmt.Errorf("kafka_poller: trigger missing group")
	}
	// sasl.mechanism is the customer-facing string. The closed
	// vocab {PLAIN, SCRAM-SHA-256, SCRAM-SHA-512} mirrors
	// pkg/gregalemanifest.SASLMechanism; we re-validate here so a
	// half-shaped SASL block from a non-manifest edit (CLI hot
	// path, row hand-edit in psql) still surfaces a typed
	// error at the dispatcher rather than crashing inside
	// kafka.NewReader.
	if cfg.SASL != nil {
		switch cfg.SASL.Mechanism {
		case "PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512":
			// ok
		default:
			return cfg, fmt.Errorf("kafka_poller: sasl.mechanism=%q is not in the closed vocab {PLAIN, SCRAM-SHA-256, SCRAM-SHA-512}",
				cfg.SASL.Mechanism)
		}
		if cfg.SASL.Username == "" {
			return cfg, fmt.Errorf("kafka_poller: sasl.username is required")
		}
		if cfg.SASL.Password == "" {
			return cfg, fmt.Errorf("kafka_poller: sasl.password is required")
		}
	}
	return cfg, nil
}

// buildKafkaDialer assembles the kafka.Dialer from the decoded
// kafkaConfig. A nil TLS field produces a nil *tls.Config (plain
// TCP), a non-nil SASL field attaches the chosen sasl.Mechanism.
// Validation of the SASL mechanism closed-vocab happens in
// decodeKafkaConfig so this function trusts cfg.SASL.Mechanism.
//
// Returns (dialer, nil) on success or (nil, err) on a malformed
// PEM block (the only path that can fail here — segmentio/kafka-go
// constructors for both PLAIN and SCRAM succeed with non-empty
// username/password).
func buildKafkaDialer(cfg kafkaConfig) (*kafka.Dialer, error) {
	d := &kafka.Dialer{
		Timeout:  5 * time.Second,
		DialFunc: oci.EgressDialContext(&net.Dialer{Timeout: 5 * time.Second}),
	}
	if cfg.TLS != nil {
		tlsCfg, err := buildKafkaTLSConfig(cfg.TLS)
		if err != nil {
			return nil, fmt.Errorf("kafka_poller: build tls: %w", err)
		}
		d.TLS = tlsCfg
	}
	if cfg.SASL != nil {
		mech, err := kafkaSASLMechanism(cfg.SASL)
		if err != nil {
			return nil, err
		}
		d.SASLMechanism = mech
	}
	return d, nil
}

// buildKafkaTLSConfig assembles a *tls.Config from the per-trigger
// kafkaTLSConfig. MinVersion is forced to TLS 1.2 regardless of
// what the customer wrote (or didn't write) — the financial
// model forbids TLS 1.0/1.1 downgrades on managed tenants. CACert
// is appended to the system trust store via x509.NewCertPool;
// ClientCert + ClientKey become a single tls.Certificate for
// mTLS. SkipVerify is honoured verbatim — the plan-cap gate on
// SkipVerify lives in the apid handler (pkg/api/limits.go
// TLSSkipVerifyAllowed), not here.
func buildKafkaTLSConfig(t *kafkaTLSConfig) (*tls.Config, error) {
	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
	}
	if t.CACert != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(t.CACert)) {
			return nil, fmt.Errorf("kafka_poller: ca_cert is not a valid PEM block")
		}
		tlsCfg.RootCAs = pool
	}
	if t.ClientCert != "" || t.ClientKey != "" {
		// Both must be set together — validator in
		// pkg/gregalemanifest catches the half-wired case at
		// load time, but we surface a typed error here too in
		// case a row reaches the dispatcher outside the
		// validator path (CLI hot edit, psql).
		if t.ClientCert == "" || t.ClientKey == "" {
			return nil, fmt.Errorf("kafka_poller: tls.client_cert + tls.client_key must both be set")
		}
		cert, err := tls.X509KeyPair([]byte(t.ClientCert), []byte(t.ClientKey))
		if err != nil {
			return nil, fmt.Errorf("kafka_poller: tls X509KeyPair: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}
	tlsCfg.InsecureSkipVerify = t.SkipVerify
	return tlsCfg, nil
}

// kafkaSASLMechanism maps the customer-facing mechanism string to
// the segmentio/kafka-go sasl.Mechanism interface. PLAIN is a value
// struct (no error); SCRAM-SHA-256/512 are constructed via the
// scram.Mechanism factory which can fail on a malformed
// username/password (e.g. embedded NUL or unsupported UTF-8 byte
// pattern in the scram library's preprocessing).
func kafkaSASLMechanism(s *kafkaSASLConfig) (kafkaSASL.Mechanism, error) {
	switch s.Mechanism {
	case "PLAIN":
		return kafkaSASLPlain.Mechanism{Username: s.Username, Password: s.Password}, nil
	case "SCRAM-SHA-256":
		m, err := kafkaSASLScram.Mechanism(kafkaSASLScram.SHA256, s.Username, s.Password)
		if err != nil {
			return nil, fmt.Errorf("kafka_poller: scram-sha-256 mechanism: %w", err)
		}
		return m, nil
	case "SCRAM-SHA-512":
		m, err := kafkaSASLScram.Mechanism(kafkaSASLScram.SHA512, s.Username, s.Password)
		if err != nil {
			return nil, fmt.Errorf("kafka_poller: scram-sha-512 mechanism: %w", err)
		}
		return m, nil
	default:
		// Closed vocab is enforced upstream in decodeKafkaConfig;
		// this branch is defensive only (CLI hand-edit path).
		return nil, fmt.Errorf("kafka_poller: unsupported sasl.mechanism=%q", s.Mechanism)
	}
}

// newKafkaPoller resolves the trigger's per-kind config and joins its
// consumer group (kafka_reader.go). An existing group resumes from its
// committed offsets; a new one starts at the earliest record. Offsets are
// committed only by Ack and Nack.
func newKafkaPoller(t sqlc.Trigger) (triggerSource, error) {
	cfg, err := decodeKafkaConfig(t)
	if err != nil {
		return nil, err
	}
	dialer, err := buildKafkaDialer(cfg)
	if err != nil {
		return nil, err
	}
	return newKafkaPollerWithDialer(cfg, dialer)
}

// newKafkaPollerWithDialer joins the consumer group through dialer.
func newKafkaPollerWithDialer(cfg kafkaConfig, dialer *kafka.Dialer, extra ...kgo.Opt) (triggerSource, error) {
	group := newKafkaGroupHealth()
	reader, err := newKafkaGroupReader(cfg, dialer, group, extra...)
	if err != nil {
		return nil, err
	}
	return &kafkaPoller{
		reader:   reader,
		brokers:  cfg.Brokers,
		topic:    cfg.Topic,
		groupID:  cfg.Group,
		batchMax: 100,
		lag:      newKafkaLagReader(cfg, dialer),
		group:    group,
		inFlight: map[string]kafka.Message{},
		open:     map[int]map[int64]bool{},
		settled:  map[int][]kafka.Message{},
	}, nil
}

// Kind returns the trigger kind this poller handles.
func (k *kafkaPoller) Kind() string { return "kafka" }

// kafkaSettledBacklogBatches bounds settled-but-uncommitted records, in
// batches: 100 batches of 100 is 10,000 offsets (well under 1 MiB) per
// trigger, and at most that many records run again after a restart.
const kafkaSettledBacklogBatches = 100

// Poll fetches up to batchMax messages. We use FetchMessage
// (non-committing) so we can hold the messages across the
// dispatch tick and only commit them after the function returns
// 2xx via Ack.
//
// Loop exits early on:
//   - context cancel  (schedd shutdown / per-tick deadline)
//   - empty fetch     (no messages available right now)
//   - PollResult.Error (broker-side problem)
func (k *kafkaPoller) Poll(ctx context.Context, t sqlc.Trigger) PollResult {
	limit := k.batchMax
	if t.BatchSizeMax > 0 && t.BatchSizeMax < int32(limit) {
		limit = int(t.BatchSizeMax)
	}
	out := make([]SourceRecord, 0, limit)
	// Records a retryable Nack or Defer kept come back first, once due.
	k.mu.Lock()
	k.followReaderLocked()
	// Bound fetched-but-uncommitted work to one natural poll batch. A poison
	// offset or failed commit must exert backpressure instead of retaining an
	// unbounded read-ahead queue. Settlements need no message bodies.
	if err := k.commitSettledLocked(ctx); err != nil {
		k.mu.Unlock()
		return k.pollHealth(ctx, PollResult{Error: err})
	}
	// Open records carry payloads (in flight or waiting to retry), so they
	// stay within one batch. Settled records waiting for a lower offset of
	// their partition to settle keep only topic/partition/offset; they get a
	// separate, larger bound, so one record cooling in retry (or held by
	// seek-to-offset) does not stop every other partition after one batch
	// (ADR-20261101093512 amendment 2026-11-13).
	open, settled := 0, 0
	for _, offsets := range k.open {
		open += len(offsets)
	}
	for _, done := range k.settled {
		settled += len(done)
	}
	fetchBudget := max(0, limit-open)
	if settled >= limit*kafkaSettledBacklogBatches {
		fetchBudget = 0
	}
	now := time.Now()
	held := k.retry[:0]
	for _, msg := range k.retry {
		id := kafkaRecordID(msg)
		if len(out) >= limit || now.Before(k.heldUntil[id]) {
			held = append(held, msg)
			continue
		}
		delete(k.heldUntil, id)
		out = append(out, kafkaSourceRecord(msg))
		k.inFlight[id] = msg
	}
	k.retry = held
	k.mu.Unlock()
	for len(out) < limit && fetchBudget > 0 {
		// Per-fetch context: short enough that an idle trigger
		// doesn't block the dispatcher, long enough to coalesce.
		fetchCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		msg, err := k.reader.FetchMessage(fetchCtx)
		cancel()
		if err != nil {
			// io.EOF + context.DeadlineExceeded are the normal
			// idle signals — exit the loop with what we have.
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) {
				break
			}
			// Context cancel from the parent (schedd shutdown)
			// is also a normal exit.
			if errors.Is(err, context.Canceled) {
				break
			}
			// Anything else is a broker error — surface so the
			// dispatcher can mark the records as
			// dead_letter(reason='broker_error').
			if len(out) > 0 {
				// Records already taken from the retry queue still go out;
				// the broker error shows on the next poll.
				break
			}
			return PollResult{Error: fmt.Errorf("kafka_poller: fetch: %w", err)}
		}
		fetchBudget--
		out = append(out, kafkaSourceRecord(msg))
		k.mu.Lock()
		k.followReaderLocked()
		k.inFlight[kafkaRecordID(msg)] = msg
		if k.open == nil {
			k.open = map[int]map[int64]bool{}
		}
		if k.open[msg.Partition] == nil {
			k.open[msg.Partition] = map[int64]bool{}
		}
		k.open[msg.Partition][msg.Offset] = true
		k.mu.Unlock()
	}
	return k.pollHealth(ctx, PollResult{Records: out})
}

// followReaderLocked applies what the reader learned since the last call: it
// forgets the partitions the group took away and settles transaction
// markers. A record of such a partition still being delivered keeps running;
// its Ack then finds nothing to commit. Caller holds k.mu.
func (k *kafkaPoller) followReaderLocked() {
	tracker, ok := k.reader.(kafkaPartitionTracker)
	if !ok {
		return
	}
	for _, partition := range tracker.takeRevoked() {
		delete(k.open, partition)
		delete(k.settled, partition)
		for id, msg := range k.inFlight {
			if msg.Partition == partition {
				delete(k.inFlight, id)
			}
		}
		for _, msg := range k.retry {
			if msg.Partition == partition {
				delete(k.heldUntil, kafkaRecordID(msg))
			}
		}
		k.retry = withoutKafkaPartition(k.retry, partition)
	}
	for _, marker := range tracker.takeMarkers() {
		k.settled[marker.Partition] = append(k.settled[marker.Partition], marker)
	}
}

// kafkaRecordMetadata names the record's place in its topic and its key, when
// it has one: as text, or as base64 when it is not text.
func kafkaRecordMetadata(msg kafka.Message) map[string]any {
	meta := map[string]any{
		"topic":           msg.Topic,
		"partition":       msg.Partition,
		"offset":          msg.Offset,
		"high_water_mark": msg.HighWaterMark,
	}
	if msg.Key != nil {
		setRecordKey(meta, msg.Key)
	}
	return meta
}

func kafkaSourceRecord(msg kafka.Message) SourceRecord {
	// Headers: kafka-go's Header is [{Key, Value}]; flatten into a
	// map[string]string. Duplicate keys are kept-last (matches the
	// wire's "last wins" semantics).
	hdrs := map[string]string{}
	for _, h := range msg.Headers {
		hdrs[h.Key] = string(h.Value)
	}
	id := kafkaRecordID(msg)
	return SourceRecord{
		ItemIdentifier:    id,
		StableIdentifier:  id,
		LegacyIdentifiers: kafkaLegacyRecordIDs(msg),
		Payload:           msg.Value,
		Headers:           hdrs,
		Metadata:          kafkaRecordMetadata(msg),
		ReceivedAt:        msg.Time,
	}
}

// Ack settles each record; settled records commit once every record
// below them in their partition has settled too.
func (k *kafkaPoller) Ack(commitCtx context.Context, _ sqlc.Trigger, ids []string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.followReaderLocked()
	for _, id := range ids {
		if msg, ok := k.inFlight[id]; ok {
			delete(k.inFlight, id)
			k.settleLocked(msg)
		}
	}
	return k.commitSettledLocked(commitCtx)
}

// Nack decides each record's fate by reason:
//
//   - max_attempts: terminal; the record settles, so it commits in turn.
//   - poison_record: the trigger's broker_poison_strategy decides.
//     "commit" (default, and the empty value) settles it; the dead-letter
//     row keeps the payload. "seek-to-offset" keeps it at the head of the
//     partition: it is handed back on every Poll and nothing past it
//     commits until an operator acts.
//   - anything else (a retryable failure): the record is kept and handed
//     back on the next Poll; it stays open, so nothing past it commits.
func (k *kafkaPoller) Nack(commitCtx context.Context, t sqlc.Trigger, ids []string, reason string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.followReaderLocked()
	for _, id := range ids {
		msg, ok := k.inFlight[id]
		if !ok {
			continue
		}
		delete(k.inFlight, id)
		switch {
		case reason == triggerReasonMaxAttempts:
			k.settleLocked(msg)
		case reason == triggerReasonPoisonRecord && t.BrokerPoisonStrategy != "seek-to-offset":
			k.settleLocked(msg)
		default:
			k.retry = append(k.retry, msg)
		}
	}
	return k.commitSettledLocked(commitCtx)
}

// Defer hands records the batch left out back first in the next Poll,
// in their order; they stay open, so nothing past them commits.
func (k *kafkaPoller) Defer(_ context.Context, _ sqlc.Trigger, ids []string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	back := make([]kafka.Message, 0, len(ids)+len(k.retry))
	for _, id := range ids {
		if msg, ok := k.inFlight[id]; ok {
			delete(k.inFlight, id)
			back = append(back, msg)
		}
	}
	k.retry = append(back, k.retry...)
	return nil
}

// NackUntil keeps retried records back until their retry is due
// (until[i] for ids[i]) instead of handing them back on every Poll while
// they cool. They stay open, so nothing past them commits.
func (k *kafkaPoller) NackUntil(_ context.Context, _ sqlc.Trigger, ids []string, until []time.Time) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.heldUntil == nil {
		k.heldUntil = map[string]time.Time{}
	}
	for i, id := range ids {
		msg, ok := k.inFlight[id]
		if !ok {
			continue
		}
		delete(k.inFlight, id)
		k.heldUntil[id] = until[i]
		k.retry = append(k.retry, msg)
	}
	return nil
}

// settleLocked marks msg done. Caller holds k.mu.
func (k *kafkaPoller) settleLocked(msg kafka.Message) {
	delete(k.heldUntil, kafkaRecordID(msg))
	if open := k.open[msg.Partition]; open != nil {
		delete(open, msg.Offset)
	}
	if k.settled == nil {
		k.settled = map[int][]kafka.Message{}
	}
	k.settled[msg.Partition] = append(k.settled[msg.Partition], kafka.Message{
		Topic: msg.Topic, Partition: msg.Partition, Offset: msg.Offset,
	})
}

// commitSettledLocked commits, per partition, the settled records below
// the lowest offset still open. A failed commit keeps them for the next
// call. Caller holds k.mu.
func (k *kafkaPoller) commitSettledLocked(ctx context.Context) error {
	var commit []kafka.Message
	for partition, done := range k.settled {
		floor, bounded := int64(0), false
		for offset := range k.open[partition] {
			if !bounded || offset < floor {
				floor, bounded = offset, true
			}
		}
		keep := done[:0]
		for _, msg := range done {
			if bounded && msg.Offset >= floor {
				keep = append(keep, msg)
				continue
			}
			commit = append(commit, msg)
		}
		k.settled[partition] = keep
	}
	if len(commit) == 0 {
		return nil
	}
	if err := k.reader.CommitMessages(ctx, commit...); err != nil {
		for _, msg := range commit {
			k.settled[msg.Partition] = append(k.settled[msg.Partition], msg)
		}
		return fmt.Errorf("kafka_poller: commit: %w", err)
	}
	return nil
}

// Close leaves the group. After Close, the reader can't be
// reused — the dispatcher must construct a new poller if the
// trigger is unpaused.
func (k *kafkaPoller) Close() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	for kk := range k.inFlight {
		delete(k.inFlight, kk)
	}
	k.lag.close()
	return k.reader.Close()
}

func init() {
	registerPoller("kafka", func(t sqlc.Trigger) (triggerSource, error) {
		return newKafkaPoller(t)
	})
}
