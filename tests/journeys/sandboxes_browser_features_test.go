package journeys

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Sandbox browser features, end to end against a deployed Gregale: a
// browser session loads pages a small server inside the session serves, and
// the journey drives it through the HTTP API and the CLI:
//
//   - locale, timezone and viewport (ADR-20261204171327, ADR-20261205144118)
//   - request rules set at create and changed live (ADR-20261214102716)
//   - the network and console capture (ADR-20261206083500)
//   - form and page actions by CSS selector (ADR-20261211201414)
//   - dialogs answered by the session's policy (ADR-20261206152828)
//   - PDF and full-page screenshots (ADR-20261208072512)
//   - login export as a Playwright storage state (ADR-20261206194509)
//
// A feature switched off where the journey runs answers its stable
// *_unavailable code; its check skips and says so, so the journey also
// tells which features a deployment offers.
func TestSandboxBrowserFeatures(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxf"), top: t}
	b := &browserFeatures{j: j}
	s := newStory(t)
	if !s.step("create_browser_session", b.create) {
		return
	}
	if j.id == "" {
		t.Skip("sandbox sessions are not offered here")
	}
	if !s.step("serve_test_pages", b.serve) {
		return
	}
	s.check("locale_timezone_viewport", b.localeAndViewport)
	s.check("request_rules_from_create", b.rulesFromCreate)
	s.check("request_rules_live_change", b.rulesLive)
	s.check("network_and_console_capture", b.capture)
	s.check("form_actions_by_selector", b.formActions)
	s.check("dialog_answered_by_policy", b.dialog)
	s.check("pdf_and_full_page_screenshot", b.pdfAndScreenshot)
	s.check("login_export", b.loginExport)
}

// browserFeaturesPort is where the session's test server listens, on the
// guest's loopback; the browser runs in the same guest.
const browserFeaturesPort = 8773

// browserFeaturesServer serves the journey's pages and /seen, what it
// received: image and API hits and the last API request's X-E2E header.
const browserFeaturesServer = `cat > /tmp/e2e-pages.py <<'PY'
import http.server, json, threading
PAGES = {
  "/page": b"""<html><head><title>loading</title></head><body>
<img src='/img.png'>
<script>console.log('e2e-console-line');
fetch('/api').then(r => r.text()).then(t => { document.title = 'api:' + t; });</script></body></html>""",
  "/locale": b"""<html><head><title>loading</title></head><body><script>
document.title = [navigator.language, Intl.DateTimeFormat().resolvedOptions().timeZone, innerWidth].join('|');
</script></body></html>""",
  "/form": b"""<html><head><title>form</title></head><body>
<select id='color'><option>red</option><option>blue</option></select>
<input type='checkbox' id='agree'> <input id='name'>
<button id='go' onclick="document.title=['form',color.value,agree.checked,document.getElementById('name').value].join(':')">Go</button>
<button id='ask' onclick="document.title='confirm:'+confirm('Continue?')">Ask</button>
<div style='height:3000px'>tall</div><p>bottom</p></body></html>""",
  "/login": b"""<html><head><title>signed in</title></head><body>signed in</body></html>""",
}
PNG = bytes.fromhex("89504e470d0a1a0a0000000d4948445200000001000000010806000000"
    "1f15c4890000000d49444154789c63000100000500010d0a2db40000000049454e44ae426082")
seen = {"img": 0, "api": 0, "hdr": ""}
lock = threading.Lock()
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        ctype, extra = "text/html", {}
        if self.path == "/img.png":
            with lock: seen["img"] += 1
            body, ctype = PNG, "image/png"
        elif self.path == "/api":
            with lock:
                seen["api"] += 1
                seen["hdr"] = self.headers.get("X-E2E", "")
            body, ctype = b"real", "text/plain"
        elif self.path == "/seen":
            with lock: body = json.dumps(seen).encode()
            ctype = "application/json"
        else:
            body = PAGES.get(self.path, b"ok")
            if self.path == "/login":
                extra["Set-Cookie"] = "e2e_session=signed-in; Path=/; Max-Age=3600"
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        for k, v in extra.items():
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass
http.server.ThreadingHTTPServer(("127.0.0.1", 8773), H).serve_forever()
PY
setsid nohup python3 /tmp/e2e-pages.py >/tmp/e2e-pages.log 2>&1 < /dev/null &
for i in $(seq 50); do wget -qO /dev/null http://127.0.0.1:8773/ && exit 0; sleep 0.2; done
cat /tmp/e2e-pages.log; exit 1`

