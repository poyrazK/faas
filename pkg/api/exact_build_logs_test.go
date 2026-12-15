package api_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestStreamDeploymentBuildLogsRequiresIdentity(t *testing.T) {
	const deployment = "11111111-1111-4111-8111-111111111111"
	const build = "22222222-2222-4222-8222-222222222222"
	for _, tc := range []struct {
		name   string
		header string
	}{
		{"confirmed", build},
		{"legacy server", ""},
		{"another build", "33333333-3333-4333-8333-333333333333"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query := r.URL.Query()
				if r.URL.Path != "/v1/deployments/"+deployment+"/logs" ||
					query.Get("build_id") != build || query.Get("follow") != "0" || query.Get("limit") != "13" {
					t.Errorf("unexpected build log request: %s", r.URL)
				}
				if tc.header != "" {
					w.Header().Set(api.DeploymentBuildLogsIDHeader, tc.header)
				}
				_, _ = io.WriteString(w, "event: end\ndata: {}\n\n")
			}))
			defer server.Close()
			body, err := api.NewClient(server.URL, "").StreamDeploymentBuildLogs(t.Context(), deployment, build, 13)
			if body != nil {
				defer body.Close()
			}
			if tc.header != build {
				if err == nil || body != nil {
					t.Fatal("API response without the exact build identity exposed a log stream")
				}
				return
			}
			if err != nil || body == nil {
				t.Fatalf("confirmed log stream = %v, %v", body, err)
			}
			payload, err := io.ReadAll(body)
			if err != nil || !strings.Contains(string(payload), "event: end") {
				t.Fatalf("log stream = %q, %v", payload, err)
			}
		})
	}
}
