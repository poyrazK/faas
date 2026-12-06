//go:build metal

// adr: 20261205144118 §3 — a browser session started as a device renders
// its pages as that device: viewport, device scale, touch, and the user
// agent in navigator and on the wire, with {chrome} replaced by the
// session's Chromium version. A context a client creates keeps its own
// device override.
package fcvm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// sandboxDeviceProbe serves one page on 127.0.0.1, opens it in the
// session's Chromium through DevTools, and prints what the page reported in
// its title, with the User-Agent header the page was fetched with. Then,
// as Playwright's newContext({viewport}) does, it creates a browser
// context, opens a page in it and sets that page's own device override,
// and reports whether Chromium took it.
const sandboxDeviceProbe = `
const http = require('http');
let ua = '';
// The viewport meta tag makes the layout viewport the device's width: a
// mobile page without one lays out at 980 px, as on a real phone.
const page = '<meta name="viewport" content="width=device-width,initial-scale=1"><script>' +
  'const o = {w: innerWidth, h: innerHeight, sw: screen.width, dpr: devicePixelRatio, touch: navigator.maxTouchPoints,' +
  ' coarse: matchMedia("(pointer: coarse)").matches, ua: navigator.userAgent, platform: navigator.platform,' +
  ' hints: navigator.userAgentData ? [navigator.userAgentData.platform, navigator.userAgentData.mobile] : null};' +
  'document.title = "R" + JSON.stringify(o);' +
  '</script>';
async function clientOverride(url) {
  const ws = new WebSocket(url);
  await new Promise((r, j) => { ws.onopen = r; ws.onerror = j; });
  let id = 0;
  const call = (method, params, sessionId) => new Promise((r) => {
    const n = ++id;
    ws.addEventListener('message', function on(ev) {
      const m = JSON.parse(ev.data);
      if (m.id === n) { ws.removeEventListener('message', on); r(m); }
    });
    ws.send(JSON.stringify(sessionId ? {id: n, method, params, sessionId} : {id: n, method, params}));
  });
  const ctx = (await call('Target.createBrowserContext', {})).result.browserContextId;
  const target = (await call('Target.createTarget', {url: 'about:blank', browserContextId: ctx})).result.targetId;
  const session = (await call('Target.attachToTarget', {targetId: target, flatten: true})).result.sessionId;
  await new Promise((r) => setTimeout(r, 500));
  const said = (m) => m.error ? m.error.message : 'ok';
  const metrics = said(await call('Emulation.setDeviceMetricsOverride', {width: 1000, height: 700, deviceScaleFactor: 1, mobile: false}, session));
  const agent = said(await call('Emulation.setUserAgentOverride', {userAgent: 'Client/1.0'}, session));
  ws.close();
  return metrics + ' ' + agent;
}
http.createServer((req, res) => { ua = req.headers['user-agent'] || ''; res.setHeader('Content-Type', 'text/html'); res.end(page); }).listen(8766, '127.0.0.1', async () => {
  await fetch('http://127.0.0.1:9222/json/new?http://127.0.0.1:8766/', {method: 'PUT'});
  for (let i = 0; i < 80; i++) {
    const list = await (await fetch('http://127.0.0.1:9222/json/list')).json();
    const t = list.find((x) => x.title.startsWith('R{'));
    if (t) {
      const o = JSON.parse(t.title.slice(1).replace(/&quot;/g, '"').replace(/&amp;/g, '&'));
      o.header = ua;
      const version = await (await fetch('http://127.0.0.1:9222/json/version')).json();
      o.client = await clientOverride(version.webSocketDebuggerUrl);
      console.log(JSON.stringify(o)); process.exit(0);
    }
    await new Promise((r) => setTimeout(r, 250));
  }
  const titles = (await (await fetch('http://127.0.0.1:9222/json/list')).json()).map((x) => x.url + ' ' + x.title);
  console.log('timeout ' + JSON.stringify(titles)); process.exit(1);
});
`

func TestMetalSandboxBrowserDevice(t *testing.T) {
	m, base := newWebMetalManager(t)
	req := webMetalWake(t, base, "sbx-web-device")
	req.Browser = true
	pixel, _ := api.LookupSandboxDevice("pixel-8")
	v := pixel.Viewport
	req.Device = api.SandboxDeviceSettings{Viewport: &v, UserAgent: pixel.UserAgent}
	if _, err := m.WakeSandbox(context.Background(), req); err != nil {
		t.Fatalf("wake a browser session: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })

	script := "echo " + base64.StdEncoding.EncodeToString([]byte(sandboxDeviceProbe)) +
		" | base64 -d > /tmp/device-probe.js && node /tmp/device-probe.js"
	out, code := userExec(t, m, req.Instance, req.SandboxID, script)
	if code != 0 {
		t.Fatalf("probe (exit %d): %q", code, out)
	}
	t.Logf("page saw %s", strings.TrimSpace(out))
	var got struct {
		W        int     `json:"w"`
		H        int     `json:"h"`
		SW       int     `json:"sw"`
		DPR      float64 `json:"dpr"`
		Touch    int     `json:"touch"`
		Coarse   bool    `json:"coarse"`
		UA       string  `json:"ua"`
		Platform string  `json:"platform"`
		Hints    []any   `json:"hints"`
		Header   string  `json:"header"`
		Client   string  `json:"client"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("probe output %q: %v", out, err)
	}
	if got.W != 412 || got.H != 915 || got.SW != 412 || got.DPR != 2.625 || got.Touch < 1 || !got.Coarse {
		t.Errorf("viewport %dx%d screen %d @%g touch %d coarse %v; want 412x915, screen 412, @2.625 with touch",
			got.W, got.H, got.SW, got.DPR, got.Touch, got.Coarse)
	}
	version := regexp.MustCompile(`Chrome/\d+\.\d+\.\d+\.\d+ Mobile`)
	if !strings.Contains(got.UA, "Pixel 8") || !version.MatchString(got.UA) || got.Header != got.UA || got.Platform != "Linux armv8l" {
		t.Errorf("user agent %q header %q platform %q; want the Pixel 8 one with Chromium's version, on the wire too", got.UA, got.Header, got.Platform)
	}
	// The client hints say what the user agent says.
	if len(got.Hints) != 2 || got.Hints[0] != "Android" || got.Hints[1] != true {
		t.Errorf("navigator.userAgentData %v; want [Android true]", got.Hints)
	}
	// The session's device leaves a customer's own context override free.
	if got.Client != "ok ok" {
		t.Errorf("a client's device and user agent overrides = %q, want ok ok", got.Client)
	}
}
