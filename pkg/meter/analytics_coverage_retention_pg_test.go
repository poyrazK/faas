//go:build !no_pg

// adr: 20261111140000 — retain ingestion evidence through supported analytics windows.
package meter

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAnalyticsCoverageRetentionKeepsCurrentEvidence(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(t.Context(), "coverage-retention-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(t.Context(), state.App{AccountID: account.ID, Slug: "coverage-retention"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := now.Add(-time.Duration(api.MustLimitsFor(api.PlanScale).DebugTelemetryRetentionDays+1) * 24 * time.Hour)
	for _, at := range []time.Time{old, now} {
		for _, kind := range []string{"pending", "lost"} {
			if err := store.RecordRequestAnalyticsWindow(t.Context(), uuid.New(), uuid.MustParse(app.ID), at, kind, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i, at := range []time.Time{old, now} {
		node := []string{"expired-coverage", "current-coverage"}[i]
		if _, err = pool.Exec(t.Context(), "INSERT INTO request_analytics_coverage_intervals(node_name,covered_since,covered_until) VALUES($1,$2,$2)", node, at); err != nil {
			t.Fatal(err)
		}
		if _, err = pool.Exec(t.Context(), "INSERT INTO request_analytics_coverage_watermarks(node_name,registered_at,previous_source_at,source_at) VALUES($1,$2,$2,$2)", node, at); err != nil {
			t.Fatal(err)
		}
		if _, err = pool.Exec(t.Context(), "INSERT INTO request_analytics_coverage_gaps(node_name,app_id,gap_from,gap_until) VALUES($1,$2,$3,$3)", node, app.ID, at); err != nil {
			t.Fatal(err)
		}
	}
	deleted, err := RetentionOnceAnalyticsCoverage(t.Context(), rollupRetentionPG{pool})
	if err != nil || deleted != 5 {
		t.Fatalf("deleted=%d err=%v, want five expired evidence rows", deleted, err)
	}
	var windows, audits int
	if err = pool.QueryRow(t.Context(), "SELECT count(*) FROM request_analytics_rollup_windows").Scan(&windows); err != nil {
		t.Fatal(err)
	}
	if err = pool.QueryRow(t.Context(), "SELECT count(*) FROM request_analytics_rollup_audit WHERE app_id=$1", app.ID).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if windows != 2 || audits != 1 {
		t.Fatalf("current windows/audit were lost: %d/%d", windows, audits)
	}
}

// A pending marker is settled by its own minute, which expires days before the
// marker does; clearing it only while the minute exists keeps the window from
// turning incomplete later. Unproven, late and lost markers stay.
func TestAnalyticsCoverageRetentionClearsSettledMarkers(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(t.Context(), "settled-markers-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(t.Context(), state.App{AccountID: account.ID, Slug: "settled-markers"})
	if err != nil {
		t.Fatal(err)
	}
	minute := time.Now().UTC().Truncate(time.Minute)
	counted, uncounted, recent := minute.Add(-time.Hour), minute.Add(-2*time.Hour), minute.Add(-5*time.Minute)
	count := func(at time.Time) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `INSERT INTO request_analytics_minutes(app_id,bucket_start,dimension_kind,dimension,method,status,deployment_id,
			account_id,requests,error_requests,cold_boots,request_time_ms,latency_max_ms,latency_hist)
			VALUES($1,$2,'route','/','GET',200,'00000000-0000-0000-0000-000000000000',$3,1,0,0,1,1,array_fill(0::bigint,ARRAY[45]))`, app.ID, at, account.ID); err != nil {
			t.Fatal(err)
		}
	}
	kept := map[uuid.UUID]string{}
	for _, marker := range []struct {
		label, state string
		at           time.Time
		keep         bool
	}{
		{"settled", "pending", counted, false},
		{"lost", "lost", counted, true},
		{"written by an older apid", "pending", counted, true},
		{"late rows", "pending", counted, true},
		{"never counted", "pending", uncounted, true},
		{"may still be in flight", "pending", recent, true},
	} {
		id := uuid.New()
		if marker.label == "late rows" {
			count(counted)
		}
		if err := store.RecordRequestAnalyticsWindow(t.Context(), id, uuid.MustParse(app.ID), marker.at, marker.state, false); err != nil {
			t.Fatal(err)
		}
		if marker.label == "written by an older apid" {
			if _, err := pool.Exec(t.Context(), "UPDATE request_analytics_rollup_windows SET late=NULL WHERE id=$1", id); err != nil {
				t.Fatal(err)
			}
		}
		if marker.keep {
			kept[id] = marker.label
		}
	}
	count(recent)
	if deleted, err := RetentionOnceAnalyticsCoverage(t.Context(), rollupRetentionPG{pool}); err != nil || deleted != 1 {
		t.Fatalf("deleted=%d err=%v, want only the settled marker", deleted, err)
	}
	for id, label := range kept {
		var exists bool
		if err := pool.QueryRow(t.Context(), "SELECT EXISTS(SELECT 1 FROM request_analytics_rollup_windows WHERE id=$1)", id).Scan(&exists); err != nil || !exists {
			t.Fatalf("%s marker was deleted (%v)", label, err)
		}
	}
}
