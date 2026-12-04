package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261128195037 §1.6: GET .../config/versions lists an environment's
// configuration versions newest first, each with the keys it changed from
// the version before it, honours ?limit and refuses an out-of-range one.
func TestListProjectEnvironmentConfigVersionsHTTP(t *testing.T) {
	server, store, account, project, _ := apidserver.NewProjectLifecycleFixture(t)
	ctx := t.Context()
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"}); err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{`{"LOG_LEVEL":"info"}`, `{"LOG_LEVEL":"debug","REGION":"us"}`, `{"REGION":"us"}`} {
		values, hash, err := api.NormalizeProjectEnvironmentConfig(json.RawMessage(doc))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateProjectEnvironmentConfigVersion(ctx, state.ProjectEnvironmentConfig{
			AccountID: account.ID, ProjectID: project.ID, EnvironmentSlug: "staging", ConfigHash: hash, Values: values,
		}); err != nil {
			t.Fatal(err)
		}
	}
	token, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(ctx, account.ID, hash, "config-history", []string{api.ScopeAppsRead}); err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	const base = "/v1/projects/shop/environments/staging/config/versions"

	tests := []struct {
		name     string
		path     string
		wantCode int
		want     [][]string // per version, newest first: "kind key"
	}{
		{name: "all", path: base, wantCode: http.StatusOK, want: [][]string{
			{"removed LOG_LEVEL"}, {"changed LOG_LEVEL", "added REGION"}, {"added LOG_LEVEL"}}},
		{name: "limited oldest still diffs against its predecessor", path: base + "?limit=2", wantCode: http.StatusOK, want: [][]string{
			{"removed LOG_LEVEL"}, {"changed LOG_LEVEL", "added REGION"}}},
		{name: "limit zero", path: base + "?limit=0", wantCode: http.StatusBadRequest},
		{name: "limit above max", path: base + "?limit=101", wantCode: http.StatusBadRequest},
		{name: "missing environment", path: "/v1/projects/shop/environments/preview/config/versions", wantCode: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := get(tt.path)
			if w.Code != tt.wantCode {
				t.Fatalf("status %d, want %d: %s", w.Code, tt.wantCode, w.Body)
			}
			if tt.wantCode != http.StatusOK {
				return
			}
			var out api.ProjectEnvironmentConfigVersionsResponse
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if out.ProjectSlug != "shop" || out.Environment != "staging" || len(out.Versions) != len(tt.want) {
				t.Fatalf("response = %+v", out)
			}
			for i, v := range out.Versions {
				if v.Version != int64(3-i) || !api.ValidProjectEnvironmentConfigHash(v.ConfigHash) || v.CreatedAt == "" {
					t.Fatalf("version %d = %+v", i, v)
				}
				if len(v.Changes) != len(tt.want[i]) {
					t.Fatalf("v%d changes = %+v, want %v", v.Version, v.Changes, tt.want[i])
				}
				for j, c := range v.Changes {
					if c.Kind+" "+c.Key != tt.want[i][j] {
						t.Fatalf("v%d changes = %+v, want %v", v.Version, v.Changes, tt.want[i])
					}
				}
			}
		})
	}
}
