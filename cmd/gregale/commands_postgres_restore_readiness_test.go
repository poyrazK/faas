package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreReadinessGetAndDoctor(t *testing.T) {
	const id = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const orgDB = "/v1/orgs/acme/postgres/databases/" + id
	const week = 7 * 24 * 60 * 60
	day := int64(24 * 60 * 60)
	bounds := api.ManagedPostgresRestoreRange{Earliest: "2026-11-25T12:00:00Z", Latest: "2026-11-26T12:00:00Z"}
	limited := api.ManagedPostgresRestoreReadiness{
		Status: "limited", Code: "restore_history_limited", Detail: "Observed 24 hours.",
		ConfiguredWindowSeconds: week, EffectiveWindowSeconds: &day, Range: &bounds, ObservedAt: bounds.Latest,
	}
	verified := api.ManagedPostgresRestoreVerification{
		Status: "verified", Code: "restore_lineage_verified", Detail: "Provider lineage was verified for a restored copy.",
		PointInTime: bounds.Earliest, VerifiedAt: bounds.Latest, TargetDatabaseID: "restored-copy", TargetState: "deleted",
	}
	at := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	attempt := api.ManagedPostgresRestoreDrillRun{RunID: "later-attempt", Status: "failed", Step: "cleanup", Code: "restore_drill_sql_check_failed"}
	success := api.ManagedPostgresRestoreDrillRun{RunID: "earlier-success", Status: "passed", Step: "complete", CheckedAt: &at}
	for _, tc := range []struct {
		name             string
		readiness        *api.ManagedPostgresRestoreReadiness
		rangeView        *api.ManagedPostgresRestoreRange
		want             api.ManagedPostgresRestoreReadiness
		verification     *api.ManagedPostgresRestoreVerification
		wantVerification api.ManagedPostgresRestoreVerification
	}{
		{"provider limit and deleted copy", &limited, &bounds, limited, &verified, verified},
		{"legacy configured bounds", nil, &api.ManagedPostgresRestoreRange{Earliest: "2026-11-19T12:00:00Z", Latest: bounds.Latest},
			api.UnknownManagedPostgresRestoreReadiness(week), nil, api.UnknownManagedPostgresRestoreVerification()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet {
					t.Errorf("unexpected write %s %s", req.Method, req.URL)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				switch req.URL.Path {
				case orgDB:
					database := api.ManagedPostgresDatabase{
						ID: id, Name: "orders", State: "ready", ScaleToZero: true, RestoreWindowSeconds: week,
						RestoreRange: tc.rangeView, RestoreReadiness: tc.readiness,
						LatestRestoreVerification: tc.verification,
						Health:                    &api.ManagedPostgresHealth{Enabled: true, Fresh: true, Status: "healthy", ComputeState: "suspended"},
					}
					if tc.verification != nil {
						database.LatestRestoreDrillAttempt, database.LatestRestoreDrill = &attempt, &success
					}
					_ = json.NewEncoder(w).Encode(database)
				case orgDB + "/bindings":
					_ = json.NewEncoder(w).Encode(api.ManagedPostgresBindingList{Items: []api.ManagedPostgresBinding{{
						ID: "binding-1", DatabaseID: id, AppID: "app-1", Scope: "default", EnvironmentKey: "DATABASE_URL",
						Access: "read_write", State: "ready", CredentialGeneration: 1,
					}}})
				case "/v1/apps/checkout":
					_, _ = w.Write([]byte(`{"id":"app-1","slug":"checkout","project_id":"project-1"}`))
				case "/v1/apps/checkout/release-review":
					_, _ = w.Write([]byte(`{"app_id":"app-1","scope":"default","serving_deployment_ids":[]}`))
				case orgDB + "/restore-drill-runs/recovery-status":
					// doctor reads drill recovery best-effort; an apid without
					// the route leaves the restore evidence above unchanged.
					http.NotFound(w, req)
				default:
					t.Errorf("unexpected read %s", req.URL)
					http.NotFound(w, req)
				}
			}))
			defer backend.Close()
			t.Setenv("FAAS_API", backend.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var stdout bytes.Buffer
			previous := osStdout
			osStdout = &stdout
			t.Cleanup(func() { osStdout = previous })
			args := []string{"--org", "acme", "--json", "postgres"}
			if code := run(append(args, "get", id)); code != 0 {
				t.Fatalf("get exit=%d output=%s", code, &stdout)
			}
			var got api.ManagedPostgresDatabase
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || !reflect.DeepEqual(got.RestoreReadiness, &tc.want) ||
				!reflect.DeepEqual(got.RestoreRange, tc.rangeView) || !reflect.DeepEqual(got.LatestRestoreVerification, &tc.wantVerification) {
				t.Fatalf("get restore evidence: %s (%v)", &stdout, err)
			}
			stdout.Reset()
			if code := run(append(args, "doctor", id, "--app", "checkout", "--scope", "default")); code != 0 {
				t.Fatalf("doctor exit=%d output=%s", code, &stdout)
			}
			var doctor postgresDoctorReport
			if err := json.Unmarshal(stdout.Bytes(), &doctor); err != nil || !doctor.Healthy ||
				!reflect.DeepEqual(doctor.RestoreReadiness, got.RestoreReadiness) ||
				!reflect.DeepEqual(doctor.LatestRestoreVerification, got.LatestRestoreVerification) ||
				!reflect.DeepEqual(doctor.LatestRestoreDrillAttempt, got.LatestRestoreDrillAttempt) ||
				!reflect.DeepEqual(doctor.LatestRestoreDrill, got.LatestRestoreDrill) {
				t.Fatalf("doctor restore evidence: %s (%v)", &stdout, err)
			}
			for _, command := range [][]string{{"get", id}, {"doctor", id, "--app", "checkout", "--scope", "default"}} {
				stdout.Reset()
				if code := run(append([]string{"--org", "acme", "postgres"}, command...)); code != 0 ||
					!strings.Contains(stdout.String(), tc.wantVerification.Code) {
					t.Fatalf("%s text exit=%d output=%s", command[0], code, &stdout)
				}
				if command[0] == "get" && tc.readiness == nil && (!strings.Contains(stdout.String(), tc.rangeView.Earliest) ||
					!strings.Contains(stdout.String(), "(configured bounds)")) {
					t.Fatalf("get did not display the legacy configured range: %s", &stdout)
				}
				if tc.verification != nil && (!strings.Contains(stdout.String(), "restored-copy (deleted)") ||
					!strings.Contains(stdout.String(), verified.VerifiedAt) || !strings.Contains(stdout.String(), verified.PointInTime)) {
					t.Fatalf("%s omitted verification details: %s", command[0], &stdout)
				}
				if tc.verification != nil && (!strings.Contains(stdout.String(), "later-attempt — failed (cleanup pending)") ||
					!strings.Contains(stdout.String(), "restore_drill_sql_check_failed") || !strings.Contains(stdout.String(), "earlier-success")) {
					t.Fatalf("%s omitted the latest attempt or earlier success: %s", command[0], &stdout)
				}
			}
		})
	}
}
