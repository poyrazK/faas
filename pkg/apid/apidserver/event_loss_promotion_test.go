package apidserver_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestEventLossCanaryStatus(t *testing.T) {
	for _, tc := range []struct {
		budget     int
		cumulative bool
	}{{0, false}, {1, false}, {0, true}, {1, true}} {
		t.Run(fmt.Sprintf("budget_%d_cumulative_%t", tc.budget, tc.cumulative), func(t *testing.T) {
			budget := tc.budget
			e := apidserver.Setup(t, api.PlanPro)
			store, acct := *e.Store(), *e.Acct()
			ctx := t.Context()
			appID := apidserver.MustSeedApp(t, e, "event-loss-canary")
			app, err := store.AppByID(ctx, appID)
			if err != nil {
				t.Fatal(err)
			}
			filter := `{"data":{"amount":{"$gt":100}}}`
			config := &state.DeploymentEventSubscriptionConfig{MaxApp: 20, MaxAccount: 50,
				Subscriptions: []api.EventSubscriptionSpec{{Source: "billing.*", Type: "invoice.paid", Filter: json.RawMessage(filter)}}}
			stable, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, config), state.Deployment{
				AppID: appID, ImageDigest: "sha256:stable", Kind: state.DeploymentKindImage, Scope: state.DefaultEnvScope,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.MarkDeploymentLive(ctx, stable.ID); err != nil {
				t.Fatal(err)
			}
			mode := "  lookback: 15m"
			if tc.cumulative {
				mode = "  mode: cumulative\n  min_events: 3\n  limit: 2"
				if budget == 0 {
					mode += "\n  hold_timeout: 250ms"
				}
			}
			manifest, err := gregalemanifest.ParseBytes(fmt.Appendf(nil, `event_loss_policy:
%s
  max_event_loss: %d
event_triggers:
  - source: billing.*
    type: invoice.paid
    filter: '{"data":{"amount":{"$gt":200}}}'
`, mode, budget))
			if err != nil {
				t.Fatal(err)
			}
			if err := manifest.Validate(); err != nil {
				t.Fatal(err)
			}
			rollout := state.Deployment{AppID: appID, ImageDigest: "sha256:candidate", Kind: state.DeploymentKindImage, Scope: state.DefaultEnvScope,
				CanaryPreset: "balanced", CanaryTotalSteps: 4, RolloutState: "pending", TrafficPercent: 1,
			}
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/deployments", nil)
			if _, problem := (*e.S()).StageSourceDeploymentManifest(req, acct, app, manifest, rollout, false); problem == nil || problem.Status != http.StatusUnprocessableEntity {
				t.Fatalf("staging with --no-triggers = %+v", problem)
			}
			staged, problem := (*e.S()).StageSourceDeploymentManifest(req, acct, app, manifest, rollout, true)
			intent := apidserver.SourceRefManifestEventIntent(staged)
			if problem != nil || intent == nil || intent.EventLossPolicy == nil || intent.EventLossPolicy.MaxEventLoss != budget {
				t.Fatalf("staged intent = %+v, problem = %+v", intent, problem)
			}
			candidate, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, intent), rollout)
			if err != nil {
				t.Fatal(err)
			}
			if tc.cumulative {
				accepted := e.Do(t, http.MethodPost, "/v1/events:publish", api.PublishEventRequest{
					ID: "invoice-before-canary", Source: "billing.us", Type: "invoice.paid", Data: json.RawMessage(`{"amount":175}`),
				}, nil)
				if accepted.Code != http.StatusAccepted {
					t.Fatalf("publish before canary: %d %s", accepted.Code, accepted.Body)
				}
			}
			if err := store.MarkDeploymentLive(ctx, candidate.ID); err != nil {
				t.Fatal(err)
			}
			for _, amount := range []int{50, 150, 250} {
				accepted := e.Do(t, http.MethodPost, "/v1/events:publish", api.PublishEventRequest{
					ID: fmt.Sprintf("invoice-%d", amount), Source: "billing.us", Type: "invoice.paid",
					Data: fmt.Appendf(nil, `{"amount":%d}`, amount),
				}, nil)
				if accepted.Code != http.StatusAccepted {
					t.Fatalf("publish %d %s", accepted.Code, accepted.Body)
				}
			}
			path := "/v1/deployments/" + candidate.ID
			if tc.cumulative {
				if err := store.SampleCanaryEventLoss(ctx, candidate.ID); err != nil {
					t.Fatal(err)
				}
				progress := readStatus(t, e, path+"/status").EventLossPromotion
				if progress == nil || progress.MinEvents != 3 || progress.History.ExaminedCount != 2 || !progress.History.Truncated {
					t.Fatalf("release status while collecting: %+v", progress)
				}
			}
			for step := range 2 {
				rec := e.Do(t, http.MethodPost, path+"/canary/advance", api.AdvanceCanaryRequest{ExpectedStep: step}, nil)
				if rec.Code != http.StatusOK {
					t.Fatalf("advance step %d: %d %s", step, rec.Code, rec.Body)
				}
			}
			before, err := store.DeploymentByID(ctx, candidate.ID)
			if err != nil || before.CanaryStep != 2 {
				t.Fatalf("before final step: %+v, %v", before, err)
			}
			if err := store.SetDeploymentCanaryState(ctx, candidate.ID, "balanced", 2, 4, time.Now().Add(-24*time.Hour), "rolling_out"); err != nil {
				t.Fatal(err)
			}
			f := decisionFixture{e: e, app: app, prior: stable, canary: candidate}
			mux := http.NewServeMux()
			const canaryToken, actionToken = "canary-service-secret-0000000000000001", "action-service-secret-0000000000000001"
			if err := (*e.S()).MountInternalSafeDeploy(mux, "127.0.0.1:9101", canaryToken, actionToken); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(mux)
			defer server.Close()
			if err := store.StampSafeReleaseWorkerLease(ctx, time.Minute); err != nil {
				t.Fatal(err)
			}
			client := api.NewInternalSafeDeployClient(server.URL, canaryToken, actionToken)
			advanced, err := client.AdvanceCanary(ctx, candidate.ID, 2)
			observed := f.get(t)
			status := readStatus(t, e, path+"/status")
			report := status.EventLossPromotion
			if budget == 0 {
				var p *api.APIError
				if !errors.As(err, &p) || p.Problem.Status != http.StatusConflict || p.Problem.Code != api.CodeEventLossBudgetExceeded ||
					p.Problem.EventLossPromotion == nil || observed.TrafficPercent != before.TrafficPercent ||
					observed.RolloutHold == nil || observed.RolloutHold.Rule != api.RolloutRuleHoldEventLoss {
					t.Fatalf("blocked advance = %+v, err=%v, hold=%+v, traffic=%d", advanced, err, observed.RolloutHold, observed.TrafficPercent)
				}
				returned := e.Do(t, http.MethodPost, path+"/canary/advance", api.AdvanceCanaryRequest{ExpectedStep: 2}, nil)
				if returned.Code != http.StatusConflict {
					t.Fatalf("manual advance = %d %s", returned.Code, returned.Body)
				}
			} else if err != nil || advanced.Deployment.TrafficPercent != 100 || observed.RolloutHold != nil {
				t.Fatalf("allowed advance = %+v, err=%v, hold=%+v", advanced, err, observed.RolloutHold)
			}
			if report == nil || report.Gate.MaxEventLoss != budget || report.Gate.LostEventCount != 1 ||
				report.History.ExaminedCount != 3 ||
				report.History.LossReasons["content_filter_mismatch"] != 1 || len(report.History.Examples) != 1 ||
				report.History.Examples[0].ReceiptURL != api.EventReceiptURL("billing.us", "invoice-150") {
				t.Fatalf("release status report = %+v", report)
			}
			if tc.cumulative && budget == 0 {
				if report.Hold == nil || report.Hold.PredecessorDeploymentID != stable.ID {
					t.Fatalf("hold deadline missing from status: %+v", report)
				}
				request := httptest.NewRequestWithContext(ctx, http.MethodPost,
					"/v1/internal/safe-deploy/deployments/"+candidate.ID+"/canary/event-loss/recover", strings.NewReader(`{"expected_step":2}`))
				request.RemoteAddr = "127.0.0.1:12345"
				request.Header.Set("Authorization", "Bearer "+canaryToken)
				denied := httptest.NewRecorder()
				mux.ServeHTTP(denied, request)
				if denied.Code != http.StatusUnauthorized {
					t.Fatalf("wrong token deadline recovery = %d %s", denied.Code, denied.Body)
				}
				timer := time.NewTimer(time.Until(report.Hold.DeadlineAt) + 10*time.Millisecond)
				defer timer.Stop()
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-timer.C:
				}
				result, err := client.RecoverCanaryEventLoss(ctx, candidate.ID, 2)
				if err != nil || !result.Aborted || result.AuditID == "" {
					t.Fatalf("deadline recovery = %+v, %v", result, err)
				}
				if status := readStatus(t, e, path+"/status"); status.EventLossPromotion == nil || status.EventLossPromotion.Hold == nil {
					t.Fatalf("rollback report missing from release status: %+v", status)
				}
				var timeline api.ReleaseTimeline
				rec := guardDo(t, e, http.MethodGet, path+"/timeline", nil, &timeline)
				if rec.Code != http.StatusOK {
					t.Fatalf("timeline %d %s", rec.Code, rec.Body.String())
				}
				entry, ok := timelineEvent(timeline, api.ReleaseEventRolledBack)
				if !ok || entry.Decision == nil || entry.Decision.Rule != api.RolloutRuleAbortEventLossTimeout ||
					!strings.Contains(entry.Summary, "Event loss hold deadline reached") ||
					entry.Decision.EventLossPromotion == nil || len(entry.Decision.EventLossPromotion.History.Examples) != 1 ||
					entry.Decision.EventLossPromotion.History.Examples[0].ReceiptURL != api.EventReceiptURL("billing.us", "invoice-150") {
					t.Fatalf("rollback evidence missing from timeline: %+v", entry)
				}
			}
		})
	}
}

