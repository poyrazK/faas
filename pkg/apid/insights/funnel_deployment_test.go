package insights_test

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261225220000 §2: entrants from a canary's shared-traffic period count
// on neither side.
func TestFunnelDeploymentLeavesOutTheCanary(t *testing.T) {
	f := newFixture(t)
	const day = 24 * time.Hour
	at := f.now.Add(-2 * day)
	canary := at.Add(-6 * time.Hour)
	event := func(id, name string, when time.Time) state.FlagConversionEvent {
		return f.ev(id, name, f.now.Sub(when), nil)
	}
	before, during, after := f.customer(t, "before"), f.customer(t, "during"), f.customer(t, "after")
	f.track(t,
		event(before, "start", canary.Add(-3*time.Hour)), event(before, "complete", canary.Add(-150*time.Minute)),
		event(during, "start", at.Add(-2*time.Hour)), event(during, "complete", at.Add(-time.Hour)),
		event(after, "start", at.Add(time.Hour)),
	)
	req := api.InsightFunnelPeriodRequest{RangeDays: 7, Funnel: api.InsightFunnelRequest{Window: "1h",
		Steps: []api.InsightStepRequest{{Event: "start"}, {Event: "complete"}}}}
	change := api.DeploymentTrafficChange{ID: "change", App: "web", StartedAt: at, RolloutStartedAt: &canary}
	out, err := insights.CompareFunnelDeployment(f.ctx, f.store, f.scope.EnvironmentID, change, req, 30, f.now)
	if err != nil {
		t.Fatal(err)
	}
	pair := out.Comparison
	if !pair.Previous.Until.Equal(canary.Add(-time.Hour)) || !pair.Previous.From.Equal(canary.Add(-time.Hour-day)) ||
		!pair.Current.From.Equal(at) || !pair.Current.Until.Equal(at.Add(day)) || !out.ObservationUntil.Equal(at.Add(day+time.Hour)) {
		t.Fatalf("periods: before %s to %s, after %s to %s", pair.Previous.From, pair.Previous.Until, pair.Current.From, pair.Current.Until)
	}
	if pair.Previous.Steps[0].Units != 1 || pair.Previous.Steps[1].Units != 1 || pair.Current.Steps[0].Units != 1 || pair.Current.Steps[1].Units != 0 {
		t.Fatalf("before %+v, after %+v", pair.Previous.Steps, pair.Current.Steps)
	}
	change.RolloutStartedAt = nil
	out, err = insights.CompareFunnelDeployment(f.ctx, f.store, f.scope.EnvironmentID, change, req, 30, f.now)
	if err != nil || out.Comparison.Previous.Steps[0].Units != 2 {
		t.Fatalf("without a canary: %+v, %v", out.Comparison.Previous.Steps, err)
	}
	var pending *insights.FunnelReleaseNotReady
	if _, err = insights.CompareFunnelDeployment(f.ctx, f.store, f.scope.EnvironmentID, change, req, 30, at.Add(day)); !errors.As(err, &pending) ||
		!pending.ReadyAt.Equal(at.Add(day+time.Hour)) {
		t.Fatalf("too early = %v", err)
	}
}

func TestFunnelDeploymentCaptureIsNotAReleaseCapture(t *testing.T) {
	key := []byte("key")
	capture := insights.FunnelDeploymentCapture{}
	capture.Change.ID = "id"
	token, err := insights.SignFunnelDeploymentCapture(key, "env", "report", capture)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := insights.VerifyFunnelDeploymentCapture(key, "env", "report", "id", token); !ok || got.Change.ID != "id" {
		t.Fatalf("own token refused: %+v", got)
	}
	if _, ok := insights.VerifyFunnelDeploymentCapture(key, "env", "report", "other", token); ok {
		t.Fatal("token accepted for another deploy")
	}
	if _, ok := insights.VerifyFunnelReleaseCapture(key, insights.FunnelReleaseCaptureScope{EnvironmentID: "env", ReportID: "report", ActivationID: "id"}, token); ok {
		t.Fatal("deploy capture accepted as a release capture")
	}
}
