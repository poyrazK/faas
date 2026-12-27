package main_test

// adr: 20261226103000 §1 — `gregale sandbox telemetry` reads headers from a
// file or stdin (never an argument), never prints them, and changes, lists
// and deletes destinations.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxTelemetryCommands(t *testing.T) {
	var method, path, body string
	serveSandboxTelemetry(t, &method, &path, &body)
	dir := t.TempDir()
	headers, bad := filepath.Join(dir, "headers.txt"), filepath.Join(dir, "bad.txt")
	for file, text := range map[string]string{headers: "# token\nAuthorization: Basic c2VjcmV0:x\n\n", bad: "Authorization Basic c2VjcmV0\n"} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		args string
		code int
		want string // the request, or empty when none may be sent
	}{
		{"add", "add grafana --endpoint https://otlp.example.com --headers-file " + headers, 0,
			`POST /v1/sandbox-telemetry {"name":"grafana","endpoint":"https://otlp.example.com","headers":{"Authorization":"Basic c2VjcmV0:x"}}`},
		{"add metrics only", "add c --endpoint https://otel.example.com --signal metrics", 0,
			`POST /v1/sandbox-telemetry {"name":"c","endpoint":"https://otel.example.com","signals":["metrics"]}`},
		{"add without endpoint", "add grafana", 1, ""},
		{"add with bad headers", "add grafana --endpoint https://otlp.example.com --headers-file " + bad, 1, ""},
		{"list", "list", 0, "GET /v1/sandbox-telemetry "},
		{"disable", "update grafana --disable", 0, `PATCH /v1/sandbox-telemetry/grafana {"enabled":false}`},
		{"enable", "update grafana --enable", 0, `PATCH /v1/sandbox-telemetry/grafana {"enabled":true}`},
		{"no headers", "update grafana --no-headers", 0, `PATCH /v1/sandbox-telemetry/grafana {"headers":{}}`},
		{"nothing to change", "update grafana", 1, ""},
		{"both", "update grafana --enable --disable", 1, ""},
		{"rm", "rm grafana", 0, "DELETE /v1/sandbox-telemetry/grafana "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			method, path, body = "", "", ""
			out, restoreOut := main.CaptureStdout(t)
			errOut, restoreErr := main.CaptureStderr(t)
			code := main.Run(append([]string{"sandbox", "telemetry"}, strings.Fields(tc.args)...))
			restoreErr()
			restoreOut()
			got := strings.TrimSuffix(method+" "+path+" "+strings.TrimSpace(body), "\n")
			if tc.want == "" {
				got = strings.TrimSpace(got)
			}
			if code != tc.code || got != tc.want {
				t.Errorf("exit %d, sent %q, want %d, %q\n%s%s", code, got, tc.code, tc.want, out.String(), errOut.String())
			}
			if strings.Contains(out.String()+errOut.String(), "c2VjcmV0") {
				t.Errorf("a header value was printed: %s%s", out.String(), errOut.String())
			}
			if tc.name == "list" && (!strings.Contains(out.String(), "503") || !strings.Contains(out.String(), "dropped: 4")) {
				t.Errorf("list = %s", out.String())
			}
		})
	}
}

// serveSandboxTelemetry fakes the destination routes and records the last
// request.
func serveSandboxTelemetry(t *testing.T, method, path, body *string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		*method, *path, *body = r.Method, r.URL.Path, string(raw)
		sent := time.Now()
		d := api.SandboxTelemetryDestination{Name: "grafana", Endpoint: "https://otlp.example.com", Signals: []string{"metrics", "logs"}, Enabled: true,
			HeaderNames: []string{"Authorization"}, FailingSince: &sent, LastSuccessAt: &sent, LastError: "/v1/logs: the endpoint answered 503", DroppedTotal: 4}
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(api.SandboxTelemetryList{Destinations: []api.SandboxTelemetryDestination{d}})
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(d)
		case http.MethodPatch:
			_ = json.NewEncoder(w).Encode(d)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	t.Setenv("FAAS_API", srv.URL)
}

func TestSandboxTelemetryJSON(t *testing.T) {
	var method, path, body string
	serveSandboxTelemetry(t, &method, &path, &body)
	for _, args := range [][]string{{"list"}, {"add", "grafana", "--endpoint", "https://otlp.example.com"}, {"update", "grafana", "--enable"}} {
		out, restore := main.CaptureStdout(t)
		code := main.Run(append(append([]string{"sandbox-telemetry"}, args...), "--json"))
		restore()
		var got api.SandboxTelemetryDestination
		if err := json.Unmarshal(out.Bytes(), &got); code != 0 || err != nil || got.Name != "grafana" || got.DroppedTotal != 4 {
			t.Errorf("%v: exit %d, %v\n%s", args, code, err, out)
		}
	}
}