func TestEventLossPromotionAPIRecordsCutoverCheck(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.MustSeedApp(t, e, "event-loss-promotion")
	store := *e.Store()
	stage := func(filter string, traffic int) state.Deployment {
		t.Helper()
		config := &state.DeploymentEventSubscriptionConfig{MaxApp: 20, MaxAccount: 50, Subscriptions: []api.EventSubscriptionSpec{{
			Source: "billing.*", Type: "invoice.paid", Filter: json.RawMessage(filter),
		}}}
		d, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(t.Context(), config), state.Deployment{
			AppID: app, Kind: state.DeploymentKindImage, Status: state.DeployPending, TrafficPercent: traffic, TrafficPercentExplicit: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateDeploymentStatus(t.Context(), d.ID, state.DeployLive, ""); err != nil {
			t.Fatal(err)
		}
		return d
	}
	serving := stage(`{"data":{"amount":{"$gt":100}}}`, 100)
	candidate := stage(`{"data":{"amount":{"$gt":200}}}`, 0)
	from := time.Now().Add(-time.Minute)
	accepted := e.Do(t, http.MethodPost, "/v1/events:publish", api.PublishEventRequest{
		ID: "invoice-150", Source: "billing.us", Type: "invoice.paid", Data: json.RawMessage(`{"amount":150}`),
	}, nil)
	if accepted.Code != http.StatusAccepted {
		t.Fatalf("publish %d %s", accepted.Code, accepted.Body)
	}
	policy := &api.EventLossPromotionPolicy{From: from, Until: time.Now().Add(time.Minute)}
	req := api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &serving.ID, EventLossPolicy: policy}
	path := "/v1/deployments/" + candidate.ID + "/traffic"
	blocked := e.Do(t, http.MethodPatch, path, req, nil)
	var problem api.Problem
	if err := json.Unmarshal(blocked.Body.Bytes(), &problem); err != nil || blocked.Code != http.StatusConflict || problem.Code != "event_loss_budget_exceeded" || problem.EventLossPromotion == nil {
		t.Fatalf("blocked %d %s, %v", blocked.Code, blocked.Body, err)
	}
	evidence := problem.EventLossPromotion
	if evidence.DeploymentID != candidate.ID || evidence.Gate.LostEventCount != 1 || evidence.History.LossReasons["content_filter_mismatch"] != 1 || len(evidence.History.Examples) != 1 {
		t.Fatalf("invalid blocked evidence: %+v", evidence)
	}
	link, err := url.Parse(evidence.History.Examples[0].ReceiptURL)
	if err != nil || link.Path != "/v1/events/receipt" || link.Query().Get("id") != "invoice-150" {
		t.Fatalf("receipt URL = %v, %v", link, err)
	}
	if d, err := store.DeploymentByID(t.Context(), candidate.ID); err != nil || d.TrafficPercent != 0 {
		t.Fatalf("blocked deployment reached %d%%, %v", d.TrafficPercent, err)
	}
	policy.MaxEventLoss = 1
	promoted := e.Do(t, http.MethodPatch, path, req, nil)
	var updated api.DeploymentResponse
	if err := json.Unmarshal(promoted.Body.Bytes(), &updated); err != nil || promoted.Code != http.StatusOK || updated.TrafficPercent != 100 ||
		updated.EventLossPromotion == nil || updated.EventLossPromotion.Gate.Status != "passed" || updated.EventLossPromotion.ProposedSHA256 != evidence.ProposedSHA256 {
		t.Fatalf("promotion %d %s, %v", promoted.Code, promoted.Body, err)
	}
	rows, err := store.ListEvents(t.Context(), (*e.Acct()).ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	statuses := map[string]bool{}
	for _, row := range rows {
		if row.Kind != "deployment.event_loss_gate_checked" {
			continue
		}
		var audit struct {
			Report api.EventLossPromotionReport `json:"event_loss_promotion"`
		}
		if err := json.Unmarshal(row.Data, &audit); err != nil || audit.Report.DeploymentID != candidate.ID {
			t.Fatalf("invalid audit row: %s, %v", row.Data, err)
		}
		statuses[audit.Report.Gate.Status] = true
	}
	if !statuses["failed"] || !statuses["passed"] {
		t.Fatalf("missing gate audit results: %v", statuses)
	}
}
