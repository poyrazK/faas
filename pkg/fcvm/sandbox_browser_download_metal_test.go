//go:build metal

// adr: 20261201180101 §2 — a browser session saves a download into
// /workspace/downloads under the name the site suggested, the action that
// started it reports it, and a download over the plan's cap is canceled
// with its partial file removed.
package fcvm

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// sandboxDownloadServer serves, on 127.0.0.1:8765 in the guest, /file as a
// small attachment, /big as an attachment that announces 600 MB (over
// Pro's 500 MB cap) and then trickles, and any other path as a page.
const sandboxDownloadServer = `cat > /tmp/dl-server.py <<'PY'
import http.server, time
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/file":
            body = b"gregale-download-" * 64
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Disposition", 'attachment; filename="invoice 2026.pdf"')
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        elif self.path == "/big":
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Disposition", 'attachment; filename="huge.bin"')
            self.send_header("Content-Length", str(600 << 20))
            self.end_headers()
            try:
                for _ in range(600):
                    self.wfile.write(b"\0" * 65536)
                    time.sleep(0.05)
            except Exception:
                pass
        else:
            body = b"<html><title>page</title><p>no file here</p></html>"
            self.send_response(200)
            self.send_header("Content-Type", "text/html")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
    def log_message(self, *a):
        pass
http.server.ThreadingHTTPServer(("127.0.0.1", 8765), H).serve_forever()
PY
setsid nohup python3 /tmp/dl-server.py >/tmp/dl-server.log 2>&1 < /dev/null &
for i in $(seq 50); do wget -qO /dev/null http://127.0.0.1:8765/file && exit 0; sleep 0.2; done
cat /tmp/dl-server.log; exit 1`

type sandboxDownload struct {
	State  string `json:"state"`
	Bytes  int64  `json:"bytes"`
	Path   string `json:"path"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

func TestMetalSandboxBrowserDownloadsIntoWorkspace(t *testing.T) {
	m, base := newWebMetalManager(t)
	ctx := context.Background()
	req := webMetalWake(t, base, "sbx-web-download")
	req.Browser = true
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("wake a browser session: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	if out, code := userExec(t, m, req.Instance, req.SandboxID, sandboxDownloadServer); code != 0 {
		t.Fatalf("download server (exit %d): %s", code, out)
	}

	act := func(url string) []sandboxDownload {
		t.Helper()
		res, err := m.RunSandboxTask(ctx, req.Instance, req.SandboxID,
			[]string{"gregale-browser", "act", "navigate", "--timeout", "30", "--", url}, 40*time.Second, 256<<10)
		if err != nil {
			t.Fatalf("act navigate %s: %v", url, err)
		}
		if res.ExitCode != 0 || res.TimedOut {
			t.Fatalf("act navigate %s: exit %d timed out %v: %s", url, res.ExitCode, res.TimedOut, res.Output)
		}
		var page struct {
			Downloads []sandboxDownload `json:"downloads"`
		}
		if err := json.Unmarshal(res.Output, &page); err != nil {
			t.Fatalf("act output %q: %v", res.Output, err)
		}
		return page.Downloads
	}

	const want = 17 * 64 // len("gregale-download-") * 64
	got := act("http://127.0.0.1:8765/file")
	if len(got) != 1 || got[0].State != "completed" || got[0].Path != "downloads/invoice 2026.pdf" || got[0].Bytes != want {
		t.Fatalf("downloads after /file: %+v", got)
	}
	if out, code := userExec(t, m, req.Instance, req.SandboxID, `wc -c < "/workspace/downloads/invoice 2026.pdf"`); code != 0 || strings.TrimSpace(out) != "1088" {
		t.Fatalf("saved file size (exit %d): %q", code, out)
	}

	got = act("http://127.0.0.1:8765/big")
	if len(got) != 1 || got[0].State != "canceled" || got[0].Reason != "too_large" || got[0].Name != "huge.bin" {
		t.Fatalf("downloads after /big: %+v", got)
	}
	// The canceled download leaves nothing behind; the first is not reported again.
	deadline := time.Now().Add(10 * time.Second)
	for {
		// Chromium names an unfinished download by its guid in .incoming.
		out, _ := userExec(t, m, req.Instance, req.SandboxID, `ls -A /workspace/downloads/.incoming; echo --; ls -A /workspace/downloads`)
		if out == "--\n.incoming\ninvoice 2026.pdf\n" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("partial download left behind:\n%s", out)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if got := act("http://127.0.0.1:8765/page"); len(got) != 0 {
		t.Fatalf("downloads reported twice: %+v", got)
	}
	if err := m.Destroy(ctx, req.Instance); err != nil {
		t.Fatal(err)
	}
}
