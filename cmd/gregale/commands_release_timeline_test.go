package main_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestReleaseTimelineIncidentRecoveryStatus(t *testing.T) {
	const deployment = "b9effd3d-1b32-400e-8ffd-5c1a678d720c"
	const incident = "bafc122b-0e1b-483f-9b2d-9179e1330808"
	main.ResetJSONOut(t)
	fake := main.AuthedFakeAPI(t, `{"incident_id":"`+incident+`","next_cursor":"page-two","items":[{"event_source":"ledger","event_id":"needs-retry","accepted_at":"2026-12-01T10:00:00.123456Z","receipt_available":true,"status":"routing_retryable","routing_state":"failed","routing_reason":"invocation_enqueue_failed","item_url":"/v1/event-replays/job/items?acceptance_id=42"}]}`, http.StatusOK)
	args := []string{"release", "timeline", deployment, "--routing-incident", incident, "--recovery-status", "--retryable-only", "--after", "page-one"}
	if code, _, _ := runCLI(t, append(args, "--preview-recovery")...); code == 0 || *fake.SawPath() != "" {
		t.Fatalf("conflicting recovery flags exit=%d path=%s", code, *fake.SawPath())
	}
	code, stdout, stderr := runCLI(t, args...)
	query, err := url.ParseQuery(*fake.SawQuery())
	wantPath := "/v1/deployments/" + deployment + "/event-routing-incidents/" + incident + "/recovery/status"
	if code != 0 || err != nil || *fake.SawMethod() != "GET" || *fake.SawPath() != wantPath ||
		query.Get("after") != "page-one" || query.Get("retryable_only") != "true" {
		t.Fatalf("status command exit=%d stderr=%q request=%s %s?%s", code, stderr, *fake.SawMethod(), *fake.SawPath(), *fake.SawQuery())
	}
	for _, want := range []string{"ledger/needs-retry", "Routing failed · retry available", "acceptance_id=42", "--after page-two"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("status output missing %q: %s", want, stdout)
		}
	}
}

// adr: 20261022120744 — `gregale release timeline` prints the release,
// then one event per line.
func TestReleaseTimelineLines(t *testing.T) {
	traffic := 10
	timeline := api.ReleaseTimeline{DeploymentID: "d42", App: "shop", Revision: 42, Phase: api.ReleasePhaseHeld,
		Summary: "Held at step 2 of 4, 10% of traffic: waiting for 1 more approval(s)", StableDeploymentID: "d41", StableRevision: 41,
		DeployedBy: "ana@example.com", CommitSHA: strings.Repeat("c", 40),
		Approval: &api.ReleaseApprovalStatus{State: api.ReleaseApprovalStateWaiting, RequiredApprovals: 1},
		Gates: []api.ReleaseGateResult{{Name: "orders", Kind: "custom_metric", Passed: false, Summary: "orders averaged 3 (fails below 5)"},
			{Name: "checkout-probe", Kind: "synthetic", Passed: true, NotJudged: true, Summary: "not judged: 4 of 6 checkout probes so far"}},
		Events: []api.ReleaseTimelineEvent{
			{At: "2026-10-22T09:00:00Z", Kind: api.ReleaseEventCreated, Summary: "Deployed by ana@example.com", Actor: "ana@example.com"},
			{At: "2026-10-22T09:13:00Z", Kind: api.ReleaseEventHeld, Summary: "Held at 10% of traffic: waiting for 1 more approval(s)", Actor: "Gregale",
				TrafficPercent: &traffic, Repeats: 2},
		},
		Truncated: true,
	}
	got := strings.Join(main.ReleaseTimelineLines(timeline), "\n")
	want := strings.Join([]string{
		"v42 of shop · held · Held at step 2 of 4, 10% of traffic: waiting for 1 more approval(s)",
		"replaces v41 · deployed by ana@example.com · commit cccccccccccc",
		"Approvals: waiting, 0 of 1",
		"Gate orders failed: orders averaged 3 (fails below 5)",
		"Gate checkout-probe not judged: 4 of 6 checkout probes so far",
		"",
		"2026-10-22 09:00:00  created            Deployed by ana@example.com · ana@example.com",
		"2026-10-22 09:13:00  held               Held at 10% of traffic: waiting for 1 more approval(s) (3 times) · Gregale",
		"(older history is not shown)",
	}, "\n")
	if got != want {
		t.Fatalf("lines:\n%s\nwant:\n%s", got, want)
	}
}

func TestReleaseTimelineShowsEventLossRollbackReceipt(t *testing.T) {
	receipt := api.EventReceiptURL("billing.us", "invoice-150")
	timeline := api.ReleaseTimeline{App: "invoice-worker", Events: []api.ReleaseTimelineEvent{{
		At: "2026-11-30T12:00:00Z", Kind: api.ReleaseEventRolledBack, Summary: "Event loss hold deadline reached",
		Decision: &api.RolloutDecision{Rule: api.RolloutRuleAbortEventLossTimeout,
			EventLossPromotion: &api.EventLossPromotionReport{History: api.EventRoutingImpactResponse{
				Examples: []api.EventRoutingImpactExample{{ReceiptURL: receipt}},
			}}},
	}}}
	if got := strings.Join(main.ReleaseTimelineLines(timeline), "\n"); !strings.Contains(got, "Event loss hold deadline reached") || !strings.Contains(got, receipt) {
		t.Fatalf("missing rollback details:\n%s", got)
	}
}
