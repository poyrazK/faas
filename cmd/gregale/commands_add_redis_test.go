package main_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// TestCmdAddRedis pins `gregale add redis`: it writes the caches: entry, and
// for an app that exists also creates and binds the cache as a manifest
// binding; for an app not deployed yet it only writes the entry, which the
// first deploy applies (ADR-20261116192126 amendment 3).
func TestCmdAddRedis(t *testing.T) {
	for _, appExists := range []bool{true, false} {
		t.Run(map[bool]string{true: "existing app", false: "new app"}[appExists], func(t *testing.T) {
			var calls []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				body, _ := io.ReadAll(r.Body)
				calls = append(calls, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(body)))
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/web" && appExists:
					_, _ = w.Write([]byte(`{"id":"app-1","slug":"web"}`))
				case r.Method == http.MethodPost && r.URL.Path == "/v1/redis":
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"name":"sessions","memory_mb":64}`))
				case r.Method == http.MethodPost && r.URL.Path == "/v1/redis/sessions/bindings":
					_, _ = w.Write([]byte(`{"cache":"sessions","app":"web","env_key":"REDIS_URL"}`))
				default:
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"status":404,"code":"not_found","title":"Not found"}`))
				}
			}))
			defer srv.Close()
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			dir := t.TempDir()
			main.WithCwd(t, dir)
			var out bytes.Buffer
			code := main.CaptureStdoutSwap(t, &out, func() int {
				return main.CmdAdd([]string{"redis", "sessions", "--app", "web", "--memory", "64"})
			})
			if code != 0 {
				t.Fatalf("exit = %d\n%s", code, out.String())
			}
			saved, err := os.ReadFile(filepath.Join(dir, "gregale.yaml"))
			if err != nil || string(saved) != "caches:\n  - cache: sessions\n    create:\n      memory: 64\n" {
				t.Fatalf("gregale.yaml = %q, %v", saved, err)
			}
			created := slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "POST /v1/redis {") })
			bound := slices.ContainsFunc(calls, func(c string) bool {
				return strings.HasPrefix(c, "POST /v1/redis/sessions/bindings") && strings.Contains(c, `"source":"manifest"`)
			})
			if created != appExists || bound != appExists {
				t.Fatalf("created = %v bound = %v, want %v; calls %q", created, bound, appExists, calls)
			}
			if !appExists && !strings.Contains(out.String(), "creates sessions and sets REDIS_URL") {
				t.Fatalf("stdout = %q", out.String())
			}
		})
	}
}
