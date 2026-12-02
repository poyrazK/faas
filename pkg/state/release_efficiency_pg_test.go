package state_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseEfficiencyReadPostgres(t *testing.T) {
	pool, store, acct, app, previous, candidate := productionMonitorPG(t)
	now := time.Now().UTC().Truncate(time.Minute)
	start := now.Add(-50 * time.Minute)
	cutover := now.Add(-30 * time.Minute)
	before := start.Add(-15 * time.Minute)
	after := cutover.Add(2 * time.Minute)
	productionMonitorExec(t, pool, `UPDATE deployments SET rollout_started_at=$2,rollout_completed_at=$3 WHERE id=$1`, candidate.ID, start, cutover)
	productionMonitorExec(t, pool, `UPDATE deployments SET rollout_completed_at=$2 WHERE id=$1`, previous.ID, before.Add(-time.Minute))
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_intervals(node_name,source_kind,covered_since,covered_until)
		SELECT name,'raw',$1,$2 FROM compute_nodes WHERE name='default-local' OR (active AND created_at <= $2)`, before, now)
	var node string
	if err := pool.QueryRow(t.Context(), "SELECT id::text FROM compute_nodes WHERE name='default-local'").Scan(&node); err != nil {
		t.Fatal(err)
	}
	productionMonitorExec(t, pool, `INSERT INTO financial_sampling_windows(minute,compute_complete,egress_complete)
		SELECT minute,true,false FROM generate_series($1::timestamptz,$2::timestamptz,interval '1 minute') AS g(minute)
		ON CONFLICT(minute) DO UPDATE SET compute_complete=true`, before, now)

	previousInstance, candidateInstance := uuid.NewString(), uuid.NewString()
	for _, sample := range []struct {
		deployment, instance      string
		at                        time.Time
		meteredGBSeconds, latency int
	}{
		{previous.ID, previousInstance, before.Add(time.Minute), 48, 180},
		{candidate.ID, candidateInstance, after.Add(time.Minute), 61, 164},
	} {
		productionMonitorExec(t, pool, `INSERT INTO instances(id,app_id,deployment_id,node_id,wake_id,state,ram_mb)
			VALUES($1,$2,$3,$4,gen_random_uuid(),'stopped',128)`, sample.instance, app.ID, sample.deployment, node)
		insertAwakeUsage(t, pool, acct.ID, app.ID, sample.instance, sample.at, int64(sample.meteredGBSeconds)*1024, 0)
		productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,method,route,status,latency_ms,count,received_at,execution_path,execution_wake_id)
			VALUES($1,$2,$3,'POST','POST /checkout',200,$4,998,$5,'warm',''),
			      ($1,$2,$3,'POST','POST /checkout',200,$4,2,$5,'snapshot_restore',$6),
			      ($1,$2,$3,'POST','POST /checkout',500,$4,20,$5,'warm','')`,
			acct.ID, app.ID, sample.deployment, sample.latency, sample.at.Add(time.Second), uuid.NewString())
	}
	// A pinned request and compute for the other, prewarmed release cannot be
	// attributed to the baseline's HTTP workload.
	insertAwakeUsage(t, pool, acct.ID, app.ID, candidateInstance, before, 65536, 0)
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry(account_id,app_id,deployment_id,method,route,status,latency_ms,count,received_at,deployment_pinned)
		VALUES($1,$2,$3,'GET','GET /pinned',200,401,50,$4,true)`, acct.ID, app.ID, candidate.ID, before.Add(time.Second))
	read := func() api.ReleaseEfficiencyResponse {
		t.Helper()
		result, err := store.ReadReleaseEfficiency(t.Context(), uuid.MustParse(acct.ID), uuid.MustParse(app.ID), uuid.MustParse(candidate.ID), 24*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	observed := read()
	if observed.Status != "available" || observed.Baseline.DeploymentID != previous.ID ||
		observed.Baseline.Measurements.ComputeGBSecondsPer1000Successes != 48 ||
		observed.Current.Measurements.ComputeGBSecondsPer1000Successes != 61 ||
		observed.Current.Measurements.P95MS != 164 || observed.Current.Requests != 1020 ||
		observed.Current.Measurements.WakesPer1000Requests == nil ||
		math.Abs(*observed.Current.Measurements.WakesPer1000Requests-1000.0/1020) > 0.001 ||
		observed.ComputeChangePercent == nil || math.Abs(*observed.ComputeChangePercent-27.0833) > 0.001 {
		t.Fatalf("read did not compare metered compute and weighted telemetry: %+v", observed)
	}

	productionMonitorExec(t, pool, `DELETE FROM financial_sampling_windows WHERE minute=$1`, after)
	if gap := read(); gap.Status != "metering_incomplete" || gap.ComputeChangePercent != nil {
		t.Fatalf("metering gap produced a comparison: %+v", gap)
	}
	productionMonitorExec(t, pool, `UPDATE request_telemetry SET deployment_pinned=false WHERE app_id=$1 AND route='GET /pinned'`, app.ID)
	if split := read(); split.Status != "mixed_traffic" || split.ComputeChangePercent != nil {
		t.Fatalf("split production traffic produced a comparison: %+v", split)
	}
	if _, err := store.ReadReleaseEfficiency(t.Context(), uuid.New(), uuid.MustParse(app.ID), uuid.MustParse(candidate.ID), 24*time.Hour); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("wrong namespace read: %v", err)
	}
}
