package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestReleaseDiffRollbackImpactReadsTheExactPair(t *testing.T) {
	diff := api.ReleaseDiff{App: "shop",
		To: api.ReleaseDiffSide{DeploymentID: "current", Revision: 42}, From: &api.ReleaseDiffSide{DeploymentID: "target", Revision: 39}}
	for _, tc := range []struct {
		name    string
		problem *api.Problem
		line    string
	}{
		{"passed", nil, "needs binding verification"},
		{"blocked", &api.Problem{Status: http.StatusConflict, Code: api.CodeRollbackCrossesRelease, Title: "Crossed releases",
			CrossedReleases: []api.RollbackCrossedRelease{{DeploymentID: "failed", Revision: 41, Status: "failed", StartedAt: "2026-12-01T12:00:00Z"}}},
			"v41 · failed · started 2026-12-01T12:00:00Z"},
		{"stale", api.NewProblem(http.StatusConflict, "rollback_deployment_changed", "Rollback selection changed", ""),
			"Refresh the comparison against the release that now serves traffic."},
		{"unavailable", api.ErrCapacity("Read temporarily unavailable"), "Read temporarily unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/shop/rollbacks/preflight" ||
					q.Get("expected_current_deployment_id") != "current" || q.Get("target_deployment_id") != "target" || q.Get("acknowledge_releases") != "false" {
					t.Errorf("unexpected rollback impact request: %s %s", r.Method, r.URL)
				}
				if tc.problem != nil {
					api.WriteProblem(w, tc.problem)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode([]api.BindingCheckFinding{{Code: "deferred", Message: tc.line}})
			}))
			defer server.Close()
			result := readReleaseDiffRollbackImpact(t.Context(), api.NewClient(server.URL, "fp_live_test"), diff, false)
			if result.Status != tc.name || result.ExpectedCurrentDeploymentID != "current" || result.TargetDeploymentID != "target" {
				t.Fatalf("rollback impact = %+v", result)
			}
			if out := strings.Join(releaseDiffRollbackImpactLines(diff, result, false), "\n"); !strings.Contains(out, tc.line) ||
				!strings.Contains(out, "Rollback impact (v42 → v39)") {
				t.Fatalf("rollback impact output = %q", out)
			}
		})
	}
}

func TestReleaseDiffRollbackImpactPreviewsTheDatabaseRestore(t *testing.T) {
	diff := api.ReleaseDiff{App: "shop", To: api.ReleaseDiffSide{DeploymentID: "current", Revision: 42},
		From: &api.ReleaseDiffSide{DeploymentID: "target", Revision: 41}}
	used := int64(2)
	preview := api.RollbackDatabaseRestorePreview{CurrentDeploymentID: "current", TargetDeploymentID: "target",
		DatabasesUsed: &used, DatabaseLimit: 3,
		RestoreReadiness: &api.ManagedPostgresRestoreReadiness{Status: "available", Range: &api.ManagedPostgresRestoreRange{
			Earliest: "2026-12-01T10:00:00Z", Latest: "2026-12-01T12:00:00Z"}},
		RestorePlanHash: strings.Repeat("a", 64),
		SourceDatabase:  api.ReleaseDatabaseRef{ID: "db-1", Name: "orders"}, TargetName: "orders-before-v42",
		RestorePoint: "2026-12-01T11:59:59Z", UndoneReleases: []api.RollbackCrossedRelease{
			{DeploymentID: "current", Revision: 42, Status: "succeeded", StartedAt: "2026-12-01T12:00:00Z"},
		}}
	for _, tc := range []struct {
		status  string
		problem *api.Problem
		line    string
	}{
		{"passed", nil, "Writes after the restore point remain in the original database."},
		{"blocked", api.NewProblem(http.StatusForbidden, "managed_postgres_quota_exceeded", "Managed PostgreSQL quota exceeded", "The account has 3 of 3 databases.").WithLimit(3, 3), "3 of 3"},
		{"stale", api.NewProblem(http.StatusConflict, "rollback_deployment_changed", "Rollback selection changed", ""), "Refresh the comparison against the release that now serves traffic."},
	} {
		t.Run(tc.status, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/shop/database-switches/rollback-preview" ||
					q.Get("expected_current_deployment_id") != "current" || q.Get("target_deployment_id") != "target" || len(q) != 2 {
					t.Errorf("unexpected restore preview request: %s %s", r.Method, r.URL)
				}
				if tc.problem != nil {
					api.WriteProblem(w, tc.problem)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(preview)
			}))
			defer server.Close()
			result := readReleaseDiffRollbackImpact(t.Context(), api.NewClient(server.URL, "fp_live_test"), diff, true)
			if result.Status != tc.status {
				t.Fatalf("restore impact = %+v, want %s", result, tc.status)
			}
			lines := strings.Join(releaseDiffRollbackImpactLines(diff, result, true), "\n")
			if !strings.Contains(lines, "Database restore impact (v42 → v41)") || !strings.Contains(lines, tc.line) {
				t.Fatalf("restore impact output = %q", lines)
			}
			if tc.problem == nil {
				for _, want := range []string{"orders (db-1)", preview.TargetName, preview.RestorePoint, "v42 · succeeded", "Restore plan hash: " + preview.RestorePlanHash} {
					if !strings.Contains(lines, want) {
						t.Errorf("restore impact output lacks %q", want)
					}
				}
				if result.Restore == nil || len(result.Restore.UndoneReleases) != 1 || result.Restore.UndoneReleases[0] != preview.UndoneReleases[0] {
					t.Fatalf("restore details = %+v", result.Restore)
				}
			} else if result.Problem == nil || result.Problem.Code != tc.problem.Code || result.Restore != nil {
				t.Fatalf("restore blocker = %+v", result)
			}
		})
	}
}
