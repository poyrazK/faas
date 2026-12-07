package state_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDeploymentPlatformEventsMem(t *testing.T) {
	deploymentPlatformEvents(t, state.NewMemStore(), context.Background())
}

func TestDeploymentPlatformEventsPG(t *testing.T) {
	s, ctx := pgStore(t)
	deploymentPlatformEvents(t, s, ctx)
}

// drainPlatformEvents claims every due published event and returns their
// envelopes in claim order.
func drainPlatformEvents(t *testing.T, st state.Store) []events.Envelope {
	t.Helper()
	works := st.(state.PublishedEventWorkStore)
	var out []events.Envelope
	for {
		work, err := works.ClaimDuePublishedEvent(t.Context(), time.Now().Add(24*time.Hour))
		if errors.Is(err, state.ErrNotFound) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		var envelope events.Envelope
		if err = json.Unmarshal(work.Payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if err = envelope.Validate(); err != nil {
			t.Fatalf("invalid platform envelope %s: %v", work.Payload, err)
		}
		if err = works.FinishPublishedEvent(t.Context(), work.ID, work.ClaimToken, nil); err != nil {
			t.Fatal(err)
		}
		out = append(out, envelope)
	}
}

// ADR-20261207230000 slice 1: deployments publish gregale.deployments events
// in the transaction of the change, kept only when something receives them.
func deploymentPlatformEvents(t *testing.T, st state.Store, ctx context.Context) {
	acct, err := st.CreateAccount(ctx, "platform-events@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "platform-events", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}

	// Nobody subscribed: the transition publishes nothing that is kept.
	unreceived, err := st.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:unreceived", Scope: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.MarkDeploymentLive(ctx, unreceived.ID); err != nil {
		t.Fatal(err)
	}
	if got := drainPlatformEvents(t, st); len(got) != 0 {
		t.Fatalf("unreceived platform events were kept: %+v", got)
	}

	subs := st.(state.EventSubscriptionStore)
	if _, _, err = subs.UpsertEventSubscription(ctx, acct.ID, app.ID, api.DeploymentEventSource, "deployment.*", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = subs.UpsertEventSubscription(ctx, acct.ID, app.ID, api.DeploymentEventSource, "rollout.*", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}

	live, err := st.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:live", Scope: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.MarkDeploymentLive(ctx, live.ID); err != nil {
		t.Fatal(err)
	}
	failed, err := st.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:failed", Scope: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.UpdateDeploymentStatus(ctx, failed.ID, state.DeployFailed, "boom: secret detail"); err != nil {
		t.Fatal(err)
	}

	got := drainPlatformEvents(t, st)
	byType := map[string]events.Envelope{}
	for _, envelope := range got {
		if envelope.Source != api.DeploymentEventSource || envelope.AccountID != acct.ID {
			t.Fatalf("wrong platform event: %+v", envelope)
		}
		if envelope.Producer != "app:"+app.ID || envelope.EnvironmentID != "" {
			t.Fatalf("production deployment event must carry the app producer and no environment: %+v", envelope)
		}
		byType[envelope.Type] = envelope
	}
	if len(got) != 2 {
		t.Fatalf("events = %d (%v), want deployment.live and deployment.failed", len(got), byType)
	}
	var data api.DeploymentPlatformEvent
	if err = json.Unmarshal(byType[api.DeploymentEventLive].Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.AppID != app.ID || data.DeploymentID != live.ID || data.Status != "live" || data.Environment != "production" {
		t.Fatalf("live data = %+v", data)
	}
	raw := string(byType[api.DeploymentEventFailed].Data)
	if err = json.Unmarshal(byType[api.DeploymentEventFailed].Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.DeploymentID != failed.ID || data.Status != "failed" {
		t.Fatalf("failed data = %s", raw)
	}
	// IDs and small facts only (ADR-20261207230000 §4): no free text.
	for _, private := range []string{"secret detail", "boom"} {
		if strings.Contains(raw, private) {
			t.Fatalf("failed event carries free text: %s", raw)
		}
	}

	// A rollout that completes publishes rollout.completed.
	now := time.Now().UTC()
	if _, err = st.SafedeployStampRollout(ctx, live.ID, "pending", &now, nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = st.SafedeployStampRollout(ctx, live.ID, "complete", &now, &now, nil, ""); err != nil {
		t.Fatal(err)
	}
	got = drainPlatformEvents(t, st)
	if len(got) != 1 || got[0].Type != api.DeploymentEventRolloutCompleted {
		t.Fatalf("rollout events = %+v, want one rollout.completed", got)
	}
	if err = json.Unmarshal(got[0].Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.DeploymentID != live.ID || data.RolloutState != "complete" || data.TrafficPercent == nil {
		t.Fatalf("rollout data = %s", got[0].Data)
	}
}
