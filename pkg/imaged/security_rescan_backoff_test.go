package imaged

import (
	"testing"
	"time"
)

func TestRescanRetryDelay(t *testing.T) {
	const every = 6 * time.Hour
	for _, tc := range []struct {
		failures int
		want     time.Duration
	}{
		{1, 0},
		{securityScanFreeRetries, 0},
		{securityScanFreeRetries + 1, 20 * time.Minute},
		{securityScanFreeRetries + 2, 40 * time.Minute},
		{securityScanFreeRetries + 3, time.Hour},
		{securityScanFreeRetries + 4, time.Hour},
		{1000, time.Hour},
	} {
		if got := rescanRetryDelay(tc.failures, every); got != tc.want {
			t.Errorf("rescanRetryDelay(%d) = %s, want %s", tc.failures, got, tc.want)
		}
	}
}

// A deployment whose rescan cannot run is retried on every sweep through the
// renew margin and then less and less often; one scan that runs clears it.
func TestRescanBackoff(t *testing.T) {
	const every = 6 * time.Hour
	var b rescanBackoff
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	sweep := securityScanCheckEvery(every)
	scans := 0
	for range 144 { // one day of sweeps
		if !b.waiting("dep", now) {
			scans++
			b.record("dep", false, now, every)
		}
		now = now.Add(sweep)
	}
	if scans < securityScanFreeRetries || scans > 32 {
		t.Fatalf("a failing deployment was scanned %d times in a day, want %d..32", scans, securityScanFreeRetries)
	}
	if b.waiting("other", now) {
		t.Fatal("a deployment with no failures waits")
	}
	b.record("dep", false, now, every)
	if !b.waiting("dep", now.Add(sweep)) {
		t.Fatal("a deployment past its free retries does not wait")
	}
	b.record("dep", true, now, every)
	if b.waiting("dep", now) {
		t.Fatal("a deployment whose scan ran still waits")
	}
	b.record("gone", false, now, every)
	b.keep(map[string]struct{}{"dep": {}})
	if len(b.entries) != 0 {
		t.Fatalf("entries after keep = %d, want 0", len(b.entries))
	}
}
