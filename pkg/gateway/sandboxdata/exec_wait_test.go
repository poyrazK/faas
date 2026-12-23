package sandboxdata_test

// adr: 20261027090013 — Waiting for output or exit through the session gateway.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxExecWaitRoute(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const prefix = "/v1/sandboxes/sbx-1/exec/"
	const handle = "c0123456789abcdef"
	const base = prefix + handle
	const query = "?stdout_offset=8&stderr_offset=3&max_bytes=1024"
	const wait = "&wait_for=output&wait_ms=30000"
	for _, bad := range []string{"wait_for=exit", "wait_ms=1", "wait_for=&wait_ms=1", "wait_for=output&wait_ms=",
		"wait_for=bad&wait_ms=1", "wait_for=exit&wait_ms=-1", "wait_for=output&wait_ms=0", "wait_for=exit&wait_ms=45001",
		"wait_for=output&wait_ms=1.5", "wait_for=exit&wait_ms=1&wait_ms=2", "wait_for=exit&wait_for=output&wait_ms=1",
		"wait_for=%zz&wait_ms=100", "wait_for=output&wait_ms=10&stdout_offset=-1"} {
		if rec := f.do(t, http.MethodGet, base+"?"+bad, token, nil); rec.Code != 400 {
			t.Errorf("accepted %q: %d %s", bad, rec.Code, rec.Body)
		}
	}
	if rec := f.do(t, http.MethodGet, base+query+wait, "", nil); rec.Code != 404 || len(f.vmmd.requests()) != 0 {
		t.Fatalf("invalid request reached guest or bypassed authentication: %d", rec.Code)
	}
	for _, tc := range []struct {
		path, mode string
		code       int
	}{
		{base + query, "", 200},
		{base + query + wait, "output", 200},
		{base + query + "&wait_for=exit&wait_ms=45000", "exit", 200},
		{prefix + "caaaaaaaaaaaaaaaa" + query + wait, "", 200},
		{prefix + "cbbbbbbbbbbbbbbbb" + query + wait, "", 404},
		{prefix + "ccccccccccccccccc" + query + wait, "", 429},
	} {
		rec := f.do(t, http.MethodGet, tc.path, token, nil)
		if rec.Code != tc.code || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%q: %d %s", tc.path, rec.Code, rec.Body)
		}
		if tc.code == 200 {
			var out sandboxproto.ExecOutput
			if json.Unmarshal(rec.Body.Bytes(), &out) != nil || !out.Running || out.WaitedFor != tc.mode || out.StdoutOffset != 8 || out.StderrOffset != 3 {
				t.Errorf("%q: unexpected result %s", tc.path, rec.Body)
			}
		}
	}
	calls := f.vmmd.requests()
	if len(calls) != 7 || calls[0].WaitMillis != 0 || calls[1].WaitMillis != 30000 || calls[2].WaitMillis != 45000 ||
		calls[3].WaitFor != "output" || calls[4].WaitMillis != 0 || calls[4].WaitFor != "" {
		t.Fatalf("unexpected fallback or wait duration: %+v", calls)
	}
	for _, req := range calls {
		if req.Op != sandboxproto.OpExecOutput || req.MaxBytes != 1024 || req.StdoutOffset != 8 || req.StderrOffset != 3 {
			t.Errorf("lost output bounds: %+v", req)
		}
	}
}
