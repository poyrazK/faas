// Package rediscache holds apid's managed Redis cache logic outside the
// server wiring (ADR-982, ADR-20261116192126).
package rediscache

import (
	"math"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Usage converts a cache's usage sample to its API shape
// (ADR-20261116192126 amendment 2). The used percentage is rounded to one
// decimal and is 0 when the sample has no maxmemory.
func Usage(sample state.ManagedValkeyCacheSample) *api.RedisCacheUsage {
	usage := &api.RedisCacheUsage{
		SampledAt: sample.SampledAt, UsedMemoryBytes: sample.UsedMemoryBytes, MaxMemoryBytes: sample.MaxmemoryBytes,
		Keys: sample.Keys, EvictedKeys: sample.EvictedKeys, ExpiredKeys: sample.ExpiredKeys,
		KeyspaceHits: sample.KeyspaceHits, KeyspaceMisses: sample.KeyspaceMisses,
		ConnectedClients: sample.ConnectedClients, UptimeSeconds: sample.UptimeSeconds,
	}
	if sample.MaxmemoryBytes > 0 {
		usage.UsedMemoryPct = math.Round(float64(sample.UsedMemoryBytes)*1000/float64(sample.MaxmemoryBytes)) / 10
	}
	return usage
}
