package mcpmanagement

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func rolloutComparisonFixture(until time.Time, deployment string) *api.DebugRouteRolloutComparison {
	start, end := until.Add(-14*time.Minute+35*time.Second), until.Add(-12*time.Minute+20*time.Second)
	beforeEnd, afterStart := until.Add(-14*time.Minute), until.Add(-11*time.Minute)
	return &api.DebugRouteRolloutComparison{StartedAt: &start, CompletedAt: &end, DeploymentID: deployment,
		Before: &api.DebugRouteRolloutWindow{WindowStart: beforeEnd.Add(-5 * time.Minute), WindowEnd: beforeEnd,
			DeploymentID: "previous-release", RequestCount: 112},
		After: &api.DebugRouteRolloutWindow{WindowStart: afterStart, WindowEnd: afterStart.Add(5 * time.Minute),
			DeploymentID: deployment, RequestCount: 100, ServerErrors: 12},
	}
}

func TestProjectRouteRolloutComparison(t *testing.T) {
	for _, tc := range []struct {
		name, status, reason string
		mutate               func(*api.DebugRouteRolloutComparison)
		inspect              bool
	}{
		{name: "crosses threshold", status: "worsened", inspect: true},
		{name: "already failing", status: "already_failing", inspect: true, mutate: func(c *api.DebugRouteRolloutComparison) {
			c.Before.ServerErrors = 13
		}},
		{name: "first window was below threshold", status: "post_rollout_below_threshold", inspect: true, mutate: func(c *api.DebugRouteRolloutComparison) {
			c.After.ServerErrors = 1
		}},
		{name: "sparse baseline", status: "inconclusive", reason: "insufficient_traffic", inspect: true, mutate: func(c *api.DebugRouteRolloutComparison) {
			c.Before.RequestCount = 12
		}},
		{name: "historical split", status: "inconclusive", reason: "split_traffic", inspect: true, mutate: func(c *api.DebugRouteRolloutComparison) {
			c.Reason, c.Before = "split_traffic", nil
		}},
		{name: "wrong deployment", status: "inconclusive", reason: "comparison_unavailable", mutate: func(c *api.DebugRouteRolloutComparison) {
			c.After.DeploymentID = "other-release"
		}},
		{name: "window overlaps rollout", status: "inconclusive", reason: "comparison_unavailable", mutate: func(c *api.DebugRouteRolloutComparison) {
			c.After.WindowStart = c.After.WindowStart.Add(-time.Minute)
			c.After.WindowEnd = c.After.WindowEnd.Add(-time.Minute)
		}},
		{name: "missing window without reason", status: "inconclusive", reason: "comparison_unavailable", mutate: func(c *api.DebugRouteRolloutComparison) {
			c.After = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			until := api.DebugRouteRecoveryWindowEnd(time.Now())
			e := api.DebugRouteRecoveryEvidence{WindowEnd: until, ServingDeploymentIDs: []string{"current-release"},
				RolloutComparison: rolloutComparisonFixture(until, "current-release")}
			if tc.mutate != nil {
				tc.mutate(e.RolloutComparison)
			}
			got := projectRouteRolloutComparison(e)
			if got.Status != tc.status || got.Reason != tc.reason || (got.Inspect != nil) != tc.inspect {
				t.Fatalf("unexpected comparison: %+v", got)
			}
			if got.After != nil && !tc.inspect {
				t.Fatalf("unverified window escaped: %+v", got.After)
			}
		})
	}
}
