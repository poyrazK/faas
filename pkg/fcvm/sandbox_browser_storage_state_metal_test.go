//go:build metal

// adr: 20261206194509 §2–§4 — a browser session exports its cookies and the
// localStorage of the origins it visited as a Playwright storageState file
// in /workspace, and another session imports it (removing the file) so its
// pages see the same login.
package fcvm

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// sandboxStorageStateServer serves, on 127.0.0.1:8768 in the guest, /login,
// which sets a cookie and a localStorage item, and /show, which titles
// itself with what it sees of both.
const sandboxStorageStateServer = `cat > /tmp/ss-server.py <<'PY'
import http.server
PAGES = {
    "/login": b"<html><title>login</title><script>localStorage.setItem('token', 'ls-42');</script><p>in</p></html>",
    "/show": b"<html><title>loading</title><script>document.title = 'c=' + document.cookie + ';ls=' + localStorage.getItem('token');</script></html>",
}
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = PAGES.get(self.path, b"ok")
        self.send_response(200)
        if self.path == "/login":
            self.send_header("Set-Cookie", "sid=abc123; Path=/; Max-Age=3600")
        self.send_header("Content-Type", "text/html")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass
http.server.ThreadingHTTPServer(("127.0.0.1", 8768), H).serve_forever()
PY
setsid nohup python3 /tmp/ss-server.py >/tmp/ss-server.log 2>&1 < /dev/null &
for i in $(seq 50); do wget -qO /dev/null http://127.0.0.1:8768/ && exit 0; sleep 0.2; done
cat /tmp/ss-server.log; exit 1`

type metalStorageSession struct {
	act  func(args ...string) []byte
	exec func(script string) string
}

// metalStorageStateSession wakes a browser session with the server
// running.
func metalStorageStateSession(t *testing.T, id string) metalStorageSession {
	t.Helper()
	m, base := newWebMetalManager(t)
	ctx := context.Background()
	req := webMetalWake(t, base, id)
	req.Browser = true
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("wake a browser session: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	if out, code := userExec(t, m, req.Instance, req.SandboxID, sandboxStorageStateServer); code != 0 {
		t.Fatalf("storage state server (exit %d): %s", code, out)
	}
	return metalStorageSession{
		act: func(args ...string) []byte {
			t.Helper()
			res, err := m.RunSandboxTask(ctx, req.Instance, req.SandboxID, append([]string{"gregale-browser", "act"}, args...), 40*time.Second, 256<<10)
			if err != nil {
				t.Fatalf("act %v: %v", args, err)
			}
			if res.ExitCode != 0 || res.TimedOut {
				t.Fatalf("act %v: exit %d timed out %v: %s", args, res.ExitCode, res.TimedOut, res.Output)
			}
			return res.Output
		},
		exec: func(script string) string {
			t.Helper()
			out, code := userExec(t, m, req.Instance, req.SandboxID, script)
			if code != 0 {
				t.Fatalf("%s: exit %d: %s", script, code, out)
			}
			return out
		},
	}
}

func TestMetalSandboxBrowserStorageState(t *testing.T) {
	a := metalStorageStateSession(t, "sbx-web-storage-a")
	a.act("navigate", "--timeout", "30", "--", "http://127.0.0.1:8768/login")
	var exported struct {
		Path    string `json:"path"`
		Cookies int    `json:"cookies"`
		Origins int    `json:"origins"`
	}
	if err := json.Unmarshal(a.act("storage_state_export", "--path", "/workspace/s.json"), &exported); err != nil {
		t.Fatalf("export output: %v", err)
	}
	if exported.Path != "/workspace/s.json" || exported.Cookies < 1 || exported.Origins < 1 {
		t.Fatalf("export %+v", exported)
	}
	state := a.exec("cat /workspace/s.json")
	var doc struct {
		Cookies []struct{ Name, Value, Domain string } `json:"cookies"`
		Origins []struct {
			Origin       string                         `json:"origin"`
			LocalStorage []struct{ Name, Value string } `json:"localStorage"`
		} `json:"origins"`
	}
	if err := json.Unmarshal([]byte(state), &doc); err != nil {
		t.Fatalf("exported file: %v: %s", err, state)
	}
	cookie, item := false, false
	for _, c := range doc.Cookies {
		cookie = cookie || (c.Name == "sid" && c.Value == "abc123" && c.Domain == "127.0.0.1")
	}
	for _, o := range doc.Origins {
		for _, kv := range o.LocalStorage {
			item = item || (o.Origin == "http://127.0.0.1:8768" && kv.Name == "token" && kv.Value == "ls-42")
		}
	}
	if !cookie || !item {
		t.Fatalf("exported file misses the login: %s", state)
	}

	b := metalStorageStateSession(t, "sbx-web-storage-b")
	b.exec("cat > /workspace/.gregale-storage-state-1.json <<'JSON'\n" + strings.TrimSpace(state) + "\nJSON")
	var imported struct{ Cookies, Origins int }
	if err := json.Unmarshal(b.act("storage_state_import", "--path", "/workspace/.gregale-storage-state-1.json", "--remove"), &imported); err != nil {
		t.Fatalf("import output: %v", err)
	}
	if imported.Cookies < 1 || imported.Origins < 1 {
		t.Fatalf("import %+v", imported)
	}
	if left := b.exec("ls -a /workspace"); strings.Contains(left, ".gregale-storage-state-1.json") {
		t.Fatalf("the imported file is still there: %s", left)
	}
	var snap struct {
		Title string `json:"title"`
	}
	if err := json.Unmarshal(b.act("navigate", "--timeout", "30", "--", "http://127.0.0.1:8768/show"), &snap); err != nil {
		t.Fatalf("show output: %v", err)
	}
	if snap.Title != "c=sid=abc123;ls=ls-42" {
		t.Fatalf("the second session sees %q", snap.Title)
	}
}