type browserFeatures struct {
	j *sandboxJourney
	// rules says the session took its create-time request rules; false
	// where request rules are switched off.
	rules bool
	// mocked says rulesLive loaded /page while its mock rule was live, so
	// the capture buffer holds an /api entry the mock handled.
	mocked bool
}

// browserCreateRules are the session's create-time request rules: /api
// carries an X-E2E header, and images never leave.
var browserCreateRules = map[string]any{
	"request_rules":        []map[string]any{{"id": "hdr", "url": "**/api", "action": "modify", "set_headers": map[string]string{"X-E2E": "journey"}}},
	"block_resource_types": []string{"image"},
}

// create opens a browser session with a locale, timezone, viewport, dialog
// policy and request rules. It has no web access: its browser may then load
// the session's own localhost, where the test pages are served. Where request rules are switched off it opens
// the session without them.
func (b *browserFeatures) create(t *testing.T) {
	j := b.j
	j.key, _ = j.tg.scopedKeyWithID(t, j.cleanupOwner(t), "sandbox", "deploy:write", "sandboxes:write")
	body := map[string]any{"browser": true, "ram_mb": 2048, "locale": "de-DE", "timezone": "Europe/Berlin",
		"viewport": map[string]any{"width": 1024, "height": 700}, "dialogs": "accept", "labels": map[string]string{"e2ej": j.label}, "preset": "codex"}
	for k, v := range browserCreateRules {
		body[k] = v
	}
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", body, j.key)
	if code := problemCode(res.body); code == "sandbox_browser_request_rules_unavailable" || notReleased(code, res.body) {
		t.Logf("request rules are switched off here; the session starts without them")
		delete(body, "request_rules")
		delete(body, "block_resource_types")
		res = j.tg.apiCall(http.MethodPost, "/v1/sandboxes", body, j.key)
	} else {
		b.rules = true
	}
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

func (b *browserFeatures) serve(t *testing.T) {
	b.j.mustRun(t, "", browserFeaturesServer)
}

// pageURL is a test page as the session's browser reaches it.
func pageURL(path string) string {
	return "http://127.0.0.1:" + strconv.Itoa(browserFeaturesPort) + path
}

// browserActionEnd is an ended action as GET /v1/sandboxes/{id}/actions/{seq}
// answers it.
type browserActionEnd struct {
	Seq           int             `json:"seq"`
	State         string          `json:"state"`
	ExitCode      *int            `json:"exit_code"`
	Result        json.RawMessage `json:"result"`
	Output        string          `json:"output"`
	ScreenshotURL string          `json:"screenshot_url"`
	PDFURL        string          `json:"pdf_url"`
}

// notReleased says a refusal comes from an API that predates a field the
// journey sent: it reads unknown JSON fields as malformed. Such a feature is
// not released where the journey runs, as with its *_unavailable code.
func notReleased(code string, body []byte) bool {
	return code == "validation_failed" && strings.Contains(string(body), "unknown field")
}

// act runs one browser action and waits for its end. A refused action
// answers its problem code, or "not_released" when the API predates one of
// its fields; an action that ran answers "".
func (b *browserFeatures) act(t *testing.T, body map[string]any) (browserActionEnd, string) {
	t.Helper()
	j := b.j
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+j.id+"/actions", body, j.key)
	if res.err != nil {
		t.Fatalf("%v action: %v", body["kind"], res.err)
	}
	if res.status/100 != 2 {
		if code := problemCode(res.body); notReleased(code, res.body) {
			return browserActionEnd{}, "not_released"
		} else if code != "" {
			t.Logf("%v action refused: %s", body["kind"], tail(string(res.body), 400))
			return browserActionEnd{}, code
		}
		t.Fatalf("%v action: %s", body["kind"], j.tg.redact(res.String()))
	}
	var accepted struct {
		Seq int `json:"seq"`
	}
	if json.Unmarshal(res.body, &accepted) != nil || accepted.Seq == 0 {
		t.Fatalf("%v action answered no seq: %s", body["kind"], tail(string(res.body), 300))
	}
	for deadline := time.Now().Add(2 * time.Minute); ; {
		got := j.tg.apiCall(http.MethodGet, "/v1/sandboxes/"+j.id+"/actions/"+strconv.Itoa(accepted.Seq)+"?wait=20", nil, j.key)
		var end browserActionEnd
		if got.status != http.StatusOK || json.Unmarshal(got.body, &end) != nil {
			t.Fatalf("read %v action: %s", body["kind"], j.tg.redact(got.String()))
		}
		if end.State == "done" {
			return end, ""
		}
		if time.Now().After(deadline) {
			t.Fatalf("%v action still %s after two minutes", body["kind"], end.State)
		}
	}
}

