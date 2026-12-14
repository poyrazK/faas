//go:build metal

// adr: 20261214102716 §3–§5 — a browser session started with request rules
// blocks the preset's resource types and sets a header on matching requests
// before they leave; a live request_rules action replaces the list, after
// which a mock answers in the browser without the request reaching the
// server; the guest counts each rule's hits.
package fcvm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// sandboxRulesServer serves, on 127.0.0.1:8772 in the guest, /page (an
// image and a fetch of /api that writes the answer into the title), and
// /seen, what the server received: image and API hits and the last API
// request's X-Test header.
const sandboxRulesServer = `cat > /tmp/rules-server.py <<'PY'
import http.server, json, threading
PAGE = b"""<html><head><title>loading</title></head><body>
<img src='/img.png'>
<script>fetch('/api').then(r => r.text()).then(t => { document.title = 'api:' + t; });</script>
</body></html>"""
PNG = bytes.fromhex("89504e470d0a1a0a0000000d4948445200000001000000010806000000"
    "1f15c4890000000d49444154789c63000100000500010d0a2db40000000049454e44ae426082")
seen = {"img": 0, "api": 0, "hdr": ""}
lock = threading.Lock()
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        ctype = "text/html"
        if self.path == "/img.png":
            with lock: seen["img"] += 1
            body, ctype = PNG, "image/png"
        elif self.path == "/api":
            with lock:
                seen["api"] += 1
                seen["hdr"] = self.headers.get("X-Test", "")
            body, ctype = b"real", "text/plain"
        elif self.path == "/seen":
            with lock: body = json.dumps(seen).encode()
            ctype = "application/json"
        else:
            body = PAGE if self.path == "/page" else b"ok"
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass
http.server.ThreadingHTTPServer(("127.0.0.1", 8772), H).serve_forever()
PY
setsid nohup python3 /tmp/rules-server.py >/tmp/rules-server.log 2>&1 < /dev/null &
for i in $(seq 50); do wget -qO /dev/null http://127.0.0.1:8772/ && exit 0; sleep 0.2; done
cat /tmp/rules-server.log; exit 1`

type metalRulesSeen struct {
	Img int    `json:"img"`
	API int    `json:"api"`
	Hdr string `json:"hdr"`
}

func TestMetalSandboxBrowserRequestRules(t *testing.T) {
	start := api.SandboxBrowserRequestRules{
		RequestRules: []api.SandboxBrowserRequestRule{{ID: "hdr", URL: "**/api", Action: api.SandboxBrowserRequestRuleModify,
			SetHeaders: map[string]string{"X-Test": "yes"}}},
		BlockResourceTypes: []string{"image"},
	}
	raw, err := json.Marshal(api.SandboxBrowserRequestRulesAction{Revision: 1, Rules: start.Effective()})
	if err != nil {
		t.Fatal(err)
	}
	m, base := newWebMetalManager(t)
	ctx := context.Background()
	req := webMetalWake(t, base, "sbx-web-rules")
	req.Browser = true
	req.RequestRules = raw
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("wake a browser session with request rules: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	exec := func(script string) string {
		t.Helper()
		out, code := userExec(t, m, req.Instance, req.SandboxID, script)
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", script, code, out)
		}
		return out
	}
	act := func(args ...string) []byte {
		t.Helper()
		res, err := m.RunSandboxTask(ctx, req.Instance, req.SandboxID, append([]string{"gregale-browser", "act"}, args...), 40*time.Second, 256<<10)
		if err != nil {
			t.Fatalf("act %v: %v", args, err)
		}
		if res.ExitCode != 0 || res.TimedOut {
			t.Fatalf("act %v: exit %d timed out %v: %s", args, res.ExitCode, res.TimedOut, res.Output)
		}
		return res.Output
	}
	seen := func() metalRulesSeen {
		t.Helper()
		out := exec("wget -qO- http://127.0.0.1:8772/seen")
		var s metalRulesSeen
		if err := json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &s); err != nil {
			t.Fatalf("seen %q: %v", out, err)
		}
		return s
	}
	load := func() string {
		t.Helper()
		act("navigate", "--timeout", "30", "--", "http://127.0.0.1:8772/page")
		act("wait", "--for", "network_idle", "--timeout", "10")
		var page struct {
			Title string `json:"title"`
		}
		if out := act("snapshot"); json.Unmarshal(out, &page) != nil {
			t.Fatalf("snapshot output: %s", out)
		}
		return page.Title
	}
	rulesView := func(args ...string) (int64, map[string]int64) {
		t.Helper()
		var v struct {
			Revision int64                               `json:"revision"`
			Hits     []api.SandboxBrowserRequestRuleHits `json:"hits"`
		}
		if out := act(append([]string{"request_rules"}, args...)...); json.Unmarshal(out, &v) != nil {
			t.Fatalf("request_rules output: %s", out)
		}
		hits := map[string]int64{}
		for _, h := range v.Hits {
			hits[h.ID] = h.Hits
		}
		return v.Revision, hits
	}

	exec(sandboxRulesServer)
	// Start rules: the image never leaves, /api carries the header.
	if title := load(); title != "api:real" {
		t.Fatalf("with start rules the title is %q, want api:real", title)
	}
	if s := seen(); s.Img != 0 || s.API != 1 || s.Hdr != "yes" {
		t.Fatalf("with start rules the server saw %+v, want no image and one API call with X-Test yes", s)
	}
	if rev, hits := rulesView("--get"); rev != 1 || hits["hdr"] < 1 || hits[api.SandboxBrowserRequestRulePresetID] < 1 {
		t.Fatalf("start rules = revision %d hits %v", rev, hits)
	}

	// A live change: only a mock of /api; images load again.
	live := []api.SandboxBrowserRequestRule{{ID: "mock", URL: "**/api", Action: api.SandboxBrowserRequestRuleMock,
		Status: 200, Headers: map[string]string{"Content-Type": "text/plain"}, Body: "mocked"}}
	b, err := json.Marshal(live)
	if err != nil {
		t.Fatal(err)
	}
	if rev, _ := rulesView("--revision", "2", "--rules-b64", base64.StdEncoding.EncodeToString(b)); rev != 2 {
		t.Fatalf("the live set answered revision %d, want 2", rev)
	}
	if title := load(); title != "api:mocked" {
		t.Fatalf("with the mock the title is %q, want api:mocked", title)
	}
	if s := seen(); s.Img != 1 || s.API != 1 {
		t.Fatalf("with the mock the server saw %+v, want the image once and no further API call", s)
	}
	// An older revision does not replace the list.
	if rev, hits := rulesView("--revision", "1", "--rules-b64", base64.StdEncoding.EncodeToString([]byte("[]"))); rev != 2 || hits["mock"] < 1 {
		t.Fatalf("a stale set = revision %d hits %v, want revision 2 kept", rev, hits)
	}
}
