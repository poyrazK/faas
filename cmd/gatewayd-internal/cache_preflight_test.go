package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentcheck"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

type preflightTestInspector func(context.Context, gateway.App, gateway.Target, string, string, string) api.DeploymentCachePreflightRoute

func (f preflightTestInspector) InspectCandidateCacheRoute(ctx context.Context, app gateway.App, target gateway.Target, host, path, rule string) api.DeploymentCachePreflightRoute {
	return f(ctx, app, target, host, path, rule)
}

func TestDeploymentCachePreflightNeverWakesOrFallsBack(t *testing.T) {
	for _, test := range []string{"parked", "running", "wrong target", "live traffic", "running canary", "stale canary step", "canary start", "canary prepare"} {
		t.Run(test, func(t *testing.T) {
			ctx := t.Context()
			store := state.NewMemStore()
			app := seedApp(t, store, "cache-preflight", api.PlanPro)
			weight := 0
			if test == "live traffic" {
				weight = 100
			}
			canary := strings.Contains(test, "canary")
			candidate := state.Deployment{AppID: app.ID, Scope: "default", Status: state.DeployLive,
				TrafficPercent: weight, TrafficPercentExplicit: true}
			if canary {
				candidate.TrafficPercent, candidate.CanaryTotalSteps, candidate.RolloutState = 10, 3, "rolling_out"
			}
			dep, err := store.CreateDeployment(ctx, candidate)
			if err != nil {
				t.Fatal(err)
			}
			instance, err := store.CreateInstance(ctx, app.ID, dep.ID, string(state.StateRunning), 128, "probe-node", uuid.NewString())
			if err != nil {
				t.Fatal(err)
			}
			target := gateway.Target{AppID: app.ID, DeploymentID: dep.ID, InstanceID: instance.ID, NodeID: instance.NodeID, WakeID: instance.WakeID}
			picker := &responseCheckPicker{ready: test != "parked", target: target}
			if test == "wrong target" {
				picker.target.DeploymentID = uuid.NewString()
			}
			checker := deploymentResponseChecker{store: store, picker: picker, ensure: func(context.Context, gateway.App, string) error {
				t.Fatal("checking tried to wake the app")
				return nil
			}}
			request := deploymentcheck.CachePreflightTarget{AppID: app.ID, Host: "shop.example.test",
				Routes: []deploymentcheck.CachePreflightRoute{{Path: "/api/pricing", RuleID: uuid.NewString()}, {Path: "/api/plans", RuleID: uuid.NewString()}}}
			suffix := ""
			if canary {
				step := 0
				if test == "stale canary step" {
					step = 1
				}
				request.CanaryStep, request.PlanVersion = &step, time.Now().UTC().Format(time.RFC3339Nano)
				checker.store = &cachePreflightStartStore{Store: store, plan: api.CacheDeployPlan{Enabled: true, Version: request.PlanVersion}}
			}
			if test == "canary start" {
				suffix = "/start"
			} else if test == "canary prepare" {
				suffix = "/prepare"
			}
			data, _ := json.Marshal(request)
			r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/internal/apps/"+app.Slug+"/cache-preflight"+suffix+"?deployment_id="+dep.ID, bytes.NewReader(data))
			w := httptest.NewRecorder()
			calls := 0
			checker.CachePreflight(w, r, preflightTestInspector(func(_ context.Context, gotApp gateway.App, gotTarget gateway.Target, host, path, rule string) api.DeploymentCachePreflightRoute {
				if (test != "running" && test != "running canary") || gotTarget != target || gotApp.ID != app.ID || host != request.Host || path != request.Routes[calls].Path || rule != request.Routes[calls].RuleID {
					t.Fatalf("unexpected probe on %s: %s %s %+v", test, host, path, gotTarget)
				}
				calls++
				return api.DeploymentCachePreflightRoute{Path: path, Result: api.CachePreflightEligible, HTTPStatus: 200}
			}))
			if suffix != "" {
				if w.Code != http.StatusBadRequest || calls != 0 {
					t.Fatalf("advisory canary reached %s: %d %s", suffix, w.Code, w.Body)
				}
				return
			}
			if test == "wrong target" || test == "live traffic" || test == "stale canary step" {
				if w.Code != http.StatusConflict || calls != 0 {
					t.Fatalf("wrong target reached the app: %d %s", w.Code, w.Body)
				}
				return
			}
			var result deploymentcheck.CachePreflightEvidence
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || !result.Matches(request, dep.ID) {
				t.Fatalf("invalid evidence: %d %s", w.Code, w.Body)
			}
			if test == "parked" && (result.Routes[0].Result != api.CachePreflightWaiting || calls != 0) ||
				(test == "running" || test == "running canary") && (result.Routes[0].Result != api.CachePreflightEligible || calls != 2) {
				t.Fatalf("evidence=%+v calls=%d", result, calls)
			}
		})
	}
}

