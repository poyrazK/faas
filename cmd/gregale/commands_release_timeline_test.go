package main_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestReleaseTimelineRecoversByExactDeploymentID(t *testing.T) {
	const candidate = "33333333-3333-4333-8333-333333333333"
	const predecessor = "22222222-2222-4222-8222-222222222222"
	const productionCheck = "https://github.com/octo/shop/runs/42"
	attempt := strings.Repeat("a", 32)
	checked := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/deployments/"+candidate+"/timeline" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		main.WriteJSONTest(w, api.ReleaseTimeline{DeploymentID: candidate, App: "shop", Phase: api.ReleasePhaseRolledBack,
			Evidence: &api.ReleaseEvidence{
				GitHubProductionCheck: &api.ReleaseGitHubProductionCheck{
					Status: api.ReleaseGitHubCheckFailed, Message: "Production returned HTTP 503.", URL: productionCheck,
					WorkflowDelivery: &api.ReleaseGitHubWorkflowDelivery{Status: "suppressed", EventID: api.GitHubTaskProductionVerified + ":" + candidate},
				},
				CurrentTraffic: &api.ReleaseTrafficSnapshot{ObservedAt: checked.Add(time.Minute), Deployments: []api.ReleaseTrafficDeployment{{DeploymentID: predecessor, TrafficPercent: 100}}},
				Promotion: &api.ReleasePromotionEvidence{AttemptID: attempt, Verification: &api.PromotionServingVerifications{
					Production: &api.PromotionServingVerification{Status: api.PromotionServingFailed, HTTPStatus: 503, ObservedDeploymentID: candidate, CheckedAt: checked},
				}},
				NextAction: &api.ReleaseNextAction{Kind: api.ReleaseActionVerifyPredecessor, Message: "Verify the restored release"},
			}})
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	stdout, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdDeployment([]string{"timeline", candidate}); code != 0 {
		t.Fatalf("timeline exit = %d", code)
	}
	for _, want := range []string{
		"GitHub production verification · failed · Production returned HTTP 503.",
		productionCheck,
		"GitHub Actions event · suppressed · " + api.GitHubTaskProductionVerified + ":" + candidate,
		"Current production traffic: " + predecessor + " (100%)",
		"Candidate production check: failed · HTTP 503 from " + candidate,
		"gregale release traffic verify --app shop --attempt " + attempt + " --predecessor",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("missing %q in %s", want, stdout.String())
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
