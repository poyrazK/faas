package rediscache_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/rediscache"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestUsage(t *testing.T) {
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		used, max int64
		wantPct   float64
	}{
		{"quarter", 64 << 20, 256 << 20, 25},
		{"rounded to one decimal", 1, 3, 33.3},
		{"no maxmemory", 10, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := rediscache.Usage(state.ManagedValkeyCacheSample{
				SampledAt: at, UsedMemoryBytes: tc.used, MaxmemoryBytes: tc.max, Keys: 7, KeyspaceHits: 9, ConnectedClients: 2,
			})
			if got.UsedMemoryPct != tc.wantPct || got.Keys != 7 || got.KeyspaceHits != 9 ||
				got.ConnectedClients != 2 || !got.SampledAt.Equal(at) || got.MaxMemoryBytes != tc.max {
				t.Fatalf("usage = %+v, want %v%%", got, tc.wantPct)
			}
		})
	}
}
