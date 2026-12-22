package apidserver_test

// adr: 20261219113705 — amendment 4, `deploy --project --atomic --adopt`.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestAtomicDeployAdoptsStandaloneApp: an atomic deploy moves the app in and
// builds it dark; when the release fails the app stays a pending member that
// serves its old deployment, and a retry takes it in without --adopt.
func TestAtomicDeployAdoptsStandaloneApp(t *testing.T) {
	spool := t.TempDir()
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", spool)
	t.Setenv("FAAS_SPOOL_ROOT", spool)
	e := apidserver.Setup(t, api.PlanPro)
	store, acct := *e.Store(), *e.Acct()
	ctx := t.Context()
	srv := *e.S()
	*srv.RuntimeConfig() = apidserver.NewRuntimeConfigManager(nil)
	srv.SetRuntimeValueForTest(t, apidserver.RuntimeConfigProjectAddAppManaged, json.RawMessage(`true`))

	const core = "services:\n  atomic-core:\n    build: ./core\n    ports: [\"8080:8080\"]\n"
	source := func(compose string) []byte {
		return filesTarGz(t, map[string]string{"compose.yaml": compose, "core/Dockerfile": "FROM scratch\n", "web/Dockerfile": "FROM scratch\n"})
	}
	both := source(core + "  atomic-web:\n    build: ./web\n    ports: [\"8081:8080\"]\n")
	deploy := func(path string, archive []byte, fields map[string]string) api.ApplyResponse {
		t.Helper()
		fields["project_slug"] = "atomic-shop"
		attempt := fields["attempt_id"]
		delete(fields, "attempt_id")
		req := scanAuditRegressionRequest(t, *e.Key(), archive, fields)
		req.URL.Path = path
		if attempt != "" {
			req.Header.Set(api.DeploymentAttemptHeader, attempt)
		}
		rec := httptest.NewRecorder()
		(*e.H()).ServeHTTP(rec, req)
		var applied api.ApplyResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &applied) != nil {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		return applied
	}
	live := func(appID string) state.ProjectReleaseMember {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: appID, Scope: "production", Kind: state.DeploymentKindTarball})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return state.ProjectReleaseMember{AppID: appID, DeploymentID: d.ID}
	}

	first := deploy("/v1/projects", source(core), map[string]string{})
	if len(first.Builds) != 1 {
		t.Fatalf("first builds = %+v, want atomic-core", first.Builds)
	}
	member, err := store.AppByID(ctx, first.Builds[0].AppID)
	if err != nil {
		t.Fatal(err)
	}
	member.Manifest.RevisionPinTTLSeconds = 3600
	if _, err := store.UpdateApp(ctx, member.ID, state.UpdateAppParams{Manifest: &member.Manifest}); err != nil {
		t.Fatal(err)
	}
	baseline, err := store.PublishProjectReleaseSet(ctx, acct.ID, first.ProjectID, "production", 1800, []state.ProjectReleaseMember{live(member.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateProjectEnvironmentProtection(ctx, acct.ID, first.ProjectID, "production", false); err != nil {
		t.Fatal(err)
	}
	web, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: member.OrgID, Slug: "atomic-web", Type: state.AppTypeApp, WorkloadClass: state.WorkloadClassHTTP, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	old := live(web.ID)

	// wantDark checks the release builds both apps without moving traffic.
	wantDark := func(applied api.ApplyResponse) {
		t.Helper()
		if len(applied.Builds) != 2 || applied.SafeRelease == nil || applied.SafeRelease.PreviousReleaseID != baseline.ID {
			t.Fatalf("atomic apply = %+v, want both apps built on %s", applied, baseline.ID)
		}
		for _, b := range applied.Builds {
			d, err := store.DeploymentByID(ctx, b.DeploymentID)
			if err != nil || b.Error != "" || !d.TrafficPercentExplicit || d.TrafficPercent != 0 {
				t.Fatalf("candidate %+v = %+v %v, want it dark", b, d, err)
			}
		}
	}
	wantOldServing := func() {
		t.Helper()
		moved, err := store.AppByID(ctx, web.ID)
		if err != nil || moved.ProjectID != first.ProjectID || moved.Slug != "atomic-web" || !moved.Manifest.AddedToProject {
			t.Fatalf("app = %+v %v, want it marked as added to the project", moved, err)
		}
		pending, err := store.ProjectPendingMembers(ctx, first.ProjectID)
		if err != nil || !slices.Equal(pending, []string{web.ID}) {
			t.Fatalf("pending = %v %v, want atomic-web", pending, err)
		}
		if release, target, err := store.ResolveProjectRelease(ctx, web.ID, "production", ""); err != nil || release != "" || target != "" {
			t.Fatalf("atomic-web resolves to %q %q %v, want its own deployment", release, target, err)
		}
		d, err := store.DeploymentByID(ctx, old.DeploymentID)
		if err != nil || d.Status != state.DeployLive || d.TrafficPercent != 100 {
			t.Fatalf("old deployment = %+v %v, want it live with all traffic", d, err)
		}
	}

	attempt := strings.Repeat("b", 32)
	applied := deploy("/v1/projects/safe-deploy", both, map[string]string{"attempt_id": attempt, "no_triggers": "true", "adopt": "true"})
	wantDark(applied)
	wantOldServing()
	if err := store.UpdateDeploymentStatus(ctx, applied.Builds[1].DeploymentID, state.DeployFailed, "build failed"); err != nil {
		t.Fatal(err)
	}
	if progress, err := store.ReconcileSafeProjectSubmission(ctx, acct.ID, attempt); err != nil || progress.Status != "failed" {
		t.Fatalf("progress = %+v %v, want failed", progress, err)
	}
	wantOldServing()

	wantDark(deploy("/v1/projects/safe-deploy", both, map[string]string{"attempt_id": strings.Repeat("c", 32), "no_triggers": "true"}))
}
