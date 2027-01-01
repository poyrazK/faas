package sched

import (
	"context"
	"net"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// NewKafkaPollerWithoutEgressGuard and NewRedisPollerWithoutEgressGuard build
// the production pollers with a plain dialer: the egress guard refuses the
// loopback address a test broker listens on. The Kafka one looks for new
// partitions every second.
func NewKafkaPollerWithoutEgressGuard(t sqlc.Trigger) (TriggerSource, error) {
	cfg, err := decodeKafkaConfig(t)
	if err != nil {
		return nil, err
	}
	dialer, err := buildKafkaDialer(cfg)
	if err != nil {
		return nil, err
	}
	dialer.DialFunc = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
	return newKafkaPollerWithDialer(cfg, dialer,
		kgo.MetadataMinAge(100*time.Millisecond), kgo.MetadataMaxAge(time.Second))
}

func NewRedisPollerWithoutEgressGuard(t sqlc.Trigger) (TriggerSource, error) {
	cfg, err := decodeRedisConfig(t)
	if err != nil {
		return nil, err
	}
	opts := redisTriggerOptions(cfg)
	opts.Dialer = redisTLSDial((&net.Dialer{Timeout: 5 * time.Second}).DialContext, opts.TLSConfig)
	return newRedisPollerWithClient(redis.NewClient(opts), t, cfg)
}

// unguardedNATSBrokers is the connection pool of tests. As in production a
// rebuilt poller finds its predecessor's connection there.
var unguardedNATSBrokers = newNATSBrokerPool(func(rawURL string) (*natsBroker, error) {
	return newNATSBrokerWithDialer(rawURL, &net.Dialer{Timeout: 5 * time.Second})
}, 5*time.Second)

// NewNATSPollerWithoutEgressGuard does the same for NATS.
func NewNATSPollerWithoutEgressGuard(t sqlc.Trigger) (TriggerSource, error) {
	return newPooledNATSPoller(unguardedNATSBrokers, t)
}

// SetNATSProgressInterval sets how often a delivery in progress is reported.
func SetNATSProgressInterval(t interface{ Cleanup(func()) }, every time.Duration) {
	before := natsProgressInterval
	natsProgressInterval = every
	t.Cleanup(func() { natsProgressInterval = before })
}

// RescueOverdueTriggerRecordsNow has the next tick look for overdue records.
func (l *Loop) RescueOverdueTriggerRecordsNow() {
	l.triggerPollersMu.Lock()
	defer l.triggerPollersMu.Unlock()
	clear(l.triggerRescues)
}

// NATSUnsettled is how many messages src has read that are not settled.
func NATSUnsettled(src TriggerSource) int {
	n := src.(*pooledNATSPoller).triggerSource.(*natsPoller)
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.open)
}

// NATSResumeSequence is where a consumer last seen at next is created again.
func NATSResumeSequence(ctx context.Context, rawURL, stream string, next uint64) (uint64, error) {
	broker, err := newNATSBrokerWithDialer(rawURL, &net.Dialer{Timeout: 5 * time.Second})
	if err != nil {
		return 0, err
	}
	defer func() { _ = broker.Close() }()
	broker.setPosition(stream, "faas", natsPosition{next: next, at: time.Now()})
	return natsResumeSequence(ctx, broker, natsConfig{Stream: stream, Durable: "faas"})
}
