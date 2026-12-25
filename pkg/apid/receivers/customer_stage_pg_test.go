//go:build !no_pg

// adr: 20261224150000 — a Free app keeps the rows of its customer stage.

package receivers

import (
	"testing"
	"time"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestRequestTelemetryKeepsACustomerStageOnFree(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "customer-stage@example.test", api.PlanFree)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "customer-stage"})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:stage"})
	if err != nil {
		t.Fatal(err)
	}
	receiver := NewRequestTelemetryReceiver(store, nil, nil, true)
	now := time.Now()
	receiver.customerStages.now = func() time.Time { return now }
	send := func() string {
		t.Helper()
		now = now.Add(2 * api.CanaryAudienceStageCacheTTL)
		stream := newTelemetryStream(ctx, []*apidpb.IncrementRequestTelemetryRequest{rollupTelemetryRequest(account.ID, app.ID, dep.ID, time.Now())}, false)
		if err := receiver.IncrementRequestTelemetry(stream); err != nil {
			t.Fatal(err)
		}
		return stream.outs[0].GetOutcome()
	}
	if got := send(); got != rtOutcomeNotRetained {
		t.Fatalf("without a customer stage: %q, want %q", got, rtOutcomeNotRetained)
	}
	if _, err := pool.Exec(ctx, `UPDATE deployments SET status = 'live', traffic_percent = 0, traffic_percent_explicit = true, rollout_state = 'rolling_out',
		canary_preset = 'custom', canary_step = 0, canary_total_steps = 3, canary_step_started_at = now(),
		canary_stages = '[{"percent":0,"duration":"1h","audience":{"customers":["acme"]}},{"percent":10,"duration":"5m"},{"percent":100,"duration":"0s"}]' WHERE id = $1`, dep.ID); err != nil {
		t.Fatal(err)
	}
	if got := send(); got != RtOutcomeInserted {
		t.Fatalf("in a customer stage: %q, want %q", got, RtOutcomeInserted)
	}
	if _, err := pool.Exec(ctx, `UPDATE deployments SET canary_step = 1, traffic_percent = 10 WHERE id = $1`, dep.ID); err != nil {
		t.Fatal(err)
	}
	if got := send(); got != rtOutcomeNotRetained {
		t.Fatalf("after the customer stage: %q, want %q", got, rtOutcomeNotRetained)
	}
}
