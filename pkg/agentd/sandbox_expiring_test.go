package agentd

// adr: 20261224200000 §2 — which end sandbox.expiring warns about, and when.

import (
	"slices"
	"testing"
	"time"

	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestExpiringEnds(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	const life, idleOut = sandboxOutcomeLifetime, sandboxOutcomeIdle
	type end struct {
		left   time.Duration
		reason string
	}
	for _, tc := range []struct {
		name                string
		life, timeout, idle time.Duration
		want                []end
	}{
		{"lifetime far", time.Hour, 0, 0, nil},
		{"lifetime near", 50 * time.Second, 0, 0, []end{{50 * time.Second, life}}},
		{"idle near", time.Hour, 10 * time.Minute, 9*time.Minute + 30*time.Second, []end{{30 * time.Second, idleOut}}},
		{"idle far", time.Hour, 10 * time.Minute, 0, nil},
		{"a short idle timeout warns at half", time.Hour, time.Minute, 20 * time.Second, nil},
		{"a short idle timeout past half", time.Hour, time.Minute, 35 * time.Second, []end{{25 * time.Second, idleOut}}},
		{"lifetime before idle", 20 * time.Second, 10 * time.Minute, 9*time.Minute + 30*time.Second, []end{{20 * time.Second, life}}},
		// A busy session's idle end is always close and never due.
		{"a short idle timeout does not hide the lifetime", 55 * time.Second, 10 * time.Second, 3 * time.Second, []end{{55 * time.Second, life}}},
		{"both", 55 * time.Second, 10 * time.Second, 6 * time.Second, []end{{55 * time.Second, life}, {4 * time.Second, idleOut}}},
		{"already over", 0, 0, 0, nil},
	} {
		var got []end
		for _, e := range expiringEnds(now, tc.idle, agentstore.SandboxLease{ExpiresAt: now.Add(tc.life), IdleTimeout: tc.timeout}) {
			got = append(got, end{e.at.Sub(now), e.reason})
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
