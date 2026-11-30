package main_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestCreateOrFetchApp_ExistingHealthPath(t *testing.T) {
	tests := []struct {
		name     string
		current  string
		declared string
		want     *string // nil: no PATCH
	}{
		{"changed", "/gradio_api/info", "/healthz", strPtr("/healthz")},
		{"unchanged", "/healthz", "/healthz", nil},
		{"default equals declared", "", "/healthz", nil},
		{"not declared keeps app value", "/gradio_api/info", "", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var patch *api.UpdateAppRequest
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				app := api.AppResponse{ID: "a", Slug: "existing"}
				app.Manifest.HealthPath = tc.current
				if r.Method == http.MethodPatch {
					patch = &api.UpdateAppRequest{}
					_ = json.NewDecoder(r.Body).Decode(patch)
				}
				_ = json.NewEncoder(w).Encode(app)
			}))
			defer srv.Close()
			c := main.NewClient(srv.URL, "fp_live_x")
			req := api.CreateAppRequest{Slug: "existing", HealthPath: tc.declared}
			if err := main.CreateOrFetchApp(context.Background(), c, req, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.want == nil && patch != nil:
				t.Fatalf("unexpected PATCH: %+v", patch)
			case tc.want != nil && (patch == nil || patch.HealthPath == nil || *patch.HealthPath != *tc.want):
				t.Fatalf("PATCH = %+v, want health_path %q", patch, *tc.want)
			}
		})
	}
}

func strPtr(s string) *string { return &s }

func TestDeclaredHealthPath(t *testing.T) {
	express := `{"dependencies":{"express":"4"}}`
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"declared in gregale.yaml", map[string]string{"package.json": express, "gregale.yaml": "hosting:\n  health: /ready-check\n"}, "/ready-check"},
		{"inferred from source", map[string]string{"package.json": express, "index.js": "app.get('/healthz', h)"}, ""},
		{"nothing named", map[string]string{"package.json": express}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := main.DeclaredHealthPath(dir); got != tc.want {
				t.Fatalf("DeclaredHealthPath = %q, want %q", got, tc.want)
			}
		})
	}
}
