package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestBuildCacheCommands(t *testing.T) {
	cleared := false
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/build-cache", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.BuildCache{Bytes: 1 << 30, LimitBytes: 25 << 30, Entries: 12, IdleDays: 14, WindowDays: 30, Hits: 3, Misses: 1, SavedMS: 90_000})
	})
	mux.HandleFunc("DELETE /v1/build-cache", func(w http.ResponseWriter, _ *http.Request) {
		cleared = true
		_ = json.NewEncoder(w).Encode(api.BuildCacheCleared{Entries: 12})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")

	if code, out, errOut := runCLI(t, "build-cache", "status"); code != 0 || !strings.Contains(out, "75% (3 of 4)") || !strings.Contains(out, "1m30s") {
		t.Fatalf("status: %d %s %s", code, out, errOut)
	}
	for tool, want := range map[string]string{
		"turborepo": "TURBO_API=" + srv.URL + "/v1/build-cache/turbo\n",
		"nx":        "SERVER=" + srv.URL + "/v1/build-cache/nx\n",
		"go":        `GOCACHEPROG="gregale build cache go"`,
		"sccache":   "ENDPOINT=" + srv.URL + "/v1/build-cache/sccache\n",
		"ccache":    srv.URL + "/v1/build-cache/ccache|bearer-token=$KEY",
		"gradle":    `uri("` + srv.URL + `/v1/build-cache/gradle/")`,
		"bazel":     "--remote_cache=" + srv.URL + "/v1/build-cache/bazel ",
	} {
		if code, out, errOut := runCLI(t, "build-cache", "setup", tool); code != 0 || !strings.Contains(out, want) || strings.Contains(out, "fp_live_x") {
			t.Errorf("setup %s: %d %s %s", tool, code, out, errOut)
		}
	}
	if code, _, _ := runCLI(t, "build-cache", "setup", "make"); code == 0 {
		t.Error("set up an unknown tool")
	}
	if code, _, _ := runCLI(t, "build-cache", "clear"); code == 0 || cleared {
		t.Fatal("cleared without --yes")
	}
	if code, out, errOut := runCLI(t, "build-cache", "clear", "--yes"); code != 0 || !cleared || !strings.Contains(out, "12 entries") {
		t.Fatalf("clear: %d %s %s", code, out, errOut)
	}
}