// mustAct runs an action that must end cleanly. When the action is
// refused with one of skipCodes, the check skips: that feature is switched
// off where the journey runs.
func (b *browserFeatures) mustAct(t *testing.T, body map[string]any, skipCodes ...string) browserActionEnd {
	t.Helper()
	end, code := b.act(t, body)
	if code != "" {
		for _, c := range append(skipCodes, "not_released") {
			if code == c {
				t.Skipf("%v is switched off here (%s)", body["kind"], code)
			}
		}
		t.Fatalf("%v action refused: %s", body["kind"], code)
	}
	if end.ExitCode == nil || *end.ExitCode != 0 {
		t.Fatalf("%v action ended %s: %s", body["kind"], end.State, tail(end.Output+string(end.Result), 500))
	}
	return end
}

// open navigates to a test page and waits for its network to settle.
func (b *browserFeatures) open(t *testing.T, path string) {
	t.Helper()
	b.mustAct(t, map[string]any{"kind": "navigate", "url": pageURL(path)})
	// A plain wait: a network_idle wait is a form action, switched off apart.
	b.mustAct(t, map[string]any{"kind": "wait", "wait_for": "ms", "wait_ms": 1500})
}

// title is the current page's title, from a snapshot.
func (b *browserFeatures) title(t *testing.T) string {
	t.Helper()
	end := b.mustAct(t, map[string]any{"kind": "snapshot"})
	var page struct {
		Title string `json:"title"`
	}
	if json.Unmarshal(end.Result, &page) != nil {
		t.Fatalf("snapshot answered no page: %s", tail(string(end.Result), 300))
	}
	return page.Title
}

type browserSeen struct {
	Img int    `json:"img"`
	API int    `json:"api"`
	Hdr string `json:"hdr"`
}

// seen is what the session's test server received.
func (b *browserFeatures) seen(t *testing.T) browserSeen {
	t.Helper()
	out := b.j.mustRun(t, "", "wget -qO- "+pageURL("/seen"))
	var s browserSeen
	if i := strings.Index(out, "{"); i < 0 || json.Unmarshal([]byte(out[i:]), &s) != nil {
		t.Fatalf("the test server's /seen answered %q", out)
	}
	return s
}

// localeAndViewport: the page sees the session's language, timezone and
// window width.
func (b *browserFeatures) localeAndViewport(t *testing.T) {
	b.open(t, "/locale")
	if got, want := b.title(t), "de-DE|Europe/Berlin|1024"; got != want {
		t.Errorf("the page saw %q, want %q", got, want)
	}
}

// rulesFromCreate: with the create-time rules the image never reaches the
// server and /api carries the header; the session and the rules route show
// the rules, applied, with hits; the CLI reads them too.
func (b *browserFeatures) rulesFromCreate(t *testing.T) {
	if !b.rules {
		t.Skip("request rules are switched off here")
	}
	j := b.j
	b.open(t, "/page")
	if got := b.title(t); got != "api:real" {
		t.Errorf("the page title is %q, want api:real (the /api fetch ran)", got)
	}
	if s := b.seen(t); s.Img != 0 || s.API < 1 || s.Hdr != "journey" {
		t.Errorf("the server saw %+v; want no image and /api with X-E2E journey", s)
	}
	var session struct {
		RequestRules       []map[string]any `json:"request_rules"`
		BlockResourceTypes []string         `json:"block_resource_types"`
	}
	if res := j.tg.apiCall(http.MethodGet, "/v1/sandboxes/"+j.id, nil, j.key); json.Unmarshal(res.body, &session) != nil ||
		len(session.RequestRules) != 1 || len(session.BlockResourceTypes) != 1 {
		t.Errorf("the session read does not show its rules: %s", tail(string(res.body), 500))
	}
	view := b.rulesView(t, j.tg.apiCall(http.MethodGet, "/v1/sandboxes/"+j.id+"/browser/request-rules", nil, j.key))
	if view.Revision != 1 || view.AppliedRevision != 1 || view.hits("hdr") < 1 || view.hits("preset") < 1 {
		t.Errorf("the rules route answered %+v; want revision 1 applied, hits on hdr and the preset", view)
	}
	cli := j.tg.exec(t, j.key, "", time.Minute, "sandbox", "browser", "rule", "get", j.id, "--json")
	if cli.exit != 0 || !strings.Contains(string(cli.stdout), `"hdr"`) {
		t.Errorf("gregale sandbox browser rule get: exit %d %s", cli.exit, cli.problem())
	}
}

