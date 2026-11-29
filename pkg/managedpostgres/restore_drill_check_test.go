package managedpostgres

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRestoreDrillCheckVerdicts(t *testing.T) {
	at := time.Date(2026, 11, 29, 9, 30, 0, 0, time.UTC)
	maxAge := 24 * time.Hour
	cutoff := at.Add(-maxAge)
	older := cutoff.Add(-time.Nanosecond)
	recent := at.Add(-time.Hour)
	future := at.Add(time.Second)
	latest := &api.ManagedPostgresRestoreDrillRun{RunID: "latest", Status: "passed", Step: "cleanup", CheckedAt: &cutoff}
	lastSuccess := &api.ManagedPostgresRestoreDrillRun{RunID: "older-attempt-completed-later", Status: "passed", Step: "complete", CheckedAt: &recent}

	for _, tc := range []struct {
		name, status, code string
		attempt, success   *api.ManagedPostgresRestoreDrillRun
		err                error
	}{
		{"no evidence", "missing", "restore_drill_evidence_missing", nil, nil, nil},
		{"read failed", "unavailable", "restore_drill_evidence_unavailable", latest, lastSuccess, errors.New("private catalog failure")},
		{"newer pending", "pending", "restore_drill_pending", &api.ManagedPostgresRestoreDrillRun{RunID: "running", Status: "running", Step: "check"}, lastSuccess, nil},
		{"newer failed", "failed", "restore_drill_failed", &api.ManagedPostgresRestoreDrillRun{RunID: "failed", Status: "failed", Step: "cleanup"}, lastSuccess, nil},
		{"at cutoff with cleanup pending", "passed", "restore_drill_fresh", latest, lastSuccess, nil},
		{"latest stale despite fresh older attempt", "stale", "restore_drill_evidence_stale", &api.ManagedPostgresRestoreDrillRun{Status: "passed", CheckedAt: &older}, lastSuccess, nil},
		{"future timestamp", "unavailable", "restore_drill_evidence_unavailable", &api.ManagedPostgresRestoreDrillRun{Status: "passed", CheckedAt: &future}, lastSuccess, nil},
		{"absent SQL check time", "unavailable", "restore_drill_evidence_unavailable", &api.ManagedPostgresRestoreDrillRun{Status: "passed"}, lastSuccess, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := assessRestoreDrillCheck("source", at, maxAge, tc.attempt, tc.success, tc.err)
			if got.Status != tc.status || got.Code != tc.code || got.Passed != (tc.status == "passed") ||
				got.SourceDatabaseID != "source" || got.EvaluatedAt != at || got.MaxAgeSeconds != maxAge.Seconds() {
				t.Fatalf("check verdict: %+v", got)
			}
			if tc.err != nil {
				if got.LatestAttempt != nil || got.LastSuccess != nil {
					t.Fatalf("unavailable evidence included runs: %+v", got)
				}
				return
			}
			if got.LatestAttempt != tc.attempt || got.LastSuccess != tc.success ||
				tc.success != nil && (got.LastSuccessAgeSeconds == nil || *got.LastSuccessAgeSeconds != 3600) {
				t.Fatalf("check omitted evidence: %+v", got)
			}
			if tc.status == "passed" && (got.LatestAttempt.Step != "cleanup" || got.CheckAgeSeconds == nil || *got.CheckAgeSeconds != maxAge.Seconds()) {
				t.Fatalf("passed verdict omitted check age or cleanup: %+v", got)
			}
		})
	}
}