type cachePreflightStartStore struct {
	state.Store     // teststorecheck:allow implements the optional cache plan and candidate methods used by the checker
	plan            api.CacheDeployPlan
	scheduleAllowed bool
}

func (s *cachePreflightStartStore) GetCacheDeployPlan(context.Context, string) (api.CacheDeployPlan, error) {
	return s.plan, nil
}

func (s *cachePreflightStartStore) ValidateScheduledCacheCandidateStart(context.Context, string, string, string, string, string) (bool, error) {
	return s.scheduleAllowed, nil
}

func TestDeploymentCacheCandidateExplicitStart(t *testing.T) {
	for _, tc := range []struct {
		name            string
		ready           bool
		status          int
		code            string
		starts          int
		scheduled       bool
		scheduleAllowed bool
		outcome         string
	}{
		{name: "cold", status: 204, starts: 1},
		{name: "already ready", ready: true, status: 204},
		{name: "scheduled cold", status: 204, starts: 1, scheduled: true, scheduleAllowed: true, outcome: api.ScheduledCacheCandidateStarted},
		{name: "scheduled already ready", ready: true, status: 204, scheduled: true, scheduleAllowed: true, outcome: api.ScheduledCacheCandidateAlreadyRunning},
		{name: "cancelled schedule", status: 409, scheduled: true},
		{name: "stale plan", status: 409, code: api.CodeCachePreflightPlanChanged},
		{name: "plan changed while starting", status: 409, code: api.CodeCachePreflightPlanChanged, starts: 1},
		{name: "capacity", status: 503, code: api.CodeCacheCandidateStartCapacity, starts: 1},
		{name: "timeout", status: 504, code: api.CodeCacheCandidateStartTimeout, starts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			mem := state.NewMemStore()
			app := seedApp(t, mem, "cache-candidate", api.PlanPro)
			dep, err := mem.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "default", Status: state.DeployLive, TrafficPercentExplicit: true})
			if err != nil {
				t.Fatal(err)
			}
			instance, err := mem.CreateInstance(ctx, app.ID, dep.ID, string(state.StateRunning), 128, "probe-node", uuid.NewString())
			if err != nil {
				t.Fatal(err)
			}
			const version = "2026-11-27T08:00:00Z"
			store := &cachePreflightStartStore{Store: mem, plan: api.CacheDeployPlan{Enabled: true, Version: version}, scheduleAllowed: tc.scheduleAllowed}
			if tc.name == "stale plan" {
				store.plan.Version = "2026-11-27T08:00:01Z"
			}
			picker := &responseCheckPicker{ready: tc.ready, target: gateway.Target{AppID: app.ID, DeploymentID: dep.ID, InstanceID: instance.ID, NodeID: instance.NodeID, WakeID: instance.WakeID}}
			starts := 0
			checker := deploymentResponseChecker{store: store, picker: picker, ensure: func(_ context.Context, selected gateway.App, id string) error {
				starts++
				if selected.ID != app.ID || id != dep.ID || selected.Scope != "default" {
					t.Fatalf("start selected a different release: %s %s %s", selected.ID, id, selected.Scope)
				}
				switch tc.name {
				case "timeout":
					return context.DeadlineExceeded
				case "capacity":
					return api.ErrCapacity("private scheduler detail")
				case "plan changed while starting":
					store.plan.Version = "2026-11-27T08:00:01Z"
				}
				picker.ready = true
				return nil
			}}
			input := deploymentcheck.CachePreflightTarget{
				AppID: app.ID, Host: "candidate.example.test", PlanVersion: version,
				Routes: []deploymentcheck.CachePreflightRoute{{RuleID: uuid.NewString(), Path: "/api/pricing"}},
			}
			if tc.scheduled {
				input.ScheduleID, input.AttemptID = uuid.NewString(), uuid.NewString()
			}
			data, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			start := func() *httptest.ResponseRecorder {
				t.Helper()
				req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/internal/apps/"+app.Slug+"/cache-preflight/start?deployment_id="+dep.ID, bytes.NewReader(data))
				w := httptest.NewRecorder()
				checker.CachePreflight(w, req, nil)
				return w
			}
			w := start()
			if w.Code != tc.status || starts != tc.starts {
				t.Fatalf("start=%d starts=%d body=%s", w.Code, starts, w.Body)
			}
			if tc.code != "" {
				var problem api.Problem
				if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil || problem.Code != tc.code || strings.Contains(w.Body.String(), "private scheduler detail") {
					t.Fatalf("invalid start failure: %s, %v", w.Body, err)
				}
				return
			}
			if got := w.Header().Get(deploymentcheck.CacheCandidateStartHeader); got != tc.outcome {
				t.Fatalf("candidate start outcome = %q, want %q", got, tc.outcome)
			}
			if tc.status != http.StatusNoContent {
				return
			}
			if w := start(); w.Code != http.StatusNoContent || starts != tc.starts {
				t.Fatalf("repeated start=%d starts=%d body=%s", w.Code, starts, w.Body)
			}
		})
	}
}

