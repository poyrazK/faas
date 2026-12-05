package main_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// Prod hunt r89, rechecked on rc.391 and rc.394: in a fresh checkout whose
// gregale.yaml names the project (project: {name: X}) and no link is saved,
// `deploy --project` failed with "linked to project X, which has multiple or
// no workloads; pass --app" before any request, and deploy rejects --app.
func TestDeployProjectNamedByManifestWithoutLink(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"gregale.yaml":     "project:\n  name: r89proj\n",
		"app.py":           "print('hi')\n",
		"Procfile":         "web: python app.py\n",
		"requirements.txt": "\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_TOKEN", "test")
	main.WithResetJSONOutput(t, false)
	var mu sync.Mutex
	var slugs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/projects/scan" && r.ParseMultipartForm(32<<20) == nil {
			mu.Lock()
			slugs = append(slugs, r.FormValue("project_slug"))
			mu.Unlock()
		}
		if r.URL.Path == "/v1/account" {
			main.WriteJSONTest(w, api.AccountResponse{Plan: string(api.PlanPro)})
			return
		}
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "test stub"))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	_, restoreOut := main.CaptureStdout(t)
	stderr, restoreErr := main.CaptureStderr(t)
	main.Run([]string{"deploy", "--project", "--dry-run", "--path", dir})
	restoreErr()
	restoreOut()
	if got := stderr.String(); strings.Contains(got, "multiple or no workloads") {
		t.Fatalf("project named by gregale.yaml refused: %s", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(slugs) == 0 || slugs[0] != "r89proj" {
		t.Fatalf("project scan slugs = %v, want r89proj; stderr:\n%s", slugs, stderr.String())
	}
}
