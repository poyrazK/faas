package agentd

// adr: 20261224200000 §2 — which end sandbox.expiring warns about, and when.

import (
	"testing"
	"time"

	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestExpiringEnd(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name           string
		life, timeout  time.Duration
		idle, wantLeft time.Duration
		reason         string
	}{
		{"lifetime far", time.Hour, 0, 0, 0, ""},
		{"lifetime near", 50 * time.Second, 0, 0, 50 * time.Second, sandboxOutcomeLifetime},
		{"idle near", time.Hour, 10 * time.Minute, 9*time.Minute + 30*time.Second, 30 * time.Second, sandboxOutcomeIdle},
		{"idle far", time.Hour, 10 * time.Minute, 0, 0, ""},
		{"a short idle timeout warns at half", time.Hour, time.Minute, 20 * time.Second, 0, ""},
		{"a short idle timeout past half", time.Hour, time.Minute, 35 * time.Second, 25 * time.Second, sandboxOutcomeIdle},
		{"lifetime before idle", 20 * time.Second, 10 * time.Minute, 9*time.Minute + 30*time.Second, 20 * time.Second, sandboxOutcomeLifetime},
		{"already over", 0, 0, 0, 0, ""},
	} {
		at, reason := expiringEnd(now, tc.idle, agentstore.SandboxLease{ExpiresAt: now.Add(tc.life), IdleTimeout: tc.timeout})
		var left time.Duration
		if !at.IsZero() {
			left = at.Sub(now)
		}
		if left != tc.wantLeft || reason != tc.reason {
			t.Errorf("%s: %v %q, want %v %q", tc.name, left, reason, tc.wantLeft, tc.reason)
		}
	}
}