func TestCandidateCachePreflightFindsAppWideCacheRules(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	app := seedApp(t, store, "cache-preflight", api.PlanPro)
	const host, path = "shop.example.test", "/api/pricing"
	rule, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{
		AccountID: app.AccountID, AppID: app.ID, Enabled: true, MatchHost: api.EdgeRuleAppHosts,
		MatchPath: path, Kind: state.EdgeRuleKindCache,
		Action: state.EdgeRuleAction{Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "default",
		Status: state.DeployLive, TrafficPercentExplicit: true})
	if err != nil {
		t.Fatal(err)
	}
	instance, err := store.CreateInstance(ctx, app.ID, dep.ID, string(state.StateRunning), 128, "probe-node", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	target := gateway.Target{AppID: app.ID, DeploymentID: dep.ID, InstanceID: instance.ID, NodeID: instance.NodeID, WakeID: instance.WakeID}
	matcher := newGatewaydEdgeRules(store, testLogger(), nil, nil)
	scoped := gateway.WithEdgeRuleScope(ctx, gateway.App{ID: app.ID, AccountID: app.AccountID})
	if resolved := matcher.MatchCache(scoped, host, path, http.MethodGet); resolved == nil || resolved.ID != rule.ID {
		t.Fatalf("public gateway failed to resolve app-wide rule: %+v", resolved)
	}
	h := (&gateway.Handler{}).WithEdgeRules(matcher, nil, nil).WithForwarding(func(gateway.Target) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("pricing"))
		})
	})
	checker := deploymentResponseChecker{store: store, picker: &responseCheckPicker{ready: true, target: target}}
	input := deploymentcheck.CachePreflightTarget{AppID: app.ID, Host: host,
		Routes: []deploymentcheck.CachePreflightRoute{{Path: path, RuleID: rule.ID}}}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/v1/internal/apps/"+app.Slug+"/cache-preflight?deployment_id="+dep.ID, bytes.NewReader(body))
	checker.CachePreflight(w, r, h)
	var result deploymentcheck.CachePreflightEvidence
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil ||
		len(result.Routes) != 1 || result.Routes[0].Result != api.CachePreflightEligible {
		t.Fatalf("app-wide cache rule preflight should be eligible: HTTP %d %s", w.Code, w.Body)
	}
}
