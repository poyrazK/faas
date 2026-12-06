//go:build metal

// adr: 20261206083500 §1–§4 — a browser session captures its pages'
// requests and console in the guest: a failed fetch and a console error are
// listed, secret request headers read [redacted], a session created with
// capture_bodies returns a response body, and har writes a HAR 1.2 file
// into /workspace.
package fcvm

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

// sandboxCaptureServer serves, on 127.0.0.1:8766 in the guest, /page, which
// logs an error and fetches /api/fail with a secret header, and /api/fail,
// a 500 with a JSON body.
const sandboxCaptureServer = `cat > /tmp/cap-server.py <<'PY'
import http.server
PAGE = b"""<html><title>cap</title><script>
console.error('capture-boom');
fetch('/api/fail', {headers: {'Authorization': 'Bearer capture-secret', 'X-Trace': 'visible'}}).then(r => r.text());
</script><p>capture page</p></html>"""
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/api/fail":
            body = b'{"error":"capture-failed"}'
            self.send_response(500)
            self.send_header("Content-Type", "application/json")
        else:
            body = PAGE
            self.send_response(200)
            self.send_header("Content-Type", "text/html")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass
http.server.ThreadingHTTPServer(("127.0.0.1", 8766), H).serve_forever()
PY
setsid nohup python3 /tmp/cap-server.py >/tmp/cap-server.log 2>&1 < /dev/null &
for i in $(seq 50); do wget -qO /dev/null http://127.0.0.1:8766/api/fail; wget -qO /dev/null http://127.0.0.1:8766/page && exit 0; sleep 0.2; done
cat /tmp/cap-server.log; exit 1`

type metalNetworkEntry struct {
	Seq            int64             `json:"seq"`
	State          string            `json:"state"`
	URL            string            `json:"url"`
	Status         int               `json:"status"`
	RequestHeaders map[string]string `json:"request_headers"`
	HasBody        bool              `json:"has_body"`
}

func TestMetalSandboxBrowserCapture(t *testing.T) {
	m, base := newWebMetalManager(t)
	ctx := context.Background()
	req := webMetalWake(t, base, "sbx-web-capture")
	req.Browser, req.CaptureBodies = true, true
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("wake a browser session: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	if out, code := userExec(t, m, req.Instance, req.SandboxID, sandboxCaptureServer); code != 0 {
		t.Fatalf("capture server (exit %d): %s", code, out)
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
	act("navigate", "--timeout", "30", "--", "http://127.0.0.1:8766/page")

	var fail metalNetworkEntry
	deadline := time.Now().Add(15 * time.Second)
	for fail.State != "done" {
		var page struct {
			Entries []metalNetworkEntry `json:"entries"`
		}
		if err := json.Unmarshal(act("network", "--after", "0", "--errors", "--", "/api/fail"), &page); err != nil {
			t.Fatalf("network output: %v", err)
		}
		for _, e := range page.Entries {
			if strings.HasSuffix(e.URL, "/api/fail") {
				fail = e
			}
		}
		if fail.State != "done" && time.Now().After(deadline) {
			t.Fatalf("no finished /api/fail in the capture: %+v", page.Entries)
		}
		time.Sleep(300 * time.Millisecond)
	}
	if fail.Status != 500 || !fail.HasBody {
		t.Fatalf("the failed fetch %+v", fail)
	}
	var auth, trace string
	for k, v := range fail.RequestHeaders {
		switch strings.ToLower(k) {
		case "authorization":
			auth = v
		case "x-trace":
			trace = v
		}
	}
	if auth != "[redacted]" || trace != "visible" {
		t.Fatalf("request headers %v", fail.RequestHeaders)
	}

	var cons struct {
		Entries []struct {
			Level string `json:"level"`
			Text  string `json:"text"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(act("console", "--after", "0", "--level", "error"), &cons); err != nil {
		t.Fatalf("console output: %v", err)
	}
	found := false
	for _, e := range cons.Entries {
		found = found || (e.Level == "error" && strings.Contains(e.Text, "capture-boom"))
	}
	if !found {
		t.Fatalf("console.error not captured: %+v", cons.Entries)
	}

	var body struct {
		Encoding string `json:"encoding"`
		Body     string `json:"body"`
	}
	if err := json.Unmarshal(act("network_body", "--entry", strconv.FormatInt(fail.Seq, 10)), &body); err != nil {
		t.Fatalf("network_body output: %v", err)
	}
	if body.Encoding != "text" || body.Body != `{"error":"capture-failed"}` {
		t.Fatalf("body %+v", body)
	}

	var har struct {
		Path    string `json:"path"`
		Entries int    `json:"entries"`
	}
	if err := json.Unmarshal(act("har", "--path", "/workspace/capture.har"), &har); err != nil {
		t.Fatalf("har output: %v", err)
	}
	if har.Path != "/workspace/capture.har" || har.Entries < 2 {
		t.Fatalf("har %+v", har)
	}
	out, code := userExec(t, m, req.Instance, req.SandboxID,
		`python3 -c 'import json; h=json.load(open("/workspace/capture.har")); print(h["log"]["version"], len(h["log"]["entries"]))'`)
	if code != 0 || !strings.HasPrefix(out, "1.2 ") {
		t.Fatalf("HAR file (exit %d): %s", code, out)
	}
	if err := m.Destroy(ctx, req.Instance); err != nil {
		t.Fatal(err)
	}
}

