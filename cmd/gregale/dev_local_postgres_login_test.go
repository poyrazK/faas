package main_test

// adr: 20261203140817

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// dev --local takes a local login on the session's database, sets both
// database keys to a loopback relay, and revokes the login when it stops.
// An apid without the route makes it fall back to the app-task read.
func TestDevLocalPostgresLocalLogin(t *testing.T) {
	const workspace = "0123456789abcdef0123456789abcdef"
	pg := api.DevPostgresResponse{Name: "dev-app", EnvironmentKey: "DATABASE_URL", BindingState: "ready"}
	t.Run("login", func(t *testing.T) {
		var mu sync.Mutex
		var revoked []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/v1/dev/sessions/shop/postgres/local-logins":
				var req api.DevPostgresLocalLoginRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.WorkspaceID != workspace {
					t.Errorf("request = %+v %v", req, err)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(api.DevPostgresLocalLoginResponse{
					ID: "login-1", ExpiresAt: time.Now().Add(time.Hour),
					DatabaseURL:          "postgres://rw:secret-rw@db.example.test:5432/app?sslmode=require",
					MigrationDatabaseURL: "postgres://mig:secret-mig@db.example.test:5432/app?sslmode=require",
				})
			case r.Method == http.MethodDelete && r.URL.Path == "/v1/dev/sessions/shop/postgres/local-logins/login-1":
				if r.URL.Query().Get("workspace_id") != workspace {
					t.Errorf("revoke without the workspace: %s", r.URL.RawQuery)
				}
				mu.Lock()
				revoked = append(revoked, "login-1")
				mu.Unlock()
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		used, env, notes, cleanup := main.AttachPostgresLocalLoginForTest(t.Context(), api.NewClient(srv.URL, "test"), "shop", workspace, pg)
		if !used {
			t.Fatalf("local login not used: %v", notes)
		}
		for key, user := range map[string]string{"DATABASE_URL": "rw", "MIGRATION_DATABASE_URL": "mig"} {
			if !strings.HasPrefix(env[key], "postgresql://"+user+":") || !strings.Contains(env[key], "@127.0.0.1:") {
				t.Fatalf("%s = %q, want a loopback URL for %s", key, env[key], user)
			}
		}
		cleanup()
		mu.Lock()
		defer mu.Unlock()
		if len(revoked) != 1 {
			t.Fatalf("revoked = %v, want the login revoked on stop", revoked)
		}
	})
	t.Run("older apid falls back", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}))
		defer srv.Close()
		used, env, notes, _ := main.AttachPostgresLocalLoginForTest(t.Context(), api.NewClient(srv.URL, "test"), "shop", workspace, pg)
		if used || len(env) != 0 || len(notes) != 0 {
			t.Fatalf("used=%v env=%v notes=%v, want a silent fallback", used, env, notes)
		}
	})
}

func TestDevComposeDataOnlyRefusesDeployFlags(t *testing.T) {
	if err := main.DevComposeDataOnlyConflictsForTest(false, false, "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := main.DevComposeDataOnlyConflictsForTest(false, true, "", "", "", false, "", ""); err == nil || !strings.Contains(err.Error(), "--watch") {
		t.Fatalf("--watch = %v", err)
	}
	if err := main.DevComposeDataOnlyConflictsForTest(false, false, "", "", "npm run seed", false, "", ""); err == nil || !strings.Contains(err.Error(), "--postgres-seed") {
		t.Fatalf("--postgres-seed = %v", err)
	}
	if err := main.DevComposeDataOnlyConflictsForTest(false, false, "", "", "", false, "/src/.env", ""); err == nil || !strings.Contains(err.Error(), "--env-file") {
		t.Fatalf("--env-file = %v", err)
	}
}
