package sandboxdata_test

// adr: 20261027090013 — Command resource limits through the session gateway.

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxCommandLimitsGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/exec"
	for _, body := range []string{
		`{"cmd":"dev","limits":{}}`, `{"cmd":"dev","limits":{"memory_mb":-1}}`,
		`{"cmd":"dev","limits":{"pids":1,"cpu":42}}`, `{"cmd":"dev","limits":{"pids":5},"run_as":"root"}`,
	} {
		if rec := f.do(t, "POST", route, token, strings.NewReader(body)); rec.Code != 400 {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid limits reached the guest")
	}
	want := api.SandboxCommandLimits{CPUMillicores: 500, MemoryMB: 256, PIDs: 64}
	if rec := f.do(t, "POST", route, token, strings.NewReader(`{"cmd":"dev","limits":{"cpu_millicores":500,"memory_mb":256,"pids":64}}`)); rec.Code != 200 {
		t.Fatalf("foreground: %d %s", rec.Code, rec.Body)
	}
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	client := api.NewClient(srv.URL, "account")
	if _, err := client.StartSandboxCommand(t.Context(), "sbx-1", token, api.SandboxCommandStartRequest{Command: []string{"dev"}, IdempotencyKey: "limited", Limits: &want}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.StartSandboxService(t.Context(), "sbx-1", token, "api", api.SandboxServiceStartRequest{Command: []string{"dev"}, Limits: &want}); err != nil {
		t.Fatal(err)
	}
	rec := f.do(t, "POST", route, token, strings.NewReader(`{"cmd":["old"],"background":true,"idempotency_key":"key","limits":{"cpu_millicores":500,"memory_mb":256,"pids":64}}`))
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "command limits") {
		t.Fatalf("legacy guest: %d %s", rec.Code, rec.Body)
	}
	reqs := f.vmmd.requests()
	if len(reqs) != 4 {
		t.Fatalf("expected four starts with no fallback, got %d", len(reqs))
	}
	for _, r := range reqs {
		if r.Limits == nil || *r.Limits != want {
			t.Errorf("%s received %+v", r.Op, r.Limits)
		}
	}
}
