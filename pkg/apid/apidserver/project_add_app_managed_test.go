package apidserver_test

// adr: 20261219113705 — amendment 3, pending members of managed projects.

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/projectapps"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestManagedProjectAppAdditionsFollowRuntimeKey: `project add-app`, app
// creation in a project and `deploy --adopt` refuse a managed project while
// project_add_app_managed_enabled is off, and add a pending member while it
// is on.
func TestManagedProjectAppAdditionsFollowRuntimeKey(t *testing.T) {
	spool := t.TempDir()
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", spool)
	t.Setenv("FAAS_SPOOL_ROOT", spool)
	e := apidserver.Setup(t, api.PlanPro)
	store, acct := *e.Store(), *e.Acct()
	ctx := t.Context()

	newApp := func(app state.App) state.App {
		t.Helper()
		app.AccountID, app.Type, app.RAMMB = acct.ID, state.AppTypeApp, 256
		created, err := store.CreateApp(ctx, app)
		if err != nil {
			t.Fatal(err)
		}
		return created
	}
	linked, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "managed-linked", RepoFullName: "acme/managed"})
	if err != nil {
		t.Fatal(err)
	}
	released, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "managed-released"})
	if err != nil {
		t.Fatal(err)
	}
	member := newApp(state.App{ProjectID: released.ID, OrgID: released.OrgID, Slug: "managed-core", WorkloadName: "managed-core", Manifest: state.AppManifest{RevisionPinTTLSeconds: 60}})
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: member.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("b", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishProjectReleaseSet(ctx, acct.ID, released.ID, "production", 60,
		[]state.ProjectReleaseMember{{AppID: member.ID, DeploymentID: dep.ID}}); err != nil {
		t.Fatal(err)
	}
	for _, app := range []state.App{{Slug: "move-linked", OrgID: linked.OrgID}, {Slug: "move-released", OrgID: released.OrgID}, {Slug: "adopt-managed"}} {
		newApp(app)
	}

	source := filesTarGz(t, map[string]string{
		"compose.yaml":   "services:\n  adopt-managed:\n    build: ./web\n    ports: [\"8080:8080\"]\n",
		"web/Dockerfile": "FROM scratch\n",
	})
	type result struct {
		status int
		body   []byte
	}
	post := func(path string, body any) result {
		t.Helper()
		rec := e.Do(t, http.MethodPost, path, body, nil)
		return result{rec.Code, rec.Body.Bytes()}
	}
	additions := []struct {
		name        string
		project     state.Project
		app         string
		add         func() result
		refusedWith int
		refusedCode string
	}{
		{"add-app, repository-linked", linked, "move-linked", func() result {
			return post("/v1/projects/managed-linked/apps", api.AddProjectAppRequest{App: "move-linked"})
		}, http.StatusConflict, projectapps.CodeManaged},
		{"add-app, released", released, "move-released", func() result {
			return post("/v1/projects/managed-released/apps", api.AddProjectAppRequest{App: "move-released"})
		}, http.StatusConflict, projectapps.CodeManaged},
		{"create, repository-linked", linked, "create-linked", func() result {
			return post("/v1/apps", api.CreateAppRequest{Slug: "create-linked", ProjectID: linked.ID})
		}, http.StatusUnprocessableEntity, api.CodeValidation},
		{"create, released", released, "create-released", func() result {
			return post("/v1/apps", api.CreateAppRequest{Slug: "create-released", ProjectID: released.ID})
		}, http.StatusUnprocessableEntity, api.CodeValidation},
		{"deploy --adopt, released", released, "adopt-managed", func() result {
			t.Helper()
			scan := localImagesRequest(t, e, "/v1/projects/scan", source, map[string]string{"project_slug": released.Slug, "adopt": "true"})
			if scan.Code != http.StatusOK {
				return result{scan.Code, scan.Body.Bytes()}
			}
			var plan api.PlanResponse
			if err := json.Unmarshal(scan.Body.Bytes(), &plan); err != nil {
				t.Fatal(err)
			}
			apply := localImagesRequest(t, e, "/v1/projects", source, map[string]string{"project_slug": released.Slug, "plan_token": plan.PlanToken})
			return result{apply.Code, apply.Body.Bytes()}
		}, http.StatusConflict, projectapps.CodeManaged},
	}
	pendingApp := func(project state.Project, slug string) bool {
		t.Helper()
		ids, err := store.ProjectPendingMembers(ctx, project.ID)
		if err != nil {
			t.Fatal(err)
		}
		app, err := store.AppBySlug(ctx, slug)
		return err == nil && app.ProjectID == project.ID && slices.Contains(ids, app.ID)
	}

	for _, tc := range additions {
		t.Run("off: "+tc.name, func(t *testing.T) {
			got := tc.add()
			var problem api.Problem
			_ = json.Unmarshal(got.body, &problem)
			if got.status != tc.refusedWith || problem.Code != tc.refusedCode {
				t.Fatalf("addition = %d %s, want %d %s", got.status, got.body, tc.refusedWith, tc.refusedCode)
			}
			if pendingApp(tc.project, tc.app) {
				t.Fatalf("%s joined %s with the key off", tc.app, tc.project.Slug)
			}
		})
	}
	srv := *e.S()
	*srv.RuntimeConfig() = apidserver.NewRuntimeConfigManager(nil)
	srv.SetRuntimeValueForTest(t, apidserver.RuntimeConfigProjectAddAppManaged, json.RawMessage(`true`))
	for _, tc := range additions {
		t.Run("on: "+tc.name, func(t *testing.T) {
			if got := tc.add(); got.status < 200 || got.status > 299 {
				t.Fatalf("addition = %d %s, want success", got.status, got.body)
			}
			if !pendingApp(tc.project, tc.app) {
				t.Fatalf("%s is not a pending member of %s", tc.app, tc.project.Slug)
			}
		})
	}
}
