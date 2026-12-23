package journeys

import (
	"bytes"
	"encoding/json"
	"image/jpeg"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Sandbox browser regressions from the rc.415 hand tests (#9079), end to
// end against a deployed Gregale: an iphone-15 browser session loads pages
// a small server inside the session serves.
//
//   - a same-origin iframe's elements are in the snapshot and its refs click
//   - tab_open lists the opened tab with its url
//   - a network read past 64 KiB comes back whole
//   - a viewport screenshot on a 3x device is the whole CSS viewport
//   - `gregale sandbox browser action run ... wait` exits 1 when unmet
//   - a page that does not load fails with page_load_failed
//   - a cross-site iframe's elements are in the snapshot with their frame's
//     origin, and its refs click and type (ADR-20261128180713 §4)
//
// The guest fixes ship with the agent-base image; an older image fails
// these checks.
func TestSandboxBrowserRegressions(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxr"), top: t}
	b := &browserFeatures{j: j}
	s := newStory(t)
	if !s.step("create_device_session", func(t *testing.T) { createDeviceSession(t, b) }) {
		return
	}
	if j.id == "" {
		t.Skip("sandbox sessions are not offered here")
	}
	if !s.step("serve_test_pages", func(t *testing.T) { j.mustRun(t, "", browserRegressionServer) }) {
		return
	}
	s.check("iframe_refs", b.iframeRefs)
	s.check("tab_open_lists_url", b.tabOpenListsURL)
	s.check("network_read_past_64k", b.networkReadPast64K)
	s.check("device_viewport_screenshot", b.deviceViewportScreenshot)
	s.check("cli_unmet_wait_exits_1", b.cliUnmetWait)
	s.check("cli_page_load_failed", b.cliPageLoadFailed)
	s.check("cross_origin_frame", b.crossOriginFrame)
}

// browserRegressionServer serves the journey's pages on browserFeaturesPort.
// /many fetches 120 URLs of about 1 KiB each, so a 100-entry network read
// is well past 64 KiB.
const browserRegressionServer = `cat > /tmp/e2e-regress.py <<'PY'
import http.server
PAGES = {
  "/frame": b"""<html><head><title>outer</title></head><body>
<iframe src='/inner' style='width:400px;height:200px;border:0;margin:40px'></iframe></body></html>""",
  "/inner": b"""<html><body><button onclick="parent.document.title='frame:clicked'">Inside</button></body></html>""",
  "/tab": b"""<html><head><title>second tab</title></head><body>second</body></html>""",
  "/phone": b"""<html><head><title>phone</title><meta name=viewport content='width=device-width,initial-scale=1'></head>
<body style='margin:0'><div style='height:2000px'>phone</div></body></html>""",
  "/xo": b"""<html><head><title>xo</title></head><body><p>outer page</p>
<iframe src='http://localhost:8775/xo-inner' style='width:420px;height:220px;border:2px solid #000;margin:30px 0 0 60px'></iframe></body></html>""",
  "/xo-inner": b"""<html><body><input aria-label='Cross field' oninput="document.getElementById('o').textContent='xo:typed:'+this.value">
<button onclick="document.getElementById('o').textContent='xo:clicked'">Cross button</button><p id=o>xo:none</p></body></html>""",
  "/many": b"""<html><head><title>many</title></head><body><script>
const pad = 'x'.repeat(900);
for (let i = 0; i < 120; i++) fetch('/api?i=' + i + '&pad=' + pad);
setTimeout(() => { document.title = 'many:done'; }, 1500);
</script></body></html>""",
}
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = PAGES.get(self.path, b"ok")
        self.send_response(200)
        self.send_header("Content-Type", "text/html")
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass
import threading
# The cross-site frame's host: localhost inside a 127.0.0.1 page is another
# site, so Chromium renders it out of process.
threading.Thread(target=http.server.ThreadingHTTPServer(("127.0.0.1", 8775), H).serve_forever, daemon=True).start()
http.server.ThreadingHTTPServer(("127.0.0.1", 8773), H).serve_forever()
PY
setsid nohup python3 /tmp/e2e-regress.py >/tmp/e2e-regress.log 2>&1 < /dev/null &
for i in $(seq 50); do wget -qO /dev/null http://127.0.0.1:8773/ && exit 0; sleep 0.2; done
cat /tmp/e2e-regress.log; exit 1`

// createDeviceSession opens a browser session rendering as an iphone-15
// (393x852 CSS pixels at 3x), with no web access: its browser loads the
// session's own localhost.
func createDeviceSession(t *testing.T, b *browserFeatures) {
	j := b.j
	j.key, _ = j.tg.scopedKeyWithID(t, j.cleanupOwner(t), "sandbox", "deploy:write", "sandboxes:write")
	body := map[string]any{"browser": true, "ram_mb": 2048, "device": "iphone-15",
		"labels": map[string]string{"e2ej": j.label}, "preset": "codex"}
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", body, j.key)
	if res.err != nil || res.status/100 != 2 {
		j.skipUnavailable(t, res)
		t.Fatalf("create the browser session: %s", j.tg.redact(res.String()))
	}
	var v sandboxView
	if json.Unmarshal(res.body, &v) != nil || v.ID == "" {
		t.Fatalf("create answered no id: %s", tail(string(res.body), 500))
	}
	j.id = v.ID
	key, id := j.key, v.ID
	j.cleanupOwner(t).Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, key) })
	j.token = j.waitReady(t, j.id)
}

