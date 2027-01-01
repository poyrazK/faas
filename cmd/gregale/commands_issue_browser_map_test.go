package main_test

// adr: 20261230093736

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestIssueBrowserMapCommand(t *testing.T) {
	const deployment = "0b8f8a52-6f0e-4d0c-9f3c-0a1b2c3d4e5f"
	var uploads []api.PublishIssueBrowserSourceMapsRequest
	deleted := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/v1/apps/shop/deployments/"+deployment+"/issue-browser-source-maps" {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		switch r.Method {
		case http.MethodPut:
			var in api.PublishIssueBrowserSourceMapsRequest
			_ = json.NewDecoder(r.Body).Decode(&in)
			uploads = append(uploads, in)
		case http.MethodDelete:
			deleted = true
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(api.ListIssueBrowserSourceMapsResponse{Items: []api.IssueBrowserSourceMapInfo{{Path: "/static/a.js", BundleSHA256: strings.Repeat("a", 64), SizeBytes: 2048}}})
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	previousOut, previousJSON := (*main.OsStdout), (*main.JsonOutput)
	var out bytes.Buffer
	(*main.OsStdout), (*main.JsonOutput) = &out, false
	t.Cleanup(func() { (*main.OsStdout), (*main.JsonOutput) = previousOut, previousJSON })
	run := func(want int, args ...string) string {
		t.Helper()
		out.Reset()
		if got := main.CmdIssues(append([]string{"browser-map"}, append(args, "--app", "shop", "--deployment", deployment)...)); got != want {
			t.Fatalf("%v: exit %d, want %d: %s", args, got, want, out.String())
		}
		return out.String()
	}
	dir := t.TempDir()
	run(1, "publish")
	run(1, "publish", "--directory", dir) // no script has a map
	const sourceMap = `{"version":3,"sources":["../src/a.ts"],"sourcesContent":["const secret = 1"],"names":[],"mappings":"AAAA"}`
	for name, content := range map[string]string{
		"a.js":                  "a()\n//# sourceMappingURL=maps/a.js.map\n",
		"maps/a.js.map":         sourceMap,
		"chunks/b.js":           "b()",
		"chunks/b.js.map":       sourceMap,
		"polyfill.js":           "c()",
		"node_modules/x.js":     "d()",
		"node_modules/x.js.map": sourceMap,
	} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run(1, "publish", "--directory", dir, "--url-prefix", "static")
	if len(uploads) != 0 {
		t.Fatal("a refused command uploaded maps")
	}
	if got := run(0, "publish", "--directory", dir, "--url-prefix", "/static/"); !strings.Contains(got, "2 browser source maps") {
		t.Fatalf("publish = %s", got)
	}
	if len(uploads) != 1 || len(uploads[0].Maps) != 2 || uploads[0].Maps[0].Path != "/static/a.js" || uploads[0].Maps[1].Path != "/static/chunks/b.js" ||
		len(uploads[0].Maps[0].BundleSHA256) != 64 || strings.Contains(string(uploads[0].Maps[0].Map), "secret") {
		t.Fatalf("uploads = %+v", uploads)
	}
	if got := run(0, "list"); !strings.Contains(got, "/static/a.js  2 KiB") {
		t.Fatalf("list = %s", got)
	}
	if run(0, "delete"); !deleted {
		t.Fatal("nothing was deleted")
	}
}