type browserRulesView struct {
	Revision        int64 `json:"revision"`
	AppliedRevision int64 `json:"applied_revision"`
	Hits            []struct {
		ID   string `json:"id"`
		Hits int64  `json:"hits"`
	} `json:"hits"`
}

func (v browserRulesView) hits(id string) int64 {
	for _, h := range v.Hits {
		if h.ID == id {
			return h.Hits
		}
	}
	return 0
}

func (b *browserFeatures) rulesView(t *testing.T, res httpResult) browserRulesView {
	t.Helper()
	var v browserRulesView
	if res.err != nil || res.status != http.StatusOK || json.Unmarshal(res.body, &v) != nil {
		t.Fatalf("request rules: %s", b.j.tg.redact(res.String()))
	}
	return v
}

// putRules replaces the session's rules and waits until the guest applied
// revision want. The PUT answers 202 when the guest has not applied them
// within its wait; the rules route then shows when it has.
func (b *browserFeatures) putRules(t *testing.T, body map[string]any, want int64) browserRulesView {
	t.Helper()
	j := b.j
	route := "/v1/sandboxes/" + j.id + "/browser/request-rules"
	res := j.tg.apiCall(http.MethodPut, route, body, j.key)
	var v browserRulesView
	if res.err != nil || (res.status != http.StatusOK && res.status != http.StatusAccepted) || json.Unmarshal(res.body, &v) != nil {
		t.Fatalf("PUT request rules: %s", j.tg.redact(res.String()))
	}
	if v.Revision != want {
		t.Fatalf("the PUT answered %+v; want revision %d", v, want)
	}
	for deadline := time.Now().Add(time.Minute); v.AppliedRevision < want; {
		if time.Now().After(deadline) {
			t.Fatalf("the guest has not applied revision %d after a minute: %+v", want, v)
		}
		time.Sleep(2 * time.Second)
		v = b.rulesView(t, j.tg.apiCall(http.MethodGet, route, nil, j.key))
	}
	return v
}

// rulesLive: a PUT replaces the rules with a mock of /api while the session
// runs; the page gets the mock's answer, the server never sees the request,
// and images load again because the preset is gone.
func (b *browserFeatures) rulesLive(t *testing.T) {
	if !b.rules {
		t.Skip("request rules are switched off here")
	}
	before := b.seen(t)
	b.putRules(t, map[string]any{
		"request_rules": []map[string]any{{"id": "mock", "url": "**/api", "action": "mock", "status": 200,
			"headers": map[string]string{"Content-Type": "text/plain"}, "body": "mocked"}}}, 2)
	// An empty body clears the rules; it runs however this check ends, so
	// the later checks see none.
	t.Cleanup(func() { b.putRules(t, map[string]any{}, 3) })
	b.open(t, "/page")
	b.mocked = true
	if got := b.title(t); got != "api:mocked" {
		t.Errorf("the page title is %q, want api:mocked", got)
	}
	if s := b.seen(t); s.API != before.API || s.Img <= before.Img {
		t.Errorf("the server saw %+v after %+v; want no new /api and the image loaded", s, before)
	}
}

// capture: the network read finds /api (marked mocked when rulesLive loaded
// the page under its mock rule) and the console read finds the page's log line.
func (b *browserFeatures) capture(t *testing.T) {
	b.open(t, "/page")
	network := b.mustAct(t, map[string]any{"kind": "network", "url_contains": "/api", "limit": 50})
	var read struct {
		Entries []struct {
			URL     string `json:"url"`
			Status  int    `json:"status"`
			Rule    string `json:"rule"`
			Handled string `json:"handled"`
		} `json:"entries"`
	}
	if json.Unmarshal(network.Result, &read) != nil || len(read.Entries) == 0 {
		t.Fatalf("the network read found no /api request: %s", tail(string(network.Result), 500))
	}
	if b.mocked {
		marked := false
		for _, e := range read.Entries {
			marked = marked || (e.Rule == "mock" && e.Handled == "mocked")
		}
		if !marked {
			t.Errorf("no /api entry is marked as handled by the mock rule: %s", tail(string(network.Result), 500))
		}
	}
	console := b.mustAct(t, map[string]any{"kind": "console", "limit": 100})
	if !strings.Contains(string(console.Result), "e2e-console-line") {
		t.Errorf("the console read lacks the page's log line: %s", tail(string(console.Result), 500))
	}
}

