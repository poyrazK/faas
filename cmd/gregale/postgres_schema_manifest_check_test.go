package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresschema"
)

func TestPostgresSchemaCheckManifest(t *testing.T) {
	t.Run("personal", func(t *testing.T) { testPostgresSchemaCheckManifest(t, "") })
	t.Run("company", func(t *testing.T) { testPostgresSchemaCheckManifest(t, "commerce") })
}

func testPostgresSchemaCheckManifest(t *testing.T, organization string) {
	const orders = "11111111-1111-4111-8111-111111111111"
	const invoices = "22222222-2222-4222-8222-222222222222"
	const environmentID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const projectID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	var mode, requests, catalogReads, ordersReads atomic.Int32
	var competingDirectory atomic.Pointer[string]
	app := api.AppResponse{ID: "app-checkout", Slug: "checkout", ProjectID: projectID}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		path := r.URL.Path
		if organization != "" && path != "/v1/apps/checkout" {
			companyPath, scoped := strings.CutPrefix(path, "/v1/orgs/"+organization+"/")
			if !scoped {
				t.Errorf("expected a company-scoped request, got %s", path)
				w.WriteHeader(http.StatusForbidden)
				return
			}
			path = "/v1/" + companyPath
		}
		var body any
		switch path {
		case "/v1/apps":
			if organization == "" {
				body = []api.AppResponse{app}
			} else {
				body = api.OrgAppListResponse{Apps: []api.OrgAppSummary{{ID: app.ID, Slug: app.Slug, ProjectID: app.ProjectID}}}
			}
		case "/v1/apps/checkout":
			body = app
		case "/v1/projects":
			body = []api.ProjectSummaryResponse{{ID: projectID, Slug: "shop"}}
		case "/v1/projects/shop/environments/production":
			id := environmentID
			if mode.Load() == 3 {
				id = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
			}
			body = api.ProjectEnvironmentResponse{ID: id, ProjectID: projectID, Slug: "production"}
		case "/v1/postgres/databases/" + orders + "/bindings", "/v1/postgres/databases/" + invoices + "/bindings":
			id := strings.Split(path, "/")[4]
			rows := []api.ManagedPostgresBinding{{
				ID: "database-binding", AppID: app.ID, DatabaseID: id, Scope: "production", State: "ready",
			}}
			if id == orders && mode.Load() == 4 && ordersReads.Load() > 0 {
				rows = []api.ManagedPostgresBinding{}
			}
			body = api.ManagedPostgresBindingList{Items: rows}
		case "/v1/postgres/databases/" + orders + "/schema", "/v1/postgres/databases/" + invoices + "/schema":
			id := strings.Split(path, "/")[4]
			catalogReads.Add(1)
			if id == orders {
				ordersReads.Add(1)
				if dir := competingDirectory.Load(); dir != nil {
					if err := os.Mkdir(*dir, 0700); err != nil {
						t.Error(err)
					} else if err := os.WriteFile(filepath.Join(*dir, "owner.txt"), []byte("competing output"), 0600); err != nil {
						t.Error(err)
					}
				}
			}
			if id == invoices && mode.Load() == 1 {
				api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "catalog_unavailable", "Catalog unavailable", "Retry later."))
				return
			}
			body = manifestCheckCatalog(id, id == orders && (mode.Load() == 1 || mode.Load() == 2 || mode.Load() == 4))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(backend.Close)
	t.Setenv("FAAS_API", backend.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_schema_manifest_fixture")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Cleanup(main.ResetJSONOutput)
	run := func(t *testing.T, args ...string) (int, string, string) {
		t.Helper()
		main.ResetJSONOutput()
		if organization != "" {
			args = append([]string{"--org", organization}, args...)
		}
		return runCLI(t, args...)
	}
	files := t.TempDir()
	first, second, manifest := filepath.Join(files, "orders.json"), filepath.Join(files, "invoices.json"), filepath.Join(files, "manifest.json")
	for _, input := range []struct{ id, file string }{{orders, first}, {invoices, second}} {
		if exit, out, stderr := run(t, "postgres", "schema", "snapshot", input.id, "--app", app.Slug, "--scope", "production", "--out", input.file, "--json"); exit != 0 {
			t.Fatalf("snapshot exit=%d stdout=%s stderr=%s", exit, out, stderr)
		}
	}
	exit, manifestJSON, stderr := run(t, "postgres", "schema", "manifest", second, first, "--out", manifest, "--json")
	var approved api.ProjectPromotionPostgresSchemaManifest
	if exit != 0 || json.Unmarshal([]byte(manifestJSON), &approved) != nil || !approved.Valid() {
		t.Fatalf("manifest exit=%d stdout=%s stderr=%s", exit, manifestJSON, stderr)
	}
	type check struct {
		Status, Code   string
		NextAction     string `json:"next_action"`
		ManifestSHA256 string `json:"manifest_sha256"`
		Candidate      *struct {
			Status, Code            string
			ApprovedManifestSHA256  string   `json:"approved_manifest_sha256"`
			CandidateManifestSHA256 string   `json:"candidate_manifest_sha256"`
			AffectedDatabaseIDs     []string `json:"affected_database_ids"`
			ManifestPath            string   `json:"manifest_path"`
			ReviewPath              string   `json:"review_path"`
		}
		Databases []struct {
			DatabaseID   string `json:"database_id"`
			Status, Code string
			NextAction   string `json:"next_action"`
			Changes      []struct{ Action, Kind, Relation, Name string }
		}
	}
	invoke := func(t *testing.T, exit int, status, code string, inputs ...string) check {
		t.Helper()
		verb := "check-manifest"
		if status == "match" {
			verb = "compare"
		}
		args := []string{"postgres", "schema", verb, "--manifest", manifest, "--json"}
		gotExit, stdout, stderr := run(t, append(args, inputs...)...)
		var result check
		if gotExit != exit || json.Unmarshal([]byte(stdout), &result) != nil || result.Status != status || result.Code != code ||
			result.ManifestSHA256 != approved.Fingerprint() || strings.Contains(stdout, "PRIVATE_DEFINITION") {
			t.Fatalf("check exit=%d stdout=%s stderr=%s", gotExit, stdout, stderr)
		}
		return result
	}

	for _, tc := range []struct {
		name, status, code, ordersAction, invoicesAction string
		mode                                             int32
		exit, ordersChanges, reads                       int
	}{
		{"match", "match", "schema_manifest_matches_baselines", "none", "none", 0, 0, 0, 2},
		{"confirmed drift with outage", "unknown", "schema_manifest_check_incomplete", "review_drift", "retry_check", 1, 2, 3, 2},
		{"drift", "drift", "schema_manifest_drift_detected", "review_drift", "none", 2, 1, 3, 2},
		{"replaced environment", "unknown", "schema_manifest_check_incomplete", "review_bindings", "review_bindings", 3, 2, 0, 0},
		{"binding removed during read", "unknown", "schema_manifest_check_incomplete", "review_bindings", "none", 4, 2, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode.Store(tc.mode)
			catalogReads.Store(0)
			ordersReads.Store(0)
			result := invoke(t, tc.exit, tc.status, tc.code, second, first)
			if len(result.Databases) != 2 || result.Databases[0].DatabaseID != orders || result.Databases[1].DatabaseID != invoices ||
				result.Databases[0].NextAction != tc.ordersAction || result.Databases[1].NextAction != tc.invoicesAction ||
				len(result.Databases[0].Changes) != tc.ordersChanges || catalogReads.Load() != int32(tc.reads) {
				t.Fatalf("unexpected database results %+v, %d catalog reads", result.Databases, catalogReads.Load())
			}
			if tc.ordersChanges > 0 {
				changes := result.Databases[0].Changes
				if changes[0].Action != "changed" || changes[0].Name != "id" || changes[1].Action != "added" ||
					changes[1].Name != "label" || changes[2].Action != "removed" || changes[2].Kind != "index" {
					t.Fatalf("unexpected changes %+v", changes)
				}
			}
			if tc.mode == 1 && (result.Databases[0].Status != "drift" || result.Databases[1].Status != "unknown") {
				t.Fatalf("mixed results did not preserve the confirmed drift: %+v", result.Databases)
			}
		})
	}

	t.Run("candidate uses the compared catalogs", func(t *testing.T) {
		mode.Store(2)
		catalogReads.Store(0)
		output := filepath.Join(t.TempDir(), "candidate")
		original := make(map[string][]byte, 3)
		for _, path := range []string{manifest, first, second} {
			original[path] = readSchemaCandidateTestFile(t, path, 0600)
		}
		result := invoke(t, 1, "drift", "schema_manifest_drift_detected", second, first, "--candidate-dir", output)
		candidate := result.Candidate
		if catalogReads.Load() != 2 || candidate == nil || candidate.Status != "review_required" ||
			candidate.ApprovedManifestSHA256 != approved.Fingerprint() || candidate.CandidateManifestSHA256 == "" ||
			candidate.CandidateManifestSHA256 == approved.Fingerprint() || !slices.Equal(candidate.AffectedDatabaseIDs, []string{orders}) {
			t.Fatalf("candidate did not preserve the comparison identity: %+v with %d catalog reads", candidate, catalogReads.Load())
		}
		for path, expected := range original {
			if !bytes.Equal(readSchemaCandidateTestFile(t, path, 0600), expected) {
				t.Fatalf("candidate changed the approved input %s", path)
			}
		}
		snapshotDir := filepath.Join(output, "snapshots")
		for _, dir := range []string{output, snapshotDir} {
			info, err := os.Stat(dir)
			if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
				t.Fatalf("candidate directory is not private: %s, %v", dir, err)
			}
		}
		var proposed api.ProjectPromotionPostgresSchemaManifest
		manifestBytes := readSchemaCandidateTestFile(t, candidate.ManifestPath, 0600)
		if err := json.Unmarshal(manifestBytes, &proposed); err != nil || !proposed.Valid() ||
			proposed.ProjectID != approved.ProjectID || proposed.EnvironmentID != approved.EnvironmentID ||
			proposed.Fingerprint() != candidate.CandidateManifestSHA256 || len(proposed.Databases) != 2 ||
			proposed.Databases[0].DatabaseID != orders || proposed.Databases[0].SHA256 == approved.Databases[0].SHA256 ||
			proposed.Databases[1] != approved.Databases[1] {
			t.Fatalf("unexpected candidate manifest: %s, %v", manifestBytes, err)
		}
		var review check
		reviewBytes := readSchemaCandidateTestFile(t, candidate.ReviewPath, 0600)
		if err := json.Unmarshal(reviewBytes, &review); err != nil || !reflect.DeepEqual(review, result) ||
			bytes.Contains(reviewBytes, []byte("PRIVATE_DEFINITION")) {
			t.Fatalf("candidate review differs from the comparison: %s, %v", reviewBytes, err)
		}
		files := make([]string, 0, len(proposed.Databases))
		for _, database := range proposed.Databases {
			path := filepath.Join(snapshotDir, database.DatabaseID+".json")
			files = append(files, path)
			var snapshot struct {
				Target struct {
					DatabaseID    string `json:"database_id"`
					EnvironmentID string `json:"environment_id"`
				}
				Objects []postgresschema.Object
			}
			data := readSchemaCandidateTestFile(t, path, 0600)
			if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.Target.DatabaseID != database.DatabaseID ||
				snapshot.Target.EnvironmentID != environmentID || postgresschema.Digest(snapshot.Objects) != database.SHA256 {
				t.Fatalf("candidate snapshot differs from the verified digest: %s, %v", database.DatabaseID, err)
			}
			if database.DatabaseID == orders && (!bytes.Contains(data, []byte(`"name": "label"`)) ||
				bytes.Contains(data, []byte(`"definition": "bigint"`))) {
				t.Fatal("candidate snapshot lost the compared column changes")
			}
		}
		args := []string{"postgres", "schema", "compare", "--manifest", candidate.ManifestPath, "--json"}
		if code, out, stderr := run(t, append(args, files...)...); code != 0 || !strings.Contains(out, `"code": "schema_manifest_matches_baselines"`) {
			t.Fatalf("candidate could not be read by compare: %d, %s, %s", code, out, stderr)
		}
		t.Run("offline review", func(t *testing.T) {
			t.Setenv("FAAS_TOKEN", "")
			before := requests.Load()
			testPostgresSchemaOfflineReview(t, run, output, manifest, first, second, approved, proposed, orders, invoices)
			if requests.Load() != before {
				t.Fatal("offline schema review contacted the API")
			}
		})
	})

	t.Run("candidate requires a complete drift result", func(t *testing.T) {
		for _, tc := range []struct {
			mode               int32
			exit               int
			status, code, want string
		}{
			{0, 0, "match", "schema_manifest_matches_baselines", "unchanged"},
			{1, 2, "unknown", "schema_manifest_check_incomplete", "not_published"},
			{4, 2, "unknown", "schema_manifest_check_incomplete", "not_published"},
		} {
			mode.Store(tc.mode)
			ordersReads.Store(0)
			output := filepath.Join(t.TempDir(), "candidate")
			result := invoke(t, tc.exit, tc.status, tc.code, first, second, "--candidate-dir", output)
			if result.Candidate == nil || result.Candidate.Status != tc.want || result.Candidate.CandidateManifestSHA256 != "" {
				t.Fatalf("unexpected publication result: %+v", result.Candidate)
			}
			if tc.mode == 1 && (!slices.Equal(result.Candidate.AffectedDatabaseIDs, []string{orders}) || result.Databases[0].Status != "drift") {
				t.Fatalf("incomplete comparison lost known drift: %+v", result)
			}
			if _, err := os.Lstat(output); !os.IsNotExist(err) {
				t.Fatalf("comparison created an output without a complete drift result: %v", err)
			}
		}
	})

	t.Run("candidate destination conflicts preserve existing files", func(t *testing.T) {
		mode.Store(2)
		parent := t.TempDir()
		output := filepath.Join(parent, "candidate")
		competingDirectory.Store(&output)
		t.Cleanup(func() { competingDirectory.Store(nil) })
		raced := invoke(t, 2, "drift", "schema_manifest_drift_detected", first, second, "--candidate-dir", output)
		competingDirectory.Store(nil)
		if raced.Candidate == nil || raced.Candidate.Status != "not_published" || raced.Candidate.Code != "schema_candidate_write_failed" ||
			raced.Databases[0].Status != "drift" {
			t.Fatalf("destination conflict lost the comparison results: %+v", raced)
		}
		if data := readSchemaCandidateTestFile(t, filepath.Join(output, "owner.txt"), 0600); string(data) != "competing output" {
			t.Fatal("candidate publication modified the existing output")
		}
		before := requests.Load()
		invoke(t, 2, "unknown", "schema_candidate_destination_unavailable", first, second, "--candidate-dir", output)
		if requests.Load() != before {
			t.Fatal("existing candidate directory caused network reads")
		}
	})

	baseline, err := os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, from, to, code string }{
		{"digest mismatch", "bigint", "uuid", "schema_snapshot_digest_mismatch"},
		{"environment mismatch", environmentID, "dddddddd-dddd-4ddd-8ddd-dddddddddddd", "schema_snapshot_target_mismatch"},
		{"unlisted database", invoices, "33333333-3333-4333-8333-333333333333", "schema_snapshot_unexpected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "snapshot.json")
			if err := os.WriteFile(path, []byte(strings.Replace(string(baseline), tc.from, tc.to, 1)), 0600); err != nil {
				t.Fatal(err)
			}
			before := requests.Load()
			result := invoke(t, 2, "unknown", tc.code, first, path)
			if requests.Load() != before || len(result.Databases) != 0 || result.NextAction != "review_snapshots" {
				t.Fatalf("invalid local input reached live checks: %+v", result)
			}
		})
	}
	before := requests.Load()
	invoke(t, 2, "unknown", "schema_snapshot_missing", first)
	invoke(t, 2, "unknown", "schema_snapshot_duplicate", first, first)
	if requests.Load() != before {
		t.Fatal("an incomplete or duplicate snapshot set triggered an API request")
	}
}

func readSchemaCandidateTestFile(t *testing.T, path string, perm os.FileMode) []byte {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != perm {
		t.Fatalf("expected a private regular file at %s: %v", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func manifestCheckCatalog(databaseID string, drift bool) api.ManagedPostgresQueryResponse {
	objects := [][]string{
		{"schema", "", "public", ""},
		{"relation", "items", "", "r"},
		{"column", "items", "id", "bigint"},
		{"index", "items", "items_index", "PRIVATE_DEFINITION"},
	}
	if drift {
		objects[2][3] = "text"
		objects[3] = []string{"column", "items", "label", "text"}
	}
	result := api.ManagedPostgresQueryResponse{DatabaseID: databaseID, RowCount: len(objects)}
	for _, name := range []string{"kind", "relation", "name", "definition"} {
		result.Columns = append(result.Columns, api.ManagedPostgresQueryColumn{Name: name, Type: "text"})
	}
	for _, object := range objects {
		row := make([]*string, len(object))
		for i := range object {
			row[i] = &object[i]
		}
		result.Rows = append(result.Rows, row)
	}
	return result
}
