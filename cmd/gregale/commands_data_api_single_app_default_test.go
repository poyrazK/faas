package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// ADR-20261129120500: --separate-migrations, --read-only and --migrations
// are exclusive where they contradict each other.
func TestDataAPICreateRejectsContradictoryMigrationFlags(t *testing.T) {
	resetJSONOut(t)
	base := []string{"create", "notes-data", "--database", "db", "--issuer", "https://issuer.example", "--jwks-url", "https://issuer.example/jwks", "--audience", "notes"}
	for _, extra := range [][]string{
		{"--separate-migrations", "--migrations", "migrations"},
		{"--read-only", "--migrations", "migrations"},
	} {
		if code := cmdDataAPI(append(append([]string{}, base...), extra...)); code == 0 {
			t.Fatalf("create accepted %v", extra)
		}
	}
}

// deploy, run from a directory holding Gregale migrations/, ships them only
// to a single-app API (one holding the migration credential) and never with
// --runtime-only. Another service's migrations/ (no release.mjs) or a
// data-api.json naming another app is not this API's.
func TestDataAPIDeployShipsLocalMigrationsToSingleAppAPIs(t *testing.T) {
	for _, tc := range []struct {
		name          string
		migrationBind bool
		args          []string
		noRelease     bool
		project       string
		want          bool
	}{
		{name: "single-app", migrationBind: true, want: true},
		{name: "two-app", migrationBind: false, want: false},
		{name: "runtime-only", migrationBind: true, args: []string{"--runtime-only"}, want: false},
		{name: "another service's migrations", migrationBind: true, noRelease: true, want: false},
		{name: "this app's project", migrationBind: true, project: `{"migrate":{"command":["gregale","data-api","deploy","notes-data"]}}`, want: true},
		{name: "another app's project", migrationBind: true, project: `{"migrate":{"command":["gregale","data-api","deploy","billing-data"]}}`, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetJSONOut(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("FAAS_TOKEN", "test-token")
			dir := t.TempDir()
			t.Chdir(dir)
			if err := os.MkdirAll(filepath.Join(dir, "migrations", "sql"), 0o755); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{"migrations/release.mjs": "// release\n", "migrations/sql/0001_init.sql": "SELECT 1;\n"}
			if tc.noRelease {
				delete(files, "migrations/release.mjs")
			}
			if tc.project != "" {
				files["data-api.json"] = tc.project
			}
			for name, body := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var dockerfile, source int32
			base := zeroConfigDeployServer(t, "notes-data", &dockerfile, &source, nil)
			defer base.Close()
			served := servedDataAPIRuntime(t, "served-by-the-control-plane")
			var uploaded map[string]string
			var keys []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "GET" && r.URL.Path == "/v1/apps/notes-data/data-api/runtime":
					writeJSONTest(w, served)
				case r.Method == "GET" && r.URL.Path == "/v1/apps/notes-data/postgres-bindings":
					items := []api.AppPostgresBinding{{Database: "db", Scope: api.DefaultEnvScope, EnvironmentKey: "DATABASE_URL", Access: "data_api", State: "ready"}}
					if tc.migrationBind {
						items = append(items, api.AppPostgresBinding{Database: "db", Scope: api.DefaultEnvScope, EnvironmentKey: dataAPIMigrationEnv, Access: "migration", State: "ready"})
					}
					writeJSONTest(w, api.AppPostgresBindingList{Items: items})
				case r.Method == "PATCH" && r.URL.Path == "/v1/apps/notes-data":
					writeJSONTest(w, map[string]any{"id": "a1", "slug": "notes-data", "type": "app"})
				case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/deployments"):
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					uploaded = uploadedSourceFiles(t, r.Header.Get("Content-Type"), body)
					keys = append(keys, r.Header.Get("Idempotency-Key"))
					r.Body = io.NopCloser(strings.NewReader(string(body)))
					base.Config.Handler.ServeHTTP(w, r)
				default:
					base.Config.Handler.ServeHTTP(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			if code := cmdDataAPI(append([]string{"deploy", "notes-data"}, tc.args...)); code != 0 {
				t.Fatal("deploy failed", code)
			}
			_, shipped := uploaded["data-api/migrations/sql/0001_init.sql"]
			if shipped != tc.want {
				t.Fatalf("migrations shipped=%v want %v (files %d)", shipped, tc.want, len(uploaded))
			}
			if tc.want && !strings.Contains(uploaded["data-api/Procfile"], "release: node migrations/release.mjs") {
				t.Fatalf("Procfile lacks the release task: %q", uploaded["data-api/Procfile"])
			}
			// The same project deployed again (say after gregale add ai
			// changed only env) is a new deploy, not a replay of the first.
			if code := cmdDataAPI(append([]string{"deploy", "notes-data"}, tc.args...)); code != 0 {
				t.Fatal("second deploy failed", code)
			}
			if len(keys) != 2 || keys[0] == "" || keys[0] == keys[1] {
				t.Fatalf("deploy Idempotency-Keys = %q, want two distinct keys", keys)
			}
		})
	}
}
