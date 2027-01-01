package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/api/canary"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261224150000 — a canary may start with chosen customers.

func audienceSpec(preset string, audience canary.Audience, duration string) *api.CanaryPresetSpec {
	return &api.CanaryPresetSpec{Preset: preset, Audience: &canary.AudienceRequest{Audience: audience, Duration: duration}}
}

func TestDeployWithCanaryAudience(t *testing.T) {
	ctx := context.Background()
	f := newScheduleFixture(t, "aud-app")
	e, store := f.e, *f.e.Store()
	srv := *e.S()
	account := (*e.Acct()).ID
	tenant, _, err := store.CreatePlatformTenant(ctx, account, "acme", "Acme", 10)
	if err != nil {
		t.Fatal(err)
	}
	deploy := func(digest byte, req api.CreateDeploymentRequest) (int, api.Problem, api.DeploymentResponse) {
		t.Helper()
		req.Image = imageRef(digest)
		var dep api.DeploymentResponse
		rec := guardDo(t, e, http.MethodPost, "/v1/apps/aud-app/deployments", req, &dep)
		if rec.Code >= 300 {
			return rec.Code, decodeProblem(t, rec.Body.Bytes()), dep
		}
		return rec.Code, api.Problem{}, dep
	}
	byRef := canary.Audience{Customers: []string{"ref:acme", tenant.ID}}

	if err := srv.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	flag := capabilityFlag(t, "canary-audience")
	srv.SeedPlatformFlag(flag, platformflags.Definition{Enabled: true, Default: false})
	if code, p, _ := deploy('a', api.CreateDeploymentRequest{Canary: audienceSpec("adaptive", byRef, "")}); code < 400 || !strings.Contains(p.Detail, "preview") {
		t.Fatalf("audience with the preview off = %d %+v", code, p)
	}
	srv.SeedPlatformFlag(flag, platformflags.Definition{Enabled: true, Default: true})

	zero := 0
	for name, tc := range map[string]struct {
		req  api.CreateDeploymentRequest
		want string
	}{
		"unknown customer": {api.CreateDeploymentRequest{Canary: audienceSpec("adaptive", canary.Audience{Customers: []string{"ref:nobody"}}, "")}, "ref:nobody"},
		"foreign customer": {api.CreateDeploymentRequest{Canary: audienceSpec("adaptive", canary.Audience{Customers: []string{uuid.NewString()}}, "")}, "not an active platform customer"},
		"unknown plan":     {api.CreateDeploymentRequest{Canary: audienceSpec("adaptive", canary.Audience{Plans: []string{"gold"}}, "")}, "gold"},
		"no project":       {api.CreateDeploymentRequest{Canary: audienceSpec("adaptive", canary.Audience{Cohorts: []string{"beta"}}, "")}, "no project"},
		"nobody":           {api.CreateDeploymentRequest{Canary: audienceSpec("adaptive", canary.Audience{}, "")}, "at least one"},
		"too long":         {api.CreateDeploymentRequest{Canary: audienceSpec("adaptive", byRef, "48h")}, "48h"},
		"no ladder":        {api.CreateDeploymentRequest{Canary: audienceSpec("none", byRef, "")}, "other than none"},
		"traffic percent":  {api.CreateDeploymentRequest{TrafficPercent: &zero, Canary: audienceSpec("adaptive", byRef, "")}, "mutually exclusive"},
		"reserved stage": {api.CreateDeploymentRequest{Canary: &api.CanaryPresetSpec{Preset: "custom", Stages: []canary.CustomStage{
			{Percent: 0, Duration: "1h", Audience: &byRef}, {Percent: 100, Duration: "0s"}}}}, "cannot set audience"},
	} {
		if code, p, _ := deploy('b', tc.req); code < 400 || code >= 500 || !strings.Contains(p.Detail, tc.want) {
			t.Errorf("%s = %d %q, want a refusal that says %q", name, code, p.Detail, tc.want)
		}
	}

	code, p, dep := deploy('c', api.CreateDeploymentRequest{Canary: audienceSpec("adaptive", byRef, "2h")})
	if code != http.StatusAccepted {
		t.Fatalf("deploy = %d %+v", code, p)
	}
	if dep.CanaryAudience == nil || dep.CanaryAudience.Duration != "2h0m0s" || len(dep.CanaryAudience.Customers) != 1 ||
		dep.CanaryAudience.Customers[0] != tenant.ID || dep.CanaryPreset != "custom" || dep.CanaryTotalSteps != 5 || dep.TrafficPercent != 0 {
		t.Fatalf("deployment = %+v audience %+v", dep, dep.CanaryAudience)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	live := f.read(t, dep.ID)
	if live.TrafficPercent != 0 || !live.InCanaryAudienceStage() || !live.CanaryServes() {
		t.Fatalf("live candidate at %d%% (customer stage %v)", live.TrafficPercent, live.InCanaryAudienceStage())
	}
	if serving := f.read(t, f.serving.ID); serving.TrafficPercent != 100 {
		t.Fatalf("serving release at %d%%, want 100%%", serving.TrafficPercent)
	}

	// The person who released it may end the customer stage early.
	var advanced api.CanaryAdvanceResponse
	if rec := guardDo(t, e, http.MethodPost, "/v1/deployments/"+dep.ID+"/canary/advance", api.AdvanceCanaryRequest{ExpectedStep: 0}, &advanced); rec.Code != http.StatusOK {
		t.Fatalf("advance = %d %s", rec.Code, rec.Body)
	}
	if advanced.Deployment.CanaryStep != 1 || advanced.Deployment.TrafficPercent != 1 || advanced.Deployment.CanaryAudience == nil {
		t.Fatalf("after the customer stage = %+v", advanced.Deployment)
	}
}

func TestFirstReleaseRefusesACanaryAudience(t *testing.T) {
	ctx := context.Background()
	f := newScheduleFixture(t, "aud-first")
	store := *f.e.Store()
	if _, _, err := store.CreatePlatformTenant(ctx, (*f.e.Acct()).ID, "acme", "Acme", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateApp(ctx, state.App{AccountID: (*f.e.Acct()).ID, Slug: "aud-new"}); err != nil {
		t.Fatal(err)
	}
	rec := guardDo(t, f.e, http.MethodPost, "/v1/apps/aud-new/deployments", api.CreateDeploymentRequest{Image: imageRef('a'),
		Canary: audienceSpec("adaptive", canary.Audience{Customers: []string{"ref:acme"}}, "")}, nil)
	if p := decodeProblem(t, rec.Body.Bytes()); rec.Code < 400 || !strings.Contains(p.Detail, "first production release") {
		t.Fatalf("first release = %d %s", rec.Code, rec.Body)
	}
}

// A scheduled release waits with its customer stage and starts in it.
func TestScheduledReleaseStartsInItsCustomerStage(t *testing.T) {
	ctx := context.Background()
	f := newScheduleFixture(t, "aud-sched")
	store := *f.e.Store()
	if _, _, err := store.CreatePlatformTenant(ctx, (*f.e.Acct()).ID, "acme", "Acme", 10); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	var dep api.DeploymentResponse
	if rec := guardDo(t, f.e, http.MethodPost, "/v1/apps/aud-sched/deployments", api.CreateDeploymentRequest{Image: imageRef('a'), ReleaseAt: at.Format(time.RFC3339),
		Canary: audienceSpec("adaptive", canary.Audience{Customers: []string{"ref:acme"}}, "")}, &dep); rec.Code != http.StatusAccepted {
		t.Fatalf("scheduled deploy = %d %s", rec.Code, rec.Body)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	(*f.e.S()).StartDueScheduledReleases(ctx, at.Add(time.Second))
	if started := f.read(t, dep.ID); !started.InCanaryAudienceStage() || started.TrafficPercent != 0 {
		raw, _ := json.Marshal(f.schedule(t, dep.ID))
		t.Fatalf("started release: customer stage %v at %d%%, state %s, schedule %s", started.InCanaryAudienceStage(), started.TrafficPercent, started.RolloutState, raw)
	}
}

// An older meterd advances on its timer; apid keeps the customer stage.
func TestWorkerCannotEndACustomerStageWithoutItsRequests(t *testing.T) {
	stage := canary.Stage{Audience: &canary.Audience{Plans: []string{"pro"}}}
	sample := func(n int64) *api.RolloutDecisionSample { return &api.RolloutDecisionSample{Requests: n} }
	for _, tc := range []struct {
		name     string
		stage    canary.Stage
		decision *api.RolloutDecision
		allowed  bool
	}{
		{name: "no decision", stage: stage},
		{name: "probes", stage: stage, decision: &api.RolloutDecision{Rule: api.RolloutRuleAdvanceProbeEvidence, Candidate: sample(50)}},
		{name: "low traffic", stage: stage, decision: &api.RolloutDecision{Rule: api.RolloutRuleAdvanceLowTraffic, Candidate: sample(3)}},
		{name: "too few", stage: stage, decision: &api.RolloutDecision{Rule: api.RolloutRuleAdvanceHealthy, Candidate: sample(19)}},
		{name: "enough", stage: stage, decision: &api.RolloutDecision{Rule: api.RolloutRuleAdvanceHealthy, Candidate: sample(20)}, allowed: true},
		{name: "an ordinary stage", stage: canary.Stage{Percent: 1}, allowed: true},
	} {
		if p := release.AudienceAdvanceProblem(tc.stage, tc.decision); (p == nil) != tc.allowed {
			t.Errorf("%s: problem %v, want allowed %v", tc.name, p, tc.allowed)
		}
	}
}