// formActions: select, check and type by CSS selector, then a click whose
// handler writes the values into the title.
func (b *browserFeatures) formActions(t *testing.T) {
	b.open(t, "/form")
	off := "sandbox_browser_form_actions_unavailable"
	b.mustAct(t, map[string]any{"kind": "select", "selector": "#color", "values": []string{"blue"}}, off)
	b.mustAct(t, map[string]any{"kind": "check", "selector": "#agree", "checked": true}, off)
	b.mustAct(t, map[string]any{"kind": "type", "selector": "#name", "text": "Ada"}, off)
	b.mustAct(t, map[string]any{"kind": "click", "selector": "#go"}, off)
	if got := b.title(t); got != "form:blue:true:Ada" {
		t.Errorf("after the form actions the title is %q, want form:blue:true:Ada", got)
	}
}

// dialog: the session's dialog policy is accept, so a confirm() answers
// true without the caller answering it.
func (b *browserFeatures) dialog(t *testing.T) {
	b.open(t, "/form")
	// A snapshot ref, not a CSS selector: selectors are form actions,
	// switched off apart from dialogs.
	b.mustAct(t, map[string]any{"kind": "click", "ref": b.ref(t, "button", "Ask")})
	if got := b.title(t); got != "confirm:true" {
		t.Errorf("after the confirm the title is %q, want confirm:true", got)
	}
}

// ref is the snapshot ref of the visible element with this role and name.
func (b *browserFeatures) ref(t *testing.T, role, name string) int {
	t.Helper()
	end := b.mustAct(t, map[string]any{"kind": "snapshot"})
	var page struct {
		Elements []struct {
			Ref  int    `json:"ref"`
			Role string `json:"role"`
			Name string `json:"name"`
		} `json:"elements"`
	}
	if json.Unmarshal(end.Result, &page) != nil {
		t.Fatalf("snapshot answered no page: %s", tail(string(end.Result), 300))
	}
	for _, e := range page.Elements {
		if e.Role == role && e.Name == name {
			return e.Ref
		}
	}
	t.Fatalf("the snapshot has no %s %q: %s", role, name, tail(string(end.Result), 500))
	return 0
}

// pdfAndScreenshot: a pdf action keeps a PDF and a full-page screenshot is
// taller than the viewport; both download through their action's URL.
func (b *browserFeatures) pdfAndScreenshot(t *testing.T) {
	b.open(t, "/form")
	pdf := b.mustAct(t, map[string]any{"kind": "pdf", "pdf": map[string]any{"format": "A4"}})
	if pdf.PDFURL == "" {
		t.Fatalf("the pdf action kept no PDF: %s", tail(string(pdf.Result), 300))
	}
	if got := b.download(t, pdf.PDFURL); !strings.HasPrefix(string(got), "%PDF") {
		t.Errorf("the kept PDF does not start with %%PDF (%d bytes)", len(got))
	}
	shot := b.mustAct(t, map[string]any{"kind": "snapshot", "screenshot": true, "full_page": true})
	if shot.ScreenshotURL == "" {
		t.Fatalf("the full-page snapshot kept no screenshot")
	}
	if img := b.download(t, shot.ScreenshotURL); len(img) < 1024 {
		t.Errorf("the full-page screenshot is %d bytes", len(img))
	}
}

// download reads a kept file through its signed or API URL.
func (b *browserFeatures) download(t *testing.T, raw string) []byte {
	t.Helper()
	j := b.j
	path := raw
	if u, err := url.Parse(raw); err == nil && u.IsAbs() {
		path = u.RequestURI()
	}
	res := j.tg.apiCall(http.MethodGet, path, nil, j.key)
	if res.err != nil || res.status != http.StatusOK {
		t.Fatalf("download %s: %s", path, j.tg.redact(res.String()))
	}
	return res.body
}

// loginExport: after a page sets a cookie, storage_state_export writes a
// Playwright storage state holding it to the workspace.
func (b *browserFeatures) loginExport(t *testing.T) {
	j := b.j
	b.open(t, "/login")
	end := b.mustAct(t, map[string]any{"kind": "storage_state_export"})
	var out struct {
		Path    string `json:"path"`
		Cookies int    `json:"cookies"`
	}
	if json.Unmarshal(end.Result, &out) != nil || out.Cookies < 1 || out.Path == "" {
		t.Fatalf("the export answered %s", tail(string(end.Result), 300))
	}
	state := j.mustRun(t, "", "cat "+out.Path)
	if !strings.Contains(state, `"e2e_session"`) || !strings.Contains(state, `"cookies"`) {
		t.Errorf("the exported state lacks the page's cookie: %s", tail(state, 300))
	}
}
