//go:build metal

// adr: 20261204171327 §3 — a browser session started with a locale,
// timezone and location shows them to its pages: navigator.language, the
// Accept-Language header, Intl's zone and the Geolocation API's answer.
package fcvm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// sandboxLocaleProbe serves one page on 127.0.0.1 (a secure context, which
// the Geolocation API needs), opens it in the session's Chromium through
// DevTools, and prints what the page reported in its title (which
// /json/list HTML-escapes).
const sandboxLocaleProbe = `
const http = require('http');
let accept = '';
const page = '<script>' +
  'const o = {lang: navigator.language, langs: navigator.languages, tz: Intl.DateTimeFormat().resolvedOptions().timeZone,' +
  ' month: new Date(2026, 0, 15).toLocaleDateString(undefined, {month: "long"})};' +
  'const done = () => { document.title = "R" + JSON.stringify(o); };' +
  'navigator.geolocation.getCurrentPosition(p => { o.geo = [p.coords.latitude, p.coords.longitude, p.coords.accuracy]; done(); },' +
  ' e => { o.geoerr = e.message; done(); }, {timeout: 10000});' +
  '</script>';
http.createServer((req, res) => { accept = req.headers['accept-language'] || ''; res.end(page); }).listen(8765, '127.0.0.1', async () => {
  await fetch('http://127.0.0.1:9222/json/new?http://127.0.0.1:8765/', {method: 'PUT'});
  for (let i = 0; i < 80; i++) {
    const list = await (await fetch('http://127.0.0.1:9222/json/list')).json();
    const t = list.find((x) => x.title.startsWith('R{'));
    if (t) { const o = JSON.parse(t.title.slice(1).replace(/&quot;/g, '"').replace(/&amp;/g, '&')); o.accept = accept; console.log(JSON.stringify(o)); process.exit(0); }
    await new Promise((r) => setTimeout(r, 250));
  }
  console.log('timeout'); process.exit(1);
});
`

func TestMetalSandboxBrowserLocale(t *testing.T) {
	m, base := newWebMetalManager(t)
	req := webMetalWake(t, base, "sbx-web-locale")
	req.Browser = true
	req.Locale = api.SandboxLocaleSettings{Locale: "de-DE", Timezone: "Asia/Tokyo",
		Geo: &api.SandboxGeolocation{Latitude: 52.52, Longitude: 13.405, Accuracy: 50}}
	if _, err := m.WakeSandbox(context.Background(), req); err != nil {
		t.Fatalf("wake a browser session: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })

	script := "echo " + base64.StdEncoding.EncodeToString([]byte(sandboxLocaleProbe)) +
		" | base64 -d > /tmp/locale-probe.js && node /tmp/locale-probe.js"
	out, code := userExec(t, m, req.Instance, req.SandboxID, script)
	if code != 0 {
		t.Fatalf("probe (exit %d): %q", code, out)
	}
	t.Logf("page saw %s", strings.TrimSpace(out))
	var got struct {
		Lang   string    `json:"lang"`
		TZ     string    `json:"tz"`
		Month  string    `json:"month"`
		Geo    []float64 `json:"geo"`
		GeoErr string    `json:"geoerr"`
		Accept string    `json:"accept"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("probe output %q: %v", out, err)
	}
	if got.Lang != "de-DE" || !strings.HasPrefix(got.Accept, "de-DE") || got.TZ != "Asia/Tokyo" || got.Month != "Januar" {
		t.Errorf("language %q accept %q zone %q month %q; want de-DE, de-DE…, Asia/Tokyo, Januar", got.Lang, got.Accept, got.TZ, got.Month)
	}
	if len(got.Geo) != 3 || got.Geo[0] != 52.52 || got.Geo[1] != 13.405 || got.Geo[2] != 50 {
		t.Errorf("geolocation %v (error %q); want [52.52 13.405 50]", got.Geo, got.GeoErr)
	}
}