// iframeRefs: the snapshot numbers the iframe's button, and clicking its
// ref runs the button's handler.
func (b *browserFeatures) iframeRefs(t *testing.T) {
	b.open(t, "/frame")
	b.mustAct(t, map[string]any{"kind": "click", "ref": b.ref(t, "button", "Inside")})
	if got := b.title(t); got != "frame:clicked" {
		t.Errorf("after clicking the iframe's button the title is %q, want frame:clicked", got)
	}
}

// tabOpenListsURL: the tab tab_open opened is the active tab, listed with
// its url. The check closes it again.
func (b *browserFeatures) tabOpenListsURL(t *testing.T) {
	end := b.mustAct(t, map[string]any{"kind": "tab_open", "url": pageURL("/tab")})
	var page struct {
		Tabs []struct {
			Tab    int    `json:"tab"`
			URL    string `json:"url"`
			Active bool   `json:"active"`
		} `json:"tabs"`
	}
	if json.Unmarshal(end.Result, &page) != nil {
		t.Fatalf("tab_open answered no page: %s", tail(string(end.Result), 300))
	}
	active := 0
	for _, tab := range page.Tabs {
		if tab.Active {
			active = tab.Tab
			if !strings.HasSuffix(tab.URL, "/tab") {
				t.Errorf("the opened tab is listed with url %q, want .../tab", tab.URL)
			}
		}
	}
	if active == 0 {
		t.Fatalf("tab_open listed no active tab: %s", tail(string(end.Result), 500))
	}
	b.mustAct(t, map[string]any{"kind": "tab_close", "tab": active})
}

// networkReadPast64K: a 100-entry network read of about 100 KiB comes back
// as one JSON result, not cut at the guest's 64 KiB pipe.
func (b *browserFeatures) networkReadPast64K(t *testing.T) {
	b.open(t, "/many")
	end := b.mustAct(t, map[string]any{"kind": "network", "url_contains": "/api", "limit": 100})
	var read struct {
		Entries []json.RawMessage `json:"entries"`
	}
	if json.Unmarshal(end.Result, &read) != nil {
		t.Fatalf("the network read answered no result (%d bytes of output): %s", len(end.Output), tail(end.Output, 300))
	}
	if len(read.Entries) < 100 || len(end.Result) <= 64<<10 {
		t.Errorf("the network read has %d entries in %d bytes, want 100 past 64 KiB", len(read.Entries), len(end.Result))
	}
}

