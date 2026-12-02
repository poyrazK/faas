package main_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeAuthLookup struct {
	bindings map[string][]api.ManagedPostgresBinding
	apps     []api.AppResponse
}

func (f fakeAuthLookup) ListManagedPostgresBindings(_ context.Context, id string) (api.ManagedPostgresBindingList, error) {
	return api.ManagedPostgresBindingList{Items: f.bindings[id]}, nil
}

func (f fakeAuthLookup) ListManagedPostgresDatabases(context.Context) (api.ManagedPostgresDatabaseList, error) {
	var out api.ManagedPostgresDatabaseList
	for id := range f.bindings {
		out.Items = append(out.Items, api.ManagedPostgresDatabase{ID: id})
	}
	return out, nil
}

func (f fakeAuthLookup) ListApps(context.Context) ([]api.AppResponse, error) { return f.apps, nil }

func authBinding(app, access, state string) api.ManagedPostgresBinding {
	return api.ManagedPostgresBinding{AppID: app, Access: access, State: state}
}

func TestDefaultDataAPIAuthAppChoosesWithoutGuessing(t *testing.T) {
	apps := []api.AppResponse{{ID: "a1", Slug: "shop-auth"}, {ID: "a2", Slug: "blog-auth"}, {ID: "x", Slug: "web"}}
	cases := []struct {
		name     string
		bindings map[string][]api.ManagedPostgresBinding
		want     string
		err      string
	}{
		{"same database wins over the account", map[string][]api.ManagedPostgresBinding{
			"db":    {authBinding("a1", "auth", "ready"), authBinding("x", "data_api", "ready")},
			"other": {authBinding("a2", "auth", "ready")},
		}, "shop-auth", ""},
		{"only Auth app on another database", map[string][]api.ManagedPostgresBinding{
			"db":    {authBinding("x", "data_api", "ready")},
			"other": {authBinding("a2", "auth", "ready")},
		}, "blog-auth", ""},
		{"several on the account are listed", map[string][]api.ManagedPostgresBinding{
			"db": nil, "o1": {authBinding("a1", "auth", "ready")}, "o2": {authBinding("a2", "auth", "provisioning")},
		}, "", "blog-auth, shop-auth"},
		{"several on the database are listed", map[string][]api.ManagedPostgresBinding{
			"db": {authBinding("a1", "auth", "ready"), authBinding("a2", "auth", "ready")},
		}, "", "this database"},
		{"removed bindings do not count", map[string][]api.ManagedPostgresBinding{
			"db": {authBinding("a1", "auth", "deleted"), authBinding("a2", "auth", "deleting"), authBinding("a2", "auth", "failed")},
		}, "", "gregale auth create"},
		{"none", map[string][]api.ManagedPostgresBinding{"db": nil}, "", "--issuer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := main.DefaultDataAPIAuthApp(context.Background(), fakeAuthLookup{bindings: tc.bindings, apps: apps}, "db")
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("got %q, %v; want error containing %q", got, err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// Without --auth or issuer flags, create resolves the database's Auth app
// and continues; with Auth dark, the issuer flags stay required.
func TestDataAPICreateDefaultsToTheAuthApp(t *testing.T) {
	main.ResetJSONOut(t)
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "")
	if code := main.CmdDataAPI([]string{"create", "notes-data", "--database", "db"}); code == 0 {
		t.Fatal("create accepted no verifier while Auth is dark")
	}
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	t.Setenv("HOME", t.TempDir())
	lookedUp, continued := false, false
	authIssuerServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/postgres/databases":
			main.WriteJSONTest(w, map[string]any{"items": []any{map[string]any{"id": "db-1", "name": "db", "state": "ready", "region": "us"}}})
		case r.Method == "GET" && r.URL.Path == "/v1/postgres/databases/db-1/bindings":
			main.WriteJSONTest(w, map[string]any{"items": []any{map[string]any{"app_id": "auth-app", "access": "auth", "state": "ready"}}})
		case r.Method == "GET" && r.URL.Path == "/v1/apps":
			lookedUp = true
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"id": "auth-app", "slug": "shop-auth"}})
		case r.URL.Path == "/v1/postgres/capabilities" || (r.Method == "POST" && r.URL.Path == "/v1/apps"):
			// Stop once the verifier is chosen; the rest of create is
			// covered by the Data API create tests.
			continued = true
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			return false
		}
		return true
	})
	_ = main.CmdDataAPI([]string{"create", "notes-data", "--database", "db"})
	if !lookedUp || !continued {
		t.Fatalf("lookedUp=%v continued=%v: create did not resolve the Auth app and continue", lookedUp, continued)
	}
}
