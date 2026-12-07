// adr: 20261205140000
package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/registrycreds"
	"github.com/onebox-faas/faas/pkg/state"
)

// fakeRegistryChecker answers like secretd for a registry that serves the
// image only to a credential: the deploy's own, or one stored on the project.
type fakeRegistryChecker struct {
	mu       sync.Mutex
	requests []registrycreds.CheckRequest
}

func (f *fakeRegistryChecker) CheckImages(_ context.Context, req registrycreds.CheckRequest) ([]registrycreds.CheckResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	status := registrycreds.CheckRefused
	if req.ProjectID != "" || len(req.Credentials) > 0 {
		status = registrycreds.CheckPullable
	}
	out := make([]registrycreds.CheckResult, 0, len(req.Images))
	for _, image := range req.Images {
		out = append(out, registrycreds.CheckResult{Service: image.Image.Service, Status: status})
	}
	return out, nil
}

func (f *fakeRegistryChecker) last(t *testing.T) registrycreds.CheckRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		t.Fatal("no registry check ran")
	}
	return f.requests[len(f.requests)-1]
}

const registryProjectCompose = "services:\n  web:\n    image: ghcr.io/acme/web@sha256:" +
	"1111111111111111111111111111111111111111111111111111111111111111\n    ports: ['8080:8080']\n"

func registryProjectRequest(t *testing.T, e apidserver.TestEnv, path string, creds ...api.PutAppRegistryCredentialRequest) *httptest.ResponseRecorder {
	t.Helper()
	fields := map[string]string{"project_slug": "demo"}
	if len(creds) > 0 {
		raw, err := json.Marshal(creds)
		if err != nil {
			t.Fatal(err)
		}
		fields[api.ProjectRegistryCredentialsField] = string(raw)
	}
	req := scanAuditRegressionRequest(t, *e.Key(), filesTarGz(t, map[string]string{"compose.yaml": registryProjectCompose}), fields)
	req.URL.Path = path
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, req)
	return rec
}

// A Compose project's private image needs a credential before anything
// changes: the deploy's own (stored on the project at apply) or the
// project's; the plan names the refused image (ADR-20261205140000).
func TestProjectRegistryCredentialsDeployFlow(t *testing.T) {
	spool := t.TempDir()
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", spool)
	t.Setenv("FAAS_SPOOL_ROOT", spool)
	e := setupRegistry(t, api.PlanPro)
	checker := &fakeRegistryChecker{}
	apidserver.SetRegistryChecker(e, checker)
	store := *e.Store()
	const marker = "project-registry-password-marker"
	cred := func(registry string) api.PutAppRegistryCredentialRequest {
		return api.PutAppRegistryCredentialRequest{Registry: registry, Username: "bot", Password: marker}
	}

	rec := registryProjectRequest(t, e, "/v1/projects/scan")
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), api.CodeRegistryImageUnavailable) ||
		!strings.Contains(rec.Body.String(), `service \"web\"`) {
		t.Fatalf("plan without a credential = %d %s", rec.Code, rec.Body)
	}
	if _, err := store.ProjectBySlug(t.Context(), (*e.Acct()).ID, "demo"); err == nil {
		t.Fatal("a refused plan created the project")
	}
	if rec := registryProjectRequest(t, e, "/v1/projects", cred("https://quay.io")); rec.Code != http.StatusBadRequest {
		t.Fatalf("a credential for a registry no image uses = %d %s", rec.Code, rec.Body)
	}

	rec = registryProjectRequest(t, e, "/v1/projects", cred("https://GHCR.io/"))
	if rec.Code != http.StatusOK {
		t.Fatalf("apply with the deploy's credential = %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), marker) {
		t.Fatal("apply response leaked the password")
	}
	if got := checker.last(t); len(got.Credentials) != 1 || got.Credentials[0].Registry != "ghcr.io" || got.Credentials[0].Password != marker {
		t.Fatalf("check credentials = %+v", got.Credentials)
	}
	project, err := store.ProjectBySlug(t.Context(), (*e.Acct()).ID, "demo")
	if err != nil {
		t.Fatal(err)
	}
	row, err := store.GetProjectRegistryCredential(t.Context(), (*e.Acct()).ID, project.ID, "ghcr.io")
	if err != nil || row.Username != "bot" || len(row.PasswordEncrypted) == 0 || strings.Contains(string(row.PasswordEncrypted), marker) {
		t.Fatalf("stored credential = %+v %v", row, err)
	}

	// The next deploy sends nothing and resolves with the project's credential.
	rec = registryProjectRequest(t, e, "/v1/projects")
	if rec.Code != http.StatusOK {
		t.Fatalf("redeploy = %d %s", rec.Code, rec.Body)
	}
	if got := checker.last(t); got.ProjectID != project.ID || len(got.Images) != 1 || got.Images[0].AppID == "" {
		t.Fatalf("redeploy check = %+v", got)
	}

	path := "/v1/projects/demo/registry-credentials"
	rec = e.Do(t, http.MethodGet, path, nil, nil)
	var list api.AppRegistryCredentialListResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || list.Count != 1 ||
		list.Credentials[0].Registry != "ghcr.io" || strings.Contains(rec.Body.String(), marker) {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodPut, path, cred("https://registry.example"), nil); rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", rec.Code, rec.Body)
	}
	for _, host := range []string{"https://ghcr.io", "https://registry.example"} {
		if rec := e.Do(t, http.MethodDelete, path+"?registry="+url.QueryEscape(host), nil, nil); rec.Code != http.StatusNoContent {
			t.Fatalf("DELETE %s = %d %s", host, rec.Code, rec.Body)
		}
	}
	if rec := e.Do(t, http.MethodDelete, path+"?registry="+url.QueryEscape("https://ghcr.io"), nil, nil); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), api.CodeRegistryCredentialNotFound) {
		t.Fatalf("second DELETE = %d %s", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodGet, "/v1/projects/nope/registry-credentials", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown project = %d %s", rec.Code, rec.Body)
	}
}

// Free accounts cannot store a project's registry credential.
func TestProjectRegistryCredentialsFreePlanRefused(t *testing.T) {
	e := setupRegistry(t, api.PlanFree)
	if _, err := (*e.Store()).CreateProject(t.Context(), state.Project{AccountID: (*e.Acct()).ID, Slug: "demo"}); err != nil {
		t.Fatal(err)
	}
	rec := e.Do(t, http.MethodPut, "/v1/projects/demo/registry-credentials",
		api.PutAppRegistryCredentialRequest{Registry: "https://ghcr.io", Username: "bot", Password: "pw"}, nil)
	if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), api.CodePlanRegistryCredentialNotAllowed) {
		t.Fatalf("free PUT = %d %s", rec.Code, rec.Body)
	}
}
