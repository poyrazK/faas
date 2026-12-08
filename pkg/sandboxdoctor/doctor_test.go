package sandboxdoctor_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxdoctor"
)

func TestSandboxDoctorInspectsPolicyAndOnlyProbesAvailableGuests(t *testing.T) {
	const id = "11ca9703-abf4-41fb-acb0-9de7eb11ce95"
	const base = "/v1/sandboxes/" + id
	var domains []api.SandboxEgressDomain
	now := time.Now().UTC()
	for i := range 12 {
		domains = append(domains, api.SandboxEgressDomain{Domain: fmt.Sprintf("denied-%d.example", i), Refused: "policy", FirstSeen: now.Add(time.Duration(i) * time.Second)})
	}
	domains = append(domains, api.SandboxEgressDomain{Domain: "package.example", FirstSeen: now.Add(time.Minute)})

	for _, tc := range []struct {
		name, state, mode, provider string
		expiry                      time.Time
		deny                        []string
		logUnavailable              bool
		result                      api.SandboxForegroundExecResult
		wantStatus                  string
		wantHTTP                    int
		wantExec, wantReady         bool
	}{
		{name: "passive", state: "ready", mode: "web", wantReady: true},
		{name: "unauthenticated HTTPS succeeds", state: "ready", mode: "web", provider: "anthropic", wantExec: true, wantReady: true,
			result: api.SandboxForegroundExecResult{Stdout: `{"status":"reachable","http_status":401}`, Stderr: "secret-from-guest-output"}, wantStatus: "reachable", wantHTTP: 401},
		{name: "ready frozen guest", state: "frozen", mode: "web", provider: "anthropic", wantExec: true, wantReady: true,
			result: api.SandboxForegroundExecResult{Stdout: `{"status":"reachable","http_status":200}`}, wantStatus: "reachable", wantHTTP: 200},
		{name: "registry policy", state: "ready", mode: "registries", provider: "anthropic", wantStatus: "policy_denied"},
		{name: "explicit web denial", state: "ready", mode: "web", provider: "anthropic", deny: []string{"anthropic.com"}, wantStatus: "policy_denied"},
		{name: "policy fallback", state: "ready", mode: "web", provider: "anthropic", deny: []string{"anthropic.com"}, logUnavailable: true, wantStatus: "policy_denied"},
		{name: "paused", state: "paused", mode: "web", provider: "anthropic", wantStatus: "not_tested"},
		{name: "expired", state: "expired", mode: "web", provider: "anthropic", expiry: now.Add(-time.Minute), wantStatus: "not_tested"},
		{name: "expired before state refresh", state: "ready", mode: "web", provider: "anthropic", expiry: now.Add(-time.Minute), wantStatus: "not_tested"},
		{name: "DNS", state: "ready", mode: "web", provider: "anthropic", wantExec: true,
			result: api.SandboxForegroundExecResult{Stdout: `{"status":"dns_error"}`}, wantStatus: "dns_error"},
		{name: "TLS", state: "ready", mode: "web", provider: "anthropic", wantExec: true,
			result: api.SandboxForegroundExecResult{Stdout: `{"status":"tls_error"}`}, wantStatus: "tls_error"},
		{name: "timeout", state: "ready", mode: "web", provider: "anthropic", wantExec: true,
			result: api.SandboxForegroundExecResult{TimedOut: true, ExitCode: 137}, wantStatus: "timeout"},
		{name: "untrusted result", state: "ready", mode: "web", provider: "anthropic", wantExec: true,
			result: api.SandboxForegroundExecResult{Stdout: `{"status":"secret-from-guest-output","http_status":401}`}, wantStatus: "not_tested"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			expires := tc.expiry
			if expires.IsZero() {
				expires = now.Add(time.Hour)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				wantAuth := "Bearer account-credential"
				if r.URL.Path == base+"/exec" {
					wantAuth = "Bearer session-credential"
				}
				if r.Header.Get("Authorization") != wantAuth {
					t.Error("incorrect credential scope")
				}
				switch {
				case r.Method == http.MethodGet && r.URL.Path == base:
					sb := api.Sandbox{ID: id, State: tc.state, Token: "session-credential", ExpiresAt: expires, Preset: "claude-code",
						Network: api.SandboxNetwork{Mode: tc.mode, Deny: tc.deny}}
					if tc.state == "expired" {
						sb.Outcome = &api.SandboxOutcome{Code: "expired", Message: "lifetime reached"}
					}
					_ = json.NewEncoder(w).Encode(sb)
				case r.Method == http.MethodGet && r.URL.Path == base+"/egress":
					if tc.logUnavailable {
						http.NotFound(w, r)
						return
					}
					_ = json.NewEncoder(w).Encode(api.SandboxEgress{SandboxID: id, Mode: tc.mode, Domains: domains,
						SandboxEgressPolicy: api.SandboxEgressPolicy{Deny: tc.deny}})
				case r.Method == http.MethodPost && r.URL.Path == base+"/exec":
					calls.Add(1)
					var req struct {
						Command []string `json:"cmd"`
						Timeout int      `json:"timeout_ms"`
						Env     any      `json:"env"`
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Command) != 7 || req.Command[6] != "api.anthropic.com" || req.Env != nil || req.Timeout != 8000 {
						t.Errorf("unexpected probe invocation: %v", err)
					}
					_ = json.NewEncoder(w).Encode(tc.result)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			report, err := sandboxdoctor.Inspect(t.Context(), api.NewClient(server.URL, "account-credential"), id, tc.provider)
			if err != nil || report.Ready() != tc.wantReady || (calls.Load() == 1) != tc.wantExec || calls.Load() > 1 {
				t.Fatalf("report readiness %v, exec calls %d, error %v", report.Ready(), calls.Load(), err)
			}
			if report.Session.ID != id || report.Session.State != tc.state || !report.Session.ExpiresAt.Equal(expires) ||
				report.Egress.LogAvailable == tc.logUnavailable || report.Egress.Mode != tc.mode || !reflect.DeepEqual(report.Egress.Deny, tc.deny) {
				t.Fatalf("session or egress were lost: %+v", report)
			}
			if tc.state == "expired" && (report.Session.Outcome == nil || report.Session.Outcome.Code != "expired") {
				t.Fatalf("missing recorded outcome: %+v", report.Session)
			}
			if !tc.logUnavailable && (len(report.Egress.RecentDenials) != 10 || report.Egress.RecentDenials[0].Domain != "denied-11.example") {
				t.Fatalf("denial history was not bounded or ordered: %+v", report.Egress.RecentDenials)
			}
			if tc.provider == "" && report.Probe != nil {
				t.Fatal("doctor unexpectedly returned a provider probe")
			}
			if tc.provider != "" && (report.Probe == nil || report.Probe.Status != tc.wantStatus || report.Probe.HTTPStatus != tc.wantHTTP) {
				t.Fatalf("probe result %+v, want %s HTTP %d", report.Probe, tc.wantStatus, tc.wantHTTP)
			}
			raw, _ := json.Marshal(report)
			for _, secret := range []string{"account-credential", "session-credential", "secret-from-guest-output"} {
				if strings.Contains(string(raw), secret) {
					t.Error("report exposed a credential or raw guest output")
				}
			}
		})
	}
}
