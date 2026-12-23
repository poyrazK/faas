package main_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func TestMCPConnectionLimitVerb(t *testing.T) {
	main.SetupCLIRegression(t)
	enableEveryCLIFeature(t)
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/agent-connections/") {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			requests = append(requests, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
			mu.Unlock()
		}
		_, _ = io.WriteString(w, "{}")
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", main.TestAPIKey('a'))
	for _, tc := range []struct{ args, want string }{
		{"limit get key", "GET /v1/agent-connections/key/limits"},
		{"limit get --self --json", "GET /v1/agent-connections/self/limits"},
		{"limit set key --resume", `PUT /v1/agent-connections/key/limits {"resume":true}`},
		{"limits key --sandboxes 3", `PUT /v1/agent-connections/key/limits {"sandboxes":3}`},
		{"limit get key --default", ""},
		{"limit get key --resume", ""},
		{"limit get key --sandboxes 3", ""},
		{"limit get key --run-sandboxes default", ""},
		{"limit get key --writes-per-minute 1", ""},
		{"limit set key", ""},
		{"limit set key --resume=false", ""},
	} {
		t.Run(tc.args, func(t *testing.T) {
			code, _, stderr := runCLI(t, strings.Fields("mcp connection "+tc.args)...)
			mu.Lock()
			defer mu.Unlock()
			defer func() { requests = nil }()
			if tc.want == "" {
				if code == 0 || len(requests) != 0 || !strings.Contains(stderr, "limit "+strings.Fields(tc.args)[1]) {
					t.Fatalf("expected a local usage error, got %d %q, requests %q", code, stderr, requests)
				}
			} else if code != 0 || !slices.Equal(requests, []string{tc.want}) {
				t.Fatalf("exit %d %q, requests %q, want %q", code, stderr, requests, tc.want)
			}
		})
	}
}
