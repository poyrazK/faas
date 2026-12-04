package api

import (
	"testing"
	"time"
)

func TestAppHealthAssessmentToleratesClockSkew(t *testing.T) {
	now := time.Date(2026, time.December, 3, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		offset time.Duration
		ttl    int
		want   bool
	}{
		{"fresh", -time.Second, 120, true},
		{"server clock ahead", 2 * time.Second, 120, true},
		{"beyond clock tolerance", AppHealthClockSkewAllowance + time.Nanosecond, 120, false},
		{"expired", -2 * time.Minute, 120, false},
		{"no validity period", time.Second, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			health := AppHealthResponse{
				EvaluatedAt: now.Add(tc.offset).Format(time.RFC3339Nano), ValidForSeconds: tc.ttl,
			}
			if got := health.Current(now); got != tc.want {
				t.Fatalf("Current() = %t, want %t", got, tc.want)
			}
		})
	}
}
