package sandboxdata_test

// adr: 20261027090013 — Service stacks through the session gateway.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func stackGuest(req sandboxproto.Request) (any, error) {
	if req.Op == sandboxproto.OpStackDown {
		return api.SandboxStack{State: "stopped", Items: []api.SandboxStackItem{}}, nil
	}
	if req.Stack != nil {
		if _, ok := req.Stack.Services["old"]; ok {
			return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "unknown op stack_up"}
		}
		if _, ok := req.Stack.Services["bad"]; ok {
			return map[string]any{"state": "private", "items": []any{}}, nil
		}
	}
	result := map[string]any{"state": "starting", "items": []any{map[string]any{"name": "api", "state": "pending", "attempt": 2, "startup_ms": 25, "env": "private-value"}}}
	if req.StackWaitMillis() > 0 {
		result["wait_outcome"] = "timeout"
	}
	if req.StackRetry != nil {
		result["replayed"] = true
		result["idempotency_key"] = "private-key"
		switch req.StackRetry.Service {
		case "bad":
			result["wait_outcome"] = "private-value"
		case "premature":
			result["state"], result["wait_outcome"] = "running", "ready"
		case "legacy":
			delete(result, "wait_outcome")
		}
	}
	return result, nil
}

func TestSandboxStackRecoveryGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/stack"
	for _, path := range []string{route + "/wait", route + "/retry"} {
		if !api.IsSandboxDataPath(path) {
			t.Fatal(path)
		}
	}
	if r := f.do(t, http.MethodGet, route+"/wait", "", nil); r.Code != 404 {
		t.Fatal(r.Code)
	}
	for _, q := range []string{"wait_ms=0", "wait_ms=-1", "wait_ms=60001", "wait_ms=x", "wait_ms=10&wait_ms=20", "unknown=42"} {
		if r := f.do(t, http.MethodGet, route+"/wait?"+q, token, nil); r.Code != 400 {
			t.Fatal(q, r.Code)
		}
	}
	for _, body := range []string{`{}`, `{"service":"api","failed":true}`, `{"service":"bad name"}`, `{"failed":true,"cmd":["x"]}`, `{"failed":true,"wait_ms":60001}`, `{"failed":true,"idempotency_key":"two words"}`} {
		if r := f.do(t, http.MethodPost, route+"/retry", token, strings.NewReader(body)); r.Code != 400 {
			t.Fatal(body, r.Code)
		}
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid recovery forwarded")
	}
	r := f.do(t, http.MethodPost, route+"/retry", token, strings.NewReader(`{"service":"api","wait_ms":90,"idempotency_key":"private-key"}`))
	if r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" || strings.Contains(r.Body.String(), "private") {
		t.Fatal(r.Code, r.Body)
	}
	req := f.vmmd.requests()[0]
	if req.Op != sandboxproto.OpStackRetry || req.StackRetry.Service != "api" || req.TimeoutMillis != placed().ExecTimeoutMaxMillis || req.MaxOutputBytes != placed().ExecOutputMaxBytes {
		t.Fatal(req)
	}
	for _, name := range []string{"bad", "legacy", "premature"} {
		rec := f.do(t, http.MethodPost, route+"/retry", token, strings.NewReader(`{"service":"`+name+`","wait_ms":100}`))
		if rec.Code != 502 || strings.Contains(rec.Body.String(), "private") {
			t.Fatal(rec.Code, rec.Body)
		}
	}
	server := httptest.NewServer(f.mux)
	defer server.Close()
	client := api.NewClient(server.URL, "account")
	out, err := client.WaitSandboxStack(t.Context(), "sbx-1", token, 500)
	if err != nil || out.WaitOutcome != "timeout" || out.Items[0].Attempt != 2 || *out.Items[0].StartupMillis != 25 {
		t.Fatal(out, err)
	}
	if calls := f.vmmd.requests(); calls[len(calls)-1].WaitMillis != 500 {
		t.Fatal(calls)
	}
	out, err = client.RetrySandboxStack(t.Context(), "sbx-1", token, api.SandboxStackRetryRequest{Failed: true, WaitMillis: 2000})
	if err != nil || !out.Replayed || out.WaitOutcome != "timeout" {
		t.Fatal(out, err)
	}
	out, err = client.StartSandboxStack(t.Context(), "sbx-1", token, api.SandboxStackRequest{WaitMillis: 2000, Services: map[string]api.SandboxStackService{"api": {SandboxServiceStartRequest: api.SandboxServiceStartRequest{Command: []string{"run"}}}}})
	if err != nil || out.WaitOutcome != "timeout" {
		t.Fatal(out, err)
	}
}

func TestSandboxStackGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/stack"
	if !api.IsSandboxDataPath(route) || f.do(t, http.MethodGet, route, "", nil).Code != 404 {
		t.Fatal("session gate")
	}
	for body, code := range map[string]int{
		`{}`: 400,
		`{"services":{"api":{"cmd":["x"],"extra":true}}}`:                400,
		`{"services":{"api":{"cmd":["x"],"depends_on":{"db":"ready"}}}}`: 400,
		`{"services":{"api":{"cmd":["x"],"timeout_ms":300001}}}`:         403,
		`{"services":{"api":{"cmd":["x"],"max_output_bytes":1048577}}}`:  403,
		`{"services":{"api":{"cmd":["x"],"readiness":{"port":2773}}}}`:   400,
	} {
		if rec := f.do(t, http.MethodPut, route, token, strings.NewReader(body)); rec.Code != code {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid requests reached guest")
	}
	body := `{"services":{"api":{"cmd":["server"],"env":{"A":"private-value"}}}}`
	rec := f.do(t, http.MethodPut, route, token, strings.NewReader(body))
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || strings.Contains(rec.Body.String(), "private") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	r := f.vmmd.requests()[0]
	if r.TimeoutMillis != placed().ExecTimeoutMaxMillis || r.MaxOutputBytes != placed().ExecOutputMaxBytes || r.Stack.Services["api"].Env["A"] != "private-value" {
		t.Fatal(r)
	}
	for name, code := range map[string]int{"bad": 502, "old": 422} {
		if rec := f.do(t, http.MethodPut, route, token, strings.NewReader(strings.Replace(body, "api", name, 1))); rec.Code != code {
			t.Fatalf("%s %d %s", name, rec.Code, rec.Body)
		}
	}
	server := httptest.NewServer(f.mux)
	defer server.Close()
	client := api.NewClient(server.URL, "account")
	req := api.SandboxStackRequest{Services: map[string]api.SandboxStackService{"api": {SandboxServiceStartRequest: api.SandboxServiceStartRequest{Command: []string{"run"}}}}}
	if _, err := client.StartSandboxStack(t.Context(), "sbx-1", token, req); err != nil {
		t.Fatal(err)
	}
	if out, err := client.GetSandboxStack(t.Context(), "sbx-1", token); err != nil || out.State != "starting" {
		t.Fatal(out, err)
	}
	if out, err := client.StopSandboxStack(t.Context(), "sbx-1", token); err != nil || out.State != "stopped" {
		t.Fatal(out, err)
	}
}
