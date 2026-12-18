package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresSchemaCommand(t *testing.T) {
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const dbPath = "/v1/postgres/databases/" + databaseID
	const environmentID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const projectID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	var catalogMode, catalogReads atomic.Int32
	var replacedEnvironment, differentManifest atomic.Bool
	dbCatalog := func() api.ManagedPostgresQueryResponse {
		objects := [][]string{
			{"schema", "", "public", ""},
			{"relation", "orders", "", "r"},
			{"column", "orders", "id", "bigint NOT NULL (position 1)"},
			{"primary_key", "orders", "orders_pkey", "PRIMARY KEY (id)"},
			{"index", "orders", "orders_idx", "CREATE INDEX orders_idx ON public.orders USING btree (id)"},
		}
		switch catalogMode.Load() {
		case 1:
			slices.Reverse(objects)
		case 2:
			objects[2][3] = "text NOT NULL (position 1)"
			objects = append(objects[:4], []string{"column", "orders", "label", "text (position 2)"})
		}
		result := api.ManagedPostgresQueryResponse{DatabaseID: databaseID, RowCount: len(objects), Truncated: catalogMode.Load() == 3}
		for _, name := range []string{"kind", "relation", "name", "definition"} {
			result.Columns = append(result.Columns, api.ManagedPostgresQueryColumn{Name: name, Type: "text"})
		}
		for _, object := range objects {
			values := make([]*string, len(object))
			for i := range object {
				values[i] = &object[i]
			}
			result.Rows = append(result.Rows, values)
		}
		return result
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body any
		switch r.URL.Path {
		case "/v1/apps/checkout":
			body = api.AppResponse{ID: "app-checkout", Slug: "checkout", ProjectID: projectID}
		case "/v1/projects":
			body = []api.ProjectSummaryResponse{{ID: projectID, Slug: "shop"}}
		case "/v1/projects/shop/environments/production":
			id := environmentID
			if replacedEnvironment.Load() {
				id = "replacement-environment"
			}
			body = api.ProjectEnvironmentResponse{ID: id, ProjectID: projectID, Slug: "production"}
		case dbPath + "/bindings":
			body = api.ManagedPostgresBindingList{Items: []api.ManagedPostgresBinding{{
				ID: "binding-orders", AppID: "app-checkout", DatabaseID: databaseID, Scope: "production", State: "ready",
			}}}
		case dbPath + "/schema":
			catalogReads.Add(1)
			body = dbCatalog()
		case "/v1/projects/shop/environments/production/promotion-preview":
			var manifest api.ProjectPromotionPostgresSchemaManifest
			query := r.URL.Query()
			if query.Get("from") != "staging" || json.Unmarshal([]byte(query.Get("postgres_schema_baselines")), &manifest) != nil ||
				!manifest.Valid() || manifest.EnvironmentID != environmentID || manifest.Databases[0].DatabaseID != databaseID {
				t.Errorf("preview did not receive the scoped schema manifest")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if differentManifest.Load() {
				// This verdict covers the same database inventory with a different baseline.
				manifest.Databases[0].SHA256 = strings.Repeat("f", 64)
			}
			body = api.ProjectEnvironmentPromotionPreviewResponse{
				CanPromote: true, PromotionToken: "test-promotion-token", PostgresSchema: &api.ProjectPromotionPostgresSchemaGate{
					ManifestSHA256: manifest.Fingerprint(),
					Status:         "match", Code: "postgres_schema_matches_baselines", NextStep: "Continue with the normal promotion.",
					Databases: []api.ProjectPromotionPostgresSchemaRow{{DatabaseID: databaseID, Status: "match", Code: "postgres_schema_matches_baseline"}},
				},
			}
		default:
			t.Errorf("unexpected read %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	baseline := filepath.Join(t.TempDir(), "approved-schema.json")
	invoke := func(verb, flag string, exit int, status, code string) postgresSchemaResult {
		t.Helper()
		resetJSONOut(t)
		out, stderr, restore := swapIO(t)
		defer restore()
		got := Run([]string{"postgres", "schema", verb, databaseID, "--app", "checkout", "--scope", "production", flag, baseline, "--json"})
		var result postgresSchemaResult
		if got != exit || json.Unmarshal(out.Bytes(), &result) != nil || result.Status != status || result.Code != code {
			t.Fatalf("exit=%d output=%s stderr=%s", got, out.String(), stderr())
		}
		return result
	}
	invoke("snapshot", "--out", 0, "captured", "schema_snapshot_saved")
	saved, err := readPostgresSchemaSnapshot(baseline)
	if err != nil || saved.Target.EnvironmentID != environmentID || len(saved.Objects) != 4 {
		t.Fatalf("unexpected baseline %+v %v", saved, err)
	}
	info, err := os.Stat(baseline)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("baseline permissions %v %v", info, err)
	}
	manifestPath := filepath.Join(filepath.Dir(baseline), "postgres-schema.json")
	func() {
		resetJSONOut(t)
		out, stderr, restore := swapIO(t)
		defer restore()
		if code := Run([]string{"postgres", "schema", "manifest", baseline, "--out", manifestPath, "--json"}); code != 0 {
			t.Fatalf("manifest exit=%d stdout=%s stderr=%s", code, out.String(), stderr())
		}
		if strings.Contains(out.String(), "CREATE INDEX") {
			t.Fatalf("manifest disclosed catalog definitions: %s", out.String())
		}
	}()
	manifest, err := readPromotionPostgresSchemaManifest(manifestPath)
	if err != nil || manifest.EnvironmentID != environmentID || manifest.ProjectID != projectID ||
		len(manifest.Databases) != 1 || manifest.Databases[0].DatabaseID != databaseID {
		t.Fatalf("invalid schema manifest %+v: %v", manifest, err)
	}
	func() {
		resetJSONOut(t)
		out, stderr, restore := swapIO(t)
		defer restore()
		code := Run([]string{"environment", "preview", "shop", "--from", "staging", "--to", "production",
			"--postgres-schema-baselines", manifestPath, "--json"})
		var preview api.ProjectEnvironmentPromotionPreviewResponse
		if code != 0 || json.Unmarshal(out.Bytes(), &preview) != nil || !preview.CanPromote || !preview.PostgresSchema.Matches(*manifest) {
			t.Fatalf("schema preview exit=%d stdout=%s stderr=%s", code, out.String(), stderr())
		}
	}()
	t.Run("preview rejects a verdict for a different baseline", func(t *testing.T) {
		differentManifest.Store(true)
		defer differentManifest.Store(false)
		resetJSONOut(t)
		out, stderr, restore := swapIO(t)
		defer restore()
		code := Run([]string{"environment", "preview", "shop", "--from", "staging", "--to", "production",
			"--postgres-schema-baselines", manifestPath, "--json"})
		var preview api.ProjectEnvironmentPromotionPreviewResponse
		if code != 1 || json.Unmarshal(out.Bytes(), &preview) != nil || preview.CanPromote || preview.PromotionToken != "" ||
			preview.PostgresSchema == nil || preview.PostgresSchema.Code != "postgres_schema_verdict_unavailable" {
			t.Fatalf("schema preview exit=%d stdout=%s stderr=%s", code, out.String(), stderr())
		}
	})
	invoke("snapshot", "--out", 2, "unknown", "schema_snapshot_path_unavailable")
	if catalogReads.Load() != 1 {
		t.Fatal("an existing baseline caused another catalog read")
	}
	catalogMode.Store(1)
	invoke("check", "--baseline", 0, "match", "schema_matches_baseline")
	catalogMode.Store(2)
	drift := invoke("check", "--baseline", 1, "drift", "schema_drift_detected")
	if len(drift.Changes) != 3 || drift.Changes[0].Action != "changed" ||
		drift.Changes[1].Action != "added" || drift.Changes[2].Action != "removed" {
		t.Fatalf("unexpected changes %+v", drift.Changes)
	}
	catalogMode.Store(3)
	invoke("check", "--baseline", 2, "unknown", "schema_catalog_incomplete")
	replacedEnvironment.Store(true)
	before := catalogReads.Load()
	invoke("check", "--baseline", 2, "unknown", "schema_baseline_target_mismatch")
	if catalogReads.Load() != before {
		t.Fatal("a mismatched baseline caused a catalog read")
	}
}
