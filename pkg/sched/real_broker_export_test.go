package sched

import (
	"net"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// NewKafkaPollerWithoutEgressGuard and NewRedisPollerWithoutEgressGuard build
// the production pollers with a plain dialer: the egress guard refuses the
// loopback address a test broker listens on.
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
	return newKafkaPollerWithDialer(cfg, dialer), nil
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
