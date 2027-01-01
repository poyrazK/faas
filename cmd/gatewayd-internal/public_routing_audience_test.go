// adr: 20261224150000
package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api/canary"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

// The committed view and the exact read name the same customer stage, and
// drop it when the rollout ends.
func TestPublicRoutingAudiencePostgresViewMatchesExactRead(t *testing.T) {
	f := newPublicRoutingPGFixture(t)
	app := gateway.App{ID: f.app.ID, AccountID: f.app.AccountID, ProjectID: f.project.ID}
	inputs := gateway.PublicRoutingInputs{Valid: true, Scope: "production"}
	serving := f.deployment(t, "production", "sha256:serving")
	adaptive, _ := canary.LookupPreset("adaptive")
	stages, err := json.Marshal(canary.WithAudience(adaptive, canary.Audience{Customers: []string{"acme"}, Cohorts: []string{"beta"}}, time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := f.store.CreateDeployment(t.Context(), state.Deployment{AppID: f.app.ID, Kind: state.DeploymentKindImage, Scope: "production",
		ImageDigest: "sha256:candidate", Status: state.DeployPending, TrafficPercent: 0, TrafficPercentExplicit: true,
		CanaryPreset: "custom", CanaryStages: stages, CanaryTotalSteps: len(adaptive.Stages) + 1, RolloutState: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.MarkDeploymentLive(t.Context(), candidate.ID); err != nil {
		t.Fatal(err)
	}
	live, err := f.store.DeploymentByID(t.Context(), candidate.ID)
	if err != nil || live.TrafficPercent != 0 || !live.InCanaryAudienceStage() {
		t.Fatalf("candidate at %d%%, customer stage %v, err %v", live.TrafficPercent, live.InCanaryAudienceStage(), err)
	}

	snapshot := assertViewMatchesExact(t, f, app, inputs)
	if len(snapshot.Audiences) != 1 || snapshot.Audiences[0].DeploymentID != candidate.ID ||
		snapshot.Audiences[0].Audience.Customers[0] != "acme" || snapshot.Audiences[0].Audience.Cohorts[0] != "beta" {
		t.Fatalf("audiences = %+v", snapshot.Audiences)
	}
	if len(snapshot.Weights) != 1 || snapshot.Weights[0].ID != serving.ID {
		t.Fatalf("general roster = %+v, want only the serving release", snapshot.Weights)
	}

	// Host resolution reads the candidate's ingress and quarantine too.
	router := pgRouter{store: f.store, appsSuffix: ".apps.gregale.dev", tenantSurfacesEnabled: func() bool { return false }}
	host := f.app.Slug + router.appsSuffix
	f.ingress(t, candidate.ID, 8081)
	if _, _, err := router.ResolveHost(t.Context(), host); err == nil || !strings.Contains(err.Error(), "primary companion ingress") {
		t.Fatalf("a candidate-only auth proxy did not fail closed: %v", err)
	}
	f.ingress(t, serving.ID, 8081)
	if resolved, found, err := router.ResolveHost(t.Context(), host); err != nil || !found || resolved.PrimaryIngressPort != 8081 {
		t.Fatalf("matching ingress: found=%v port=%d err=%v", found, resolved.PrimaryIngressPort, err)
	}

	// The chosen customers stay on the candidate through the percentages.
	if _, err := f.pool.Exec(t.Context(), `UPDATE deployments SET canary_step = 2, traffic_percent = 10 WHERE id = $1`, candidate.ID); err != nil {
		t.Fatal(err)
	}
	if snapshot := assertViewMatchesExact(t, f, app, inputs); len(snapshot.Audiences) != 1 {
		t.Fatalf("audiences in a later stage = %+v", snapshot.Audiences)
	}
	for _, ended := range []string{"complete", "aborted"} {
		if _, err := f.pool.Exec(t.Context(), `UPDATE deployments SET rollout_state = $2 WHERE id = $1`, candidate.ID, ended); err != nil {
			t.Fatal(err)
		}
		if snapshot := assertViewMatchesExact(t, f, app, inputs); len(snapshot.Audiences) != 0 {
			t.Fatalf("%s rollout kept its audience: %+v", ended, snapshot.Audiences)
		}
	}
}
