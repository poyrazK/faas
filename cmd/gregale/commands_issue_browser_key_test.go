package main_test

// adr: 20261230093736

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestIssueBrowserKeyCommand(t *testing.T) {
	var created api.CreateIssueBrowserKeyRequest
	var revoked string
	keys := []api.IssueBrowserKey{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/shop/issue-browser-keys":
			_ = json.NewEncoder(w).Encode(api.ListIssueBrowserKeysResponse{Items: keys})
		case "POST /v1/apps/shop/issue-browser-keys":
			_ = json.NewDecoder(r.Body).Decode(&created)
			_ = json.NewEncoder(w).Encode(api.IssueBrowserKey{ID: "k1", Name: created.Name, Key: "gib_test", AllowedOrigins: created.AllowedOrigins})
		case "DELETE /v1/apps/shop/issue-browser-keys/k1":
			revoked = "k1"
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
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
		if got := main.CmdIssues(append([]string{"browser-key"}, append(args, "--app", "shop")...)); got != want {
			t.Fatalf("%v: exit %d, want %d: %s", args, got, want, out.String())
		}
		return out.String()
	}

	if got := run(0, "list"); !strings.Contains(got, "browser-key create --app shop") {
		t.Fatalf("empty list = %s", got)
	}
	run(1, "create")
	run(1, "revoke")
	run(1, "rotate")
	if got := run(0, "create", "--origins", "https://shop.example, https://www.shop.example"); !strings.Contains(got, "gib_test") {
		t.Fatalf("create = %s", got)
	}
	if created.Name != "browser" || !slices.Equal(created.AllowedOrigins, []string{"https://shop.example", "https://www.shop.example"}) {
		t.Fatalf("request = %+v", created)
	}
	keys = append(keys, api.IssueBrowserKey{ID: "k1", Name: "browser", Key: "gib_test"})
	if got := run(0, "list"); !strings.Contains(got, "gib_test") || !strings.Contains(got, "never used") {
		t.Fatalf("list = %s", got)
	}
	run(0, "revoke", "k1")
	if revoked != "k1" {
		t.Fatal("key was not revoked")
	}
}
