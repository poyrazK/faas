//go:build metal

// adr: 20261206152828 §1–§4 — a browser session answers its pages'
// JavaScript dialogs in the guest: by default an alert gets OK and a
// confirm Cancel, an action's own answer wins, and a session created with
// dialogs: leave reports the dialog open until an action answers it.
package fcvm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// sandboxDialogServer serves, on 127.0.0.1:8767 in the guest, /confirm,
// which alerts and then asks a confirm while it loads and titles itself
// with the answer, /ask, which only asks the confirm, /opener, whose link
// opens /alerting in a new tab, which alerts as it loads, and /prompt, which asks a prompt shortly after it loads.
const sandboxDialogServer = `cat > /tmp/dlg-server.py <<'PY'
import http.server
PAGES = {
    "/confirm": b"<html><title>loading</title><script>alert('dialog-hello'); document.title = 'c:' + confirm('Delete?');</script><p>confirm</p></html>",
    "/ask": b"<html><title>loading</title><script>document.title = 'c:' + confirm('Delete?');</script><p>ask</p></html>",
    "/opener": b"<html><title>opener</title><a href='/alerting' target='_blank'>open</a></html>",
    "/alerting": b"<html><title>alerting</title><script>alert('popup-hello');</script></html>",
    "/prompt": b"<html><title>waiting</title><script>setTimeout(() => { document.title = 'p:' + prompt('Name?', 'x'); }, 300);</script><p>prompt</p></html>",
}
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = PAGES.get(self.path, b"ok")
        self.send_response(200)
        self.send_header("Content-Type", "text/html")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass
http.server.ThreadingHTTPServer(("127.0.0.1", 8767), H).serve_forever()
PY
setsid nohup python3 /tmp/dlg-server.py >/tmp/dlg-server.log 2>&1 < /dev/null &
for i in $(seq 50); do wget -qO /dev/null http://127.0.0.1:8767/ && exit 0; sleep 0.2; done
cat /tmp/dlg-server.log; exit 1`

type metalDialog struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Answer  string `json:"answer"`
	By      string `json:"by"`
}

type metalDialogResult struct {
	Title    string `json:"title"`
	Elements []struct {
		Ref  int    `json:"ref"`
		Name string `json:"name"`
	} `json:"elements"`
	Dialogs    []metalDialog `json:"dialogs"`
	DialogOpen *metalDialog  `json:"dialog_open"`
}

// metalDialogSession wakes a browser session with the dialogs policy and
// the dialog server running, and returns its act.
func metalDialogSession(t *testing.T, id, policy string) func(args ...string) metalDialogResult {
	t.Helper()
	m, base := newWebMetalManager(t)
	ctx := context.Background()
	req := webMetalWake(t, base, id)
	req.Browser, req.Dialogs = true, policy
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("wake a browser session: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	if out, code := userExec(t, m, req.Instance, req.SandboxID, sandboxDialogServer); code != 0 {
		t.Fatalf("dialog server (exit %d): %s", code, out)
	}
	return func(args ...string) metalDialogResult {
		t.Helper()
		res, err := m.RunSandboxTask(ctx, req.Instance, req.SandboxID, append([]string{"gregale-browser", "act"}, args...), 40*time.Second, 256<<10)
		if err != nil {
			t.Fatalf("act %v: %v", args, err)
		}
		if res.ExitCode != 0 || res.TimedOut {
			// The console capture lists the dialogs the session saw.
			cons, _ := m.RunSandboxTask(ctx, req.Instance, req.SandboxID, []string{"gregale-browser", "act", "console", "--after", "0"}, 20*time.Second, 64<<10)
			t.Fatalf("act %v: exit %d timed out %v: %s\nconsole: %s", args, res.ExitCode, res.TimedOut, res.Output, cons.Output)
		}
		var out metalDialogResult
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("act %v output: %v: %s", args, err, res.Output)
		}
		return out
	}
}

