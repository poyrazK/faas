package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// TestCreateInProject checks `--project` on the commands that create their
// own app: the new app is created in the project, so the project's full
// environment clones copy it (ADR-590), and a resume never moves an app that
// is outside the project.
func TestCreateInProject(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	const database = "00000000-0000-0000-0000-000000000001"
	auth := func(extra ...string) int {
		return main.CmdAuth(append([]string{"create", "shop-auth", "--database", database, "--site-url", "https://shop.example.com"}, extra...))
	}
	dataAPI := func(extra ...string) int {
		return main.CmdDataAPICreate(append([]string{"shop-api", "--database", database, "--issuer", "https://issuer.example",
			"--jwks-url", "https://issuer.example/jwks.json", "--audience", "shop"}, extra...))
	}
	for _, tc := range []struct {
		name          string
		run           func(...string) int
		args          []string
		existing      map[string]any // the resumed app
		wantProjectID string         // the create request's project_id
		wantCreate    bool
		wantStderr    string
	}{
		{name: "auth-in-project", run: auth, args: []string{"--project", "shop"}, wantCreate: true, wantProjectID: "p1"},
		{name: "auth-standalone", run: auth, wantCreate: true},
		{name: "auth-unknown-project", run: auth, args: []string{"--project", "nope"}, wantStderr: "Could not resolve the project"},
		{name: "auth-resume-outside", run: auth, args: []string{"--project", "shop", "--resume"},
			existing: map[string]any{"id": "a1", "slug": "shop-auth", "type": "app"}, wantStderr: "does not move an app"},
		{name: "auth-resume-other-project", run: auth, args: []string{"--project", "shop", "--resume"},
			existing: map[string]any{"id": "a1", "slug": "shop-auth", "type": "app", "project_id": "p2"}, wantStderr: "in another project"},
		{name: "data-api-in-project", run: dataAPI, args: []string{"--project", "shop"}, wantCreate: true, wantProjectID: "p1"},
		{name: "data-api-unknown-project", run: dataAPI, args: []string{"--project", "nope"}, wantStderr: "Could not resolve the project"},
		{name: "data-api-resume-outside", run: dataAPI, args: []string{"--project", "shop", "--resume"},
			existing: map[string]any{"id": "a2", "slug": "shop-api", "type": "app"}, wantStderr: "does not move an app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main.ResetJSONOut(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("FAAS_TOKEN", "test-token")
			t.Chdir(t.TempDir())
			creates, bindings := 0, 0
			projectID := "unset"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/shop":
					main.WriteJSONTest(w, map[string]any{"id": "p1", "slug": "shop"})
				case r.Method == http.MethodGet && r.URL.Path == "/v1/postgres/databases":
					main.WriteJSONTest(w, api.ManagedPostgresDatabaseList{Items: []api.ManagedPostgresDatabase{{ID: database, Region: "us-east-1", State: "ready"}}})
				case r.Method == http.MethodGet && r.URL.Path == "/v1/postgres/capabilities":
					main.WriteJSONTest(w, map[string]any{"region": "us-east-1", "credential_access": []string{"data_api", "auth", "read_write"}})
				case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/apps/") && tc.existing != nil:
					main.WriteJSONTest(w, tc.existing)
				case r.Method == http.MethodPost && r.URL.Path == "/v1/apps":
					var body api.CreateAppRequest
					_ = json.NewDecoder(r.Body).Decode(&body)
					creates++
					projectID = body.ProjectID
					// Stop here: only the request matters.
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte(`{"title":"stop","status":409,"code":"conflict"}`))
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bindings"):
					bindings++
					http.Error(w, "unexpected", http.StatusInternalServerError)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			var stderr bytes.Buffer
			previous := *main.OsStderr
			*main.OsStderr = &stderr
			t.Cleanup(func() { *main.OsStderr = previous })
			if code := tc.run(tc.args...); code == 0 {
				t.Fatal("command succeeded against a server that stops it")
			}
			if (creates == 1) != tc.wantCreate || creates > 1 {
				t.Fatalf("app creates = %d, want create %v (stderr %q)", creates, tc.wantCreate, stderr.String())
			}
			if tc.wantCreate && projectID != tc.wantProjectID {
				t.Fatalf("create request project_id = %q, want %q", projectID, tc.wantProjectID)
			}
			if bindings != 0 {
				t.Fatalf("a refused command still bound the database (%d)", bindings)
			}
			if tc.wantStderr != "" && !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.wantStderr)
			}
		})
	}
}
