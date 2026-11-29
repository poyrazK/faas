package state_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestScenarioEfficiencyReadsOnlyItsMeteredWindowPostgres(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(t.Context(), uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().Add(time.Hour)
	app, err := store.CreateApp(t.Context(), state.App{
		AccountID: account.ID, Slug: "dev-efficiency", Type: state.AppTypeApp, RAMMB: 128,
		Status: state.AppActive, PreviewOfSlug: "efficiency", PreviewPrState: state.PreviewPrStateOpen, PreviewExpiresAt: &expiry,
	})
	if err != nil {
		t.Fatal(err)
	}
	const run = "1234567890abcdef1234567890abcdef"
	if err := store.RegisterScenarioTestMembers(t.Context(), account.ID, run, []state.ScenarioTestMember{{Workload: "catalog", AppID: app.ID}}); err != nil {
		t.Fatal(err)
	}
	deployment, err := store.CreateDeployment(t.Context(), state.Deployment{
		ID: uuid.NewString(), Kind: state.DeploymentKindImage, AppID: app.ID, ImageDigest: "sha256:efficiency",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(t.Context(), deployment.ID); err != nil {
		t.Fatal(err)
	}
	from := time.Now().UTC().Truncate(time.Minute).Add(-3 * time.Minute)
	until := from.Add(time.Minute)
	productionMonitorExec(t, pool, "UPDATE apps SET created_at=$2 WHERE id=$1", app.ID, from)
	productionMonitorExec(t, pool, "UPDATE deployments SET created_at=$2 WHERE id=$1", deployment.ID, from)
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_intervals(node_name,source_kind,covered_since,covered_until)
		SELECT name,'raw',$1,$2 FROM compute_nodes WHERE name='default-local' OR (active AND created_at <= $2)`, from, until)
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,method,route,status,latency_ms,count,received_at,execution_path,execution_wake_id)
		VALUES($1,$2,$3,'GET','GET /catalog',200,100,28,$4,'warm',''),
		      ($1,$2,$3,'GET','GET /catalog',200,180,2,$4,'snapshot_restore',$5)`,
		account.ID, app.ID, deployment.ID, from.Add(5*time.Second), uuid.NewString())
	read := func() api.ScenarioEfficiencyEvidence {
		t.Helper()
		out, err := store.ReadScenarioEfficiency(t.Context(), account.ID, run, "catalog", deployment.ID, from, until)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := read(); out.Status != "pending" || out.Metrics != nil {
		t.Fatalf("missing metering gave a measurement: %+v", out)
	}
	instance := uuid.NewString()
	productionMonitorExec(t, pool, `INSERT INTO instances(id,app_id,deployment_id,node_id,wake_id,state,ram_mb)
		SELECT $1,$2,$3,id,gen_random_uuid(),'stopped',128 FROM compute_nodes WHERE name='default-local'`, instance, app.ID, deployment.ID)
	insertAwakeUsage(t, pool, account.ID, app.ID, instance, from, 6144, 0)
	productionMonitorExec(t, pool, `INSERT INTO financial_sampling_windows(minute,compute_complete,egress_complete)
		VALUES ($1,true,false) ON CONFLICT(minute) DO UPDATE SET compute_complete=true`, from)
	out := read()
	if out.Status != "available" || out.Metrics == nil || out.Requests != 30 || out.Successes != 30 ||
		out.Metrics.ComputeGBSecondsPer1000Successes != 200 || out.Metrics.P95MS != 180 ||
		out.Metrics.WakesPer1000Requests == nil || math.Abs(*out.Metrics.WakesPer1000Requests-1000.0/30) > 0.001 {
		t.Fatalf("unexpected settled evidence: %+v", out)
	}
	if _, err := store.ReadScenarioEfficiency(t.Context(), account.ID, "00000000000000000000000000000001", "catalog", deployment.ID, from, until); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another run could read the window: %v", err)
	}
	if _, err := store.ReadScenarioEfficiency(t.Context(), uuid.NewString(), run, "catalog", deployment.ID, from, until); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another account could read the window: %v", err)
	}
}