func TestMetalSandboxBrowserDialogs(t *testing.T) {
	t.Run("auto policy and an action's answer", func(t *testing.T) {
		act := metalDialogSession(t, "sbx-web-dialogs-auto", "")
		r := act("navigate", "--timeout", "30", "--", "http://127.0.0.1:8767/confirm")
		if len(r.Dialogs) != 2 || r.Dialogs[0] != (metalDialog{"alert", "dialog-hello", "accepted", "policy"}) ||
			r.Dialogs[1] != (metalDialog{"confirm", "Delete?", "dismissed", "policy"}) || r.DialogOpen != nil {
			t.Fatalf("auto dialogs %+v open %+v", r.Dialogs, r.DialogOpen)
		}
		if r = act("snapshot"); r.Title != "c:false" {
			t.Fatalf("auto title %q", r.Title)
		}
		r = act("navigate", "--timeout", "30", "--dialog", "accept", "--", "http://127.0.0.1:8767/ask")
		if len(r.Dialogs) != 1 || r.Dialogs[0] != (metalDialog{"confirm", "Delete?", "accepted", "action"}) {
			t.Fatalf("answered dialogs %+v", r.Dialogs)
		}
		if r = act("snapshot"); r.Title != "c:true" {
			t.Fatalf("answered title %q", r.Title)
		}
	})

	t.Run("leave until answered", func(t *testing.T) {
		act := metalDialogSession(t, "sbx-web-dialogs-leave", "leave")
		r := act("navigate", "--timeout", "30", "--", "http://127.0.0.1:8767/prompt")
		deadline := time.Now().Add(15 * time.Second)
		for r.DialogOpen == nil {
			if time.Now().After(deadline) {
				t.Fatalf("no open dialog reported: %+v", r)
			}
			time.Sleep(200 * time.Millisecond)
			r = act("snapshot")
		}
		if r.DialogOpen.Type != "prompt" || r.DialogOpen.Message != "Name?" || r.DialogOpen.Answer != "open" {
			t.Fatalf("open dialog %+v", r.DialogOpen)
		}
		r = act("snapshot", "--dialog", "accept", "--dialog-text-b64", base64.StdEncoding.EncodeToString([]byte("Ada")))
		if len(r.Dialogs) != 1 || r.Dialogs[0] != (metalDialog{"prompt", "Name?", "accepted", "action"}) || r.DialogOpen != nil {
			t.Fatalf("answered %+v open %+v", r.Dialogs, r.DialogOpen)
		}
		deadline = time.Now().Add(5 * time.Second)
		for !strings.HasPrefix(r.Title, "p:") && time.Now().Before(deadline) {
			time.Sleep(200 * time.Millisecond)
			r = act("snapshot")
		}
		if r.Title != "p:Ada" {
			t.Fatalf("prompt title %q", r.Title)
		}
	})

	// A dialog on a page the action opened is the action's too: the tab it
	// opened is watched, not only the tab it started on.
	t.Run("leave on an opened tab", func(t *testing.T) {
		act := metalDialogSession(t, "sbx-web-dialogs-popup", "leave")
		r := act("navigate", "--timeout", "30", "--", "http://127.0.0.1:8767/opener")
		if len(r.Elements) != 1 || r.Elements[0].Name != "open" {
			t.Fatalf("opener elements %+v", r.Elements)
		}
		r = act("click", "--ref", "1", "--timeout", "30")
		if r.DialogOpen == nil || r.DialogOpen.Message != "popup-hello" {
			t.Fatalf("the opened tab's dialog: %+v", r)
		}
		r = act("snapshot", "--dialog", "accept")
		if len(r.Dialogs) != 1 || r.Dialogs[0] != (metalDialog{"alert", "popup-hello", "accepted", "action"}) || r.Title != "alerting" {
			t.Fatalf("answered %+v title %q", r.Dialogs, r.Title)
		}
	})
}
