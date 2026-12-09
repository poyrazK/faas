package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func TestDataAPIImportRefusesBadArguments(t *testing.T) {
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	for _, args := range [][]string{
		{"import", "shop-data", "orders"},
		{"import", "shop-data", "orders", "rows.txt"},
		{"import", "shop-data", "bad-name", "rows.csv"},
		{"import", "shop-data", "a.b.c", "rows.csv"},
		{"import", "shop-data", "orders", "rows.csv", "--dry-run", "--resume"},
		{"import", "shop-data", "orders", "rows.json", "--resume"},
		{"import", "shop-data", "orders", "rows.csv", "--upsert-on", "id;drop"},
		{"import", "shop-data", "orders", "rows.csv", "--as", "u1", "--migration-app", "migrator"},
		{"import", "shop-data", "orders", "rows.csv", "--format", "xml"},
	} {
		if code := main.CmdDataAPI(args); code == 0 {
			t.Errorf("%v was accepted", args)
		}
	}
}

// --as sends the file's rows through the Data API as the subject, with the
// server key from the environment, and records progress so --resume skips
// what committed.
func TestDataAPIImportAsSubjectSendsRowsThroughTheAPI(t *testing.T) {
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	var mu sync.Mutex
	var bodies []string
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/apps/shop-data":
			main.WriteJSONTest(w, map[string]any{"id": "a1", "slug": "shop-data", "type": "app", "url": server.URL})
		case r.Method == "POST" && r.URL.Path == "/rest/v1/notes":
			if r.Header.Get("Authorization") != "Bearer gdsk_test" || r.Header.Get("X-Gregale-Subject") != "user-1" || r.Header.Get("Content-Profile") != "api" {
				t.Errorf("headers = %v", r.Header)
			}
			var rows []map[string]any
			_ = json.NewDecoder(r.Body).Decode(&rows)
			// A refused row refuses its whole request, as in one transaction.
			for _, row := range rows {
				if row["body"] == "bad" {
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"code":"42501","message":"new row violates row-level security policy"}`))
					return
				}
			}
			for _, row := range rows {
				bodies = append(bodies, row["body"].(string))
			}
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	file := filepath.Join(t.TempDir(), "notes.ndjson")
	if err := os.WriteFile(file, []byte(`{"id":1,"body":"a"}`+"\n"+`{"id":2,"body":"bad"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, restore := main.CaptureStdout(t)
	defer restore()

	if code := main.CmdDataAPI([]string{"import", "shop-data", "notes", file, "--as", "user-1"}); code == 0 {
		t.Fatal("an import without a server key ran")
	}
	t.Setenv("GREGALE_DATA_API_SERVER_KEY", "gdsk_test")
	if code := main.CmdDataAPI([]string{"import", "shop-data", "notes", file, "--as", "user-1"}); code != 1 {
		t.Fatalf("refused row: exit %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "lines 1–2 [42501]") || !strings.Contains(out.String(), "Stopped at line 1. 0 rows before it are committed") {
		t.Fatalf("refusal output: %s", out.String())
	}
	// One batch holds both rows, so nothing committed; fix and resume.
	if err := os.WriteFile(file, []byte(`{"id":1,"body":"a"}`+"\n"+`{"id":2,"body":"b"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := main.CmdDataAPI([]string{"import", "shop-data", "notes", file, "--as", "user-1", "--resume"}); code != 0 {
		t.Fatalf("resume: exit %d: %s", code, out.String())
	}
	if strings.Join(bodies, ",") != "a,b" || !strings.Contains(out.String(), "Imported 2 rows into api.notes (as user-1, 1 batches)") {
		t.Fatalf("bodies = %v output = %s", bodies, out.String())
	}
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(file), ".*gregale-import*"))
	if len(matches) != 0 {
		t.Fatalf("a finished import left its progress file: %v", matches)
	}
}
