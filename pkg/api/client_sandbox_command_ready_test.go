package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxCommandReadyResultValidation(t *testing.T) {
	const handle = "c0123456789abcdef"
	check := api.SandboxCommandReadyRequest{Port: 3000, Path: "/health"}
	for name, mutate := range map[string]func(*api.SandboxCommandReadyResult){
		"other command":         func(r *api.SandboxCommandReadyResult) { r.Handle = "c123456789abcdef0" },
		"other port":            func(r *api.SandboxCommandReadyResult) { r.Port++ },
		"wrong status":          func(r *api.SandboxCommandReadyResult) { r.LastStatus = 503 },
		"missing status":        func(r *api.SandboxCommandReadyResult) { r.LastStatus = 0 },
		"no attempt":            func(r *api.SandboxCommandReadyResult) { r.Attempts = 0 },
		"negative time":         func(r *api.SandboxCommandReadyResult) { r.ElapsedMillis = -1 },
		"contradictory exit":    func(r *api.SandboxCommandReadyResult) { r.ExitCode = new(int) },
		"contradictory timeout": func(r *api.SandboxCommandReadyResult) { r.Reason = "timeout" },
		"untrusted diagnostic": func(r *api.SandboxCommandReadyResult) {
			r.Ready, r.Reason, r.LastStatus, r.LastError = false, "timeout", 0, "raw transport error"
		},
	} {
		t.Run(name, func(t *testing.T) {
			answer := api.SandboxCommandReadyResult{Handle: handle, Port: 3000, Reason: "ready", Ready: true, Attempts: 1, LastStatus: 200}
			mutate(&answer)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/sandboxes/sbx-1/exec/"+handle+"/ready" ||
					r.Header.Get("Authorization") != "Bearer session-token" || r.Header.Get("Idempotency-Key") != "" {
					t.Errorf("unexpected readiness request %s %s", r.Method, r.URL)
				}
				_ = json.NewEncoder(w).Encode(answer)
			}))
			defer server.Close()
			client := api.NewClient(server.URL, "account-token")
			out, err := client.WaitSandboxCommandReady(t.Context(), "sbx-1", "session-token", handle, check)
			if err == nil || out.Ready {
				t.Fatalf("accepted invalid result %+v", out)
			}
		})
	}
}
