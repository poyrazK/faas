package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

const datastoreProjectBase = `services:
  api:
    build: ./api
    ports: ["8080:8080"]
    depends_on: [db]
    environment:
      DATABASE_URL: postgres://app:secret@db:5432/app
  db:
    image: postgres:17
`

func datastoreProject(t *testing.T, compose, version string) []byte {
	t.Helper()
	return filesTarGz(t, map[string]string{
		"compose.yaml":   compose,
		"api/Dockerfile": "FROM scratch\n",
		"api/version":    version,
	})
}

// An atomic release carries a Compose project's datastores only when it
// leaves them as they are: the datastores the last deploy recorded, each one
// Gregale provides already bound (ADR-20261019120004 amendment 2).
func TestAtomicReleaseWithComposeDatastores(t *testing.T) {
	spool := t.TempDir()
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", spool)
	t.Setenv("FAAS_SPOOL_ROOT", spool)
	e, _ := apidserver.NewTestServerWithCapturingNotifier(t, api.PlanPro)
	apidserver.AttachTestManagedPostgres(t, *e.S(), 3)
	store := *e.Store()

	// A normal deploy provides the database and records the datastores.
	apply := scanAuditRegressionRequest(t, *e.Key(), datastoreProject(t, datastoreProjectBase, "1"), map[string]string{"project_slug": "shop"})
	apply.URL.Path = "/v1/projects"
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, apply)
	if rec.Code != http.StatusOK {
		t.Fatalf("apply = %d %s", rec.Code, rec.Body.String())
	}
	var applied struct {
		ProjectID string `json:"project_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	accountID := (*e.Acct()).ID
	apps, err := store.AppsForProject(t.Context(), accountID, applied.ProjectID)
	if err != nil || len(apps) != 1 {
		t.Fatalf("apps = %d %v", len(apps), err)
	}
	app := apps[0]
	app.Manifest.RevisionPinTTLSeconds = 1800
	if _, err := store.UpdateApp(t.Context(), app.ID, state.UpdateAppParams{Manifest: &app.Manifest}); err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(t.Context(), state.Deployment{AppID: app.ID, Scope: "production", Kind: state.DeploymentKindDockerfile})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(t.Context(), dep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishProjectReleaseSet(t.Context(), accountID, applied.ProjectID, "production", 1800, []state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: dep.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateProjectEnvironmentProtection(t.Context(), accountID, applied.ProjectID, "production", false); err != nil {
		t.Fatal(err)
	}
	plan := func(compose string) *httptest.ResponseRecorder {
		t.Helper()
		return localImagesAtomicRequest(t, e, "/v1/projects/scan", datastoreProject(t, compose, "2"), map[string]string{"project_slug": "shop"})
	}
	refused := func(name, compose, want string) {
		t.Helper()
		rec := plan(compose)
		if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), want) || !strings.Contains(rec.Body.String(), "without --atomic") {
			t.Fatalf("%s: status = %d body = %s, want %q and the remedy", name, rec.Code, rec.Body.String(), want)
		}
	}

	// The binding reconciler has not injected DATABASE_URL yet.
	refused("not bound", datastoreProjectBase, "db is not provided and bound yet")

	if err := store.UpsertAppEnvInScope(t.Context(), accountID, app.ID, api.DefaultEnvScope, "DATABASE_URL", "postgres://shop-db"); err != nil {
		t.Fatal(err)
	}
	rec = plan(datastoreProjectBase)
	var resp api.PlanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || rec.Code != http.StatusOK || resp.SafeRelease == nil {
		t.Fatalf("bound and unchanged: status = %d body = %s", rec.Code, rec.Body.String())
	}

	refused("added", datastoreProjectBase+"  search:\n    image: mysql:8\n", "search is new")
	refused("removed", `services:
  api:
    build: ./api
    ports: ["8080:8080"]
    environment:
      DATABASE_URL: postgres://app:secret@db:5432/app
`, "db was removed")
}