// deviceViewportScreenshot: a viewport screenshot on the iphone-15 is one
// image pixel per CSS pixel of its 393x852 screen, for a mobile page and for
// one without a viewport tag (laid out 980 pixels wide); a full-page one is
// the mobile page's whole 393x2000.
func (b *browserFeatures) deviceViewportScreenshot(t *testing.T) {
	for _, c := range []struct {
		path          string
		fullPage      bool
		width, height int
	}{
		{"/tab", false, 393, 852},
		{"/phone", false, 393, 852},
		{"/phone", true, 393, 2000},
	} {
		b.open(t, c.path)
		shot := b.mustAct(t, map[string]any{"kind": "snapshot", "screenshot": true, "full_page": c.fullPage})
		if shot.ScreenshotURL == "" {
			t.Fatalf("%s: the snapshot kept no screenshot", c.path)
		}
		img, err := jpeg.DecodeConfig(bytes.NewReader(b.download(t, shot.ScreenshotURL)))
		if err != nil {
			t.Fatalf("%s: the screenshot is not a JPEG: %v", c.path, err)
		}
		if max(img.Width-c.width, c.width-img.Width) > 3 || max(img.Height-c.height, c.height-img.Height) > 8 {
			t.Errorf("%s (full page %t): the screenshot is %dx%d, want about %dx%d", c.path, c.fullPage, img.Width, img.Height, c.width, c.height)
		}
	}
}

// cliUnmetWait: a wait whose text never appears exits 1.
func (b *browserFeatures) cliUnmetWait(t *testing.T) {
	j := b.j
	b.open(t, "/tab")
	res := j.tg.runAs(t, j.key, 3*time.Minute, "--json", "sandbox", "browser", "action", "run", j.id,
		"wait", "--wait-for", "text", "--text", "e2e-never-on-the-page")
	if res.exit != 1 {
		t.Errorf("an unmet wait exited %d, want 1: %s", res.exit, j.tg.redact(tail(string(res.stdout)+string(res.stderr), 500)))
	}
}

// cliPageLoadFailed: navigating to a closed port fails with
// page_load_failed, not invalid_request.
func (b *browserFeatures) cliPageLoadFailed(t *testing.T) {
	j := b.j
	res := j.tg.runAs(t, j.key, 3*time.Minute, "--json", "sandbox", "browser", "action", "run", j.id,
		"navigate", "--url", "http://127.0.0.1:1/")
	if res.exit == 0 || res.problemCode() != "page_load_failed" {
		t.Errorf("navigating to a closed port exited %d with code %q, want page_load_failed: %s",
			res.exit, res.problemCode(), j.tg.redact(tail(string(res.stderr), 500)))
	}
}

// crossOriginFrame (ADR-20261128180713 §4): the iframe on localhost:8775 in
// a page on 127.0.0.1 is cross-site, in its own renderer. Its elements are
// in the snapshot marked with its origin, and their refs click and type.
func (b *browserFeatures) crossOriginFrame(t *testing.T) {
	b.open(t, "/xo")
	type element struct {
		Ref   int    `json:"ref"`
		Role  string `json:"role"`
		Name  string `json:"name"`
		Value string `json:"value"`
		Frame string `json:"frame"`
	}
	snapshot := func() (map[string]element, string) {
		end := b.mustAct(t, map[string]any{"kind": "snapshot"})
		var page struct {
			Elements []element `json:"elements"`
			Text     string    `json:"text"`
		}
		if json.Unmarshal(end.Result, &page) != nil {
			t.Fatalf("snapshot answered no page: %s", tail(string(end.Result), 300))
		}
		byName := map[string]element{}
		for _, e := range page.Elements {
			byName[e.Name] = e
		}
		return byName, page.Text
	}
	els, _ := snapshot()
	button, field := els["Cross button"], els["Cross field"]
	if button.Ref == 0 || field.Ref == 0 {
		t.Fatalf("the cross-site frame's elements are not in the snapshot: %v", els)
	}
	if button.Frame != "http://localhost:8775" {
		t.Errorf("the frame's button has frame %q, want http://localhost:8775", button.Frame)
	}
	b.mustAct(t, map[string]any{"kind": "click", "ref": button.Ref})
	if _, text := snapshot(); !strings.Contains(text, "xo:clicked") {
		t.Errorf("clicking the frame's button did not run its handler: %s", tail(text, 300))
	}
	b.mustAct(t, map[string]any{"kind": "type", "ref": field.Ref, "text": "hello"})
	if els, _ := snapshot(); els["Cross field"].Value != "hello" {
		t.Errorf("typing into the frame's field left %q, want hello", els["Cross field"].Value)
	}
}
