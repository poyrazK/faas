package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentTelemetry(t *testing.T) {
	request, body := "", ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		request, body = r.Method+" "+r.URL.Path, string(raw)
		d := api.AgentTelemetryDestination{Name: "honeycomb", Endpoint: "https://api.honeycomb.io", Enabled: true,
			DroppedTotal: 2, LastError: "the endpoint answered 401\x1b[31m"}
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(api.AgentTelemetryList{Destinations: []api.AgentTelemetryDestination{d}})
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			_ = json.NewEncoder(w).Encode(d)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")

	for _, tc := range []struct{ args, request, body string }{
		{"create honeycomb --preset honeycomb --secret obs/KEY", "POST /v1/agent-telemetry", `{"name":"honeycomb","preset":"honeycomb","secret":"obs/KEY"}`},
		{"create own --endpoint https://otel.example.com --header X-Team:a --content", "POST /v1/agent-telemetry",
			`{"name":"own","endpoint":"https://otel.example.com","headers":{"X-Team":"a"},"include_content":true}`},
		{"update honeycomb --no-content --disable", "PATCH /v1/agent-telemetry/honeycomb", `{"include_content":false,"enabled":false}`},
		{"delete honeycomb", "DELETE /v1/agent-telemetry/honeycomb", ""},
	} {
		code, out := runAgentRuns(t, append([]string{"agent", "telemetry"}, strings.Fields(tc.args)...)...)
		if code != 0 || request != tc.request || strings.TrimSpace(body) != tc.body {
			t.Errorf("%s: exit %d, sent %s %s\n%s", tc.args, code, request, body, out)
		}
	}

	code, out := runAgentRuns(t, "agent", "telemetry", "list")
	if code != 0 || !strings.Contains(out, "failing") || !strings.Contains(out, "answered 401") || !strings.Contains(out, "dropped: 2 runs") || strings.Contains(out, "\x1b") {
		t.Errorf("exit %d:\n%q", code, out)
	}

	// Refused before a request is made.
	for _, args := range []string{"create x", "create x --preset nope --secret obs/KEY", "create x --preset langfuse --secret obs/KEY",
		"create x --preset honeycomb --endpoint https://a.example --secret obs/KEY", "update x", "update x --enable --disable"} {
		request = ""
		if code, _ := runAgentRuns(t, append([]string{"agent", "telemetry"}, strings.Fields(args)...)...); code == 0 || request != "" {
			t.Errorf("%s: exit %d, sent %q", args, code, request)
		}
	}
}
