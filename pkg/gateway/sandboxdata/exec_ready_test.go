package sandboxdata_test

// adr: 20261027090013 — Command readiness through the session gateway.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const readyHandle = "c0123456789abcdef"

func readyGuest(req sandboxproto.Request) (any, error) {
	out := api.SandboxCommandReadyResult{Handle: req.Handle, Port: req.Ready.Port, Attempts: 1}
	switch req.Ready.Path {
	case "/old":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "the request is not valid JSON"}
	case "/missing":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "unknown command"}
	case "/busy":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeLimit, Message: "too many waits"}
	case "/timeout":
		out.Reason, out.LastStatus, out.LastError = "timeout", 503, "unexpected_status"
	case "/exited":
		out.Reason, out.ExitCode = "exited", new(int)
	case "/invalid":
		out.Reason, out.Ready, out.LastStatus = "ready", true, 503
	case "/extra":
		return map[string]any{"ready": true, "handle": req.Handle, "port": req.Ready.Port, "attempts": 1,
			"last_status": 200, "reason": "ready", "body": "private-data"}, nil
	default:
		out.Reason, out.Ready, out.LastStatus = "ready", true, req.Ready.ExpectedStatus
	}
	return out, nil
}

func TestSandboxCommandReadyClient(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	c := api.NewClient(srv.URL, "account-token")
	claims := placed()
	claims.ExecTimeoutMaxMillis = 5000
	token := f.token(t, claims)
	req := api.SandboxCommandReadyRequest{Port: 3000}
	run := func() (api.SandboxCommandReadyResult, error) {
		return c.WaitSandboxCommandReady(t.Context(), "sbx-1", token, readyHandle, req)
	}
	tcp, err := run()
	if err != nil || !tcp.Ready || tcp.LastStatus != 0 {
		t.Fatalf("TCP %+v: %v", tcp, err)
	}
	req.Path, req.ExpectedStatus, req.TimeoutMillis = "/health", 204, 800
	httpResult, err := run()
	if err != nil || !httpResult.Ready || httpResult.LastStatus != 204 {
		t.Fatalf("HTTP %+v: %v", httpResult, err)
	}
	req.Path, req.ExpectedStatus = "/timeout", 0
	timeout, err := run()
	if err != nil || timeout.Ready || timeout.LastStatus != 503 || timeout.LastError != "unexpected_status" {
		t.Fatalf("timeout %+v: %v", timeout, err)
	}
	req.Path = "/exited"
	exit, err := run()
	if err != nil || exit.Ready || exit.ExitCode == nil || *exit.ExitCode != 0 {
		t.Fatalf("exit %+v: %v", exit, err)
	}
	req.Path = "//host"
	if _, err := run(); err == nil {
		t.Fatal("accepted a host")
	}
	calls := f.vmmd.requests()
	if len(calls) != 4 || calls[0].Handle != readyHandle || calls[0].Ready.TimeoutMillis != 5000 ||
		calls[1].Ready.TimeoutMillis != 800 || calls[1].Ready.Path != "/health" || calls[2].Ready.ExpectedStatus != 200 {
		t.Fatalf("unexpected calls %+v", calls)
	}
}

func TestSandboxCommandReadyRoute(t *testing.T) {
	f := newFixture(t)
	claims := placed()
	claims.ExecTimeoutMaxMillis = 3000
	token := f.token(t, claims)
	const route = "/v1/sandboxes/sbx-1/exec/" + readyHandle + "/ready"
	const valid = `{"port":3000}`
	for _, body := range []string{"null", "{}", valid + valid, `{"port":3000,"host":"localhost"}`,
		`{"port":2773}`, `{"port":3000,"path":"//host"}`, `{"port":3000,"expected_status":200}`,
		`{"port":3000,"timeout_ms":60001}`} {
		if r := f.do(t, http.MethodPost, route, token, strings.NewReader(body)); r.Code != 400 {
			t.Errorf("%q: %d %s", body, r.Code, r.Body)
		}
	}
	for _, test := range []struct {
		route, token, body string
		code               int
	}{
		{route, "", valid, 404}, {route + "?port=3000", token, valid, 400},
		{strings.Replace(route, readyHandle, "invalid", 1), token, valid, 400},
		{route, token, `{"port":3000,"timeout_ms":3001}`, 403},
	} {
		if rec := f.do(t, http.MethodPost, test.route, test.token, strings.NewReader(test.body)); rec.Code != test.code {
			t.Errorf("%s: got %d %s", test.route, rec.Code, rec.Body)
		}
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid check reached guest")
	}
	for path, code := range map[string]int{"old": 422, "missing": 404, "busy": 429, "invalid": 502, "extra": 200} {
		body := `{"port":3000,"path":"/` + path + `"}`
		r := f.do(t, http.MethodPost, route, token, strings.NewReader(body))
		if r.Code != code || r.Header().Get("Cache-Control") != "no-store" || strings.Contains(r.Body.String(), "private-data") {
			t.Errorf("path %q: %d %s", path, r.Code, r.Body)
		}
	}
	if len(f.vmmd.requests()) != 5 {
		t.Fatal("unexpected retry or fallback")
	}
}
