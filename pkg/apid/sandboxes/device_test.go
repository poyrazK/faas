// adr: 20261205144118 §1 — a browser session names a device preset or a
// viewport, and a user agent; the resolved device is stored as admitted and
// shown on reads; desktop and plain sessions are refused.
package sandboxes_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCreateStoresDevice(t *testing.T) {
	f := newFixture(t)
	f.h.Browser, f.h.DesktopBase = true, true
	iphone, _ := api.LookupSandboxDevice("iphone-15")
	sb, code := f.create(t, pro(), `{"preset":"codex","browser":true,"device":"iphone-15"}`)
	got := f.store.admitted.Device
	if code != http.StatusCreated || got.Device != "iphone-15" || got.Viewport == nil || *got.Viewport != iphone.Viewport ||
		got.UserAgent != iphone.UserAgent {
		t.Fatalf("create = %d admitted %+v", code, got)
	}
	if sb.Device != "iphone-15" || sb.Viewport == nil || *sb.Viewport != iphone.Viewport || sb.UserAgent != iphone.UserAgent {
		t.Fatalf("view = %q %+v %q", sb.Device, sb.Viewport, sb.UserAgent)
	}

	// A user agent overrides the preset's; an explicit viewport's scale
	// defaults to 1 and keeps the desktop user agent.
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true,"device":"pixel-8","user_agent":"Agent/{chrome}"}`); code != http.StatusCreated ||
		f.store.admitted.Device.UserAgent != "Agent/{chrome}" || f.store.admitted.Device.Viewport.Width != 412 {
		t.Fatalf("override = %d admitted %+v", code, f.store.admitted.Device)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true,"viewport":{"width":1024,"height":768}}`); code != http.StatusCreated ||
		*f.store.admitted.Device.Viewport != (api.SandboxViewport{Width: 1024, Height: 768, Scale: 1}) ||
		f.store.admitted.Device.UserAgent != "" || f.store.admitted.Device.Device != "" {
		t.Fatalf("viewport = %d admitted %+v", code, f.store.admitted.Device)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true}`); code != http.StatusCreated || !f.store.admitted.Device.IsZero() {
		t.Fatalf("unset = %d admitted %+v", code, f.store.admitted.Device)
	}
}

func TestCreateRefusesDevice(t *testing.T) {
	f := newFixture(t)
	f.h.Browser, f.h.DesktopBase = true, true
	for name, body := range map[string]string{
		"not a browser":     `{"preset":"codex","device":"iphone-15"}`,
		"desktop":           `{"preset":"desktop","viewport":{"width":800,"height":600}}`,
		"desktop browser":   `{"preset":"desktop","browser":true,"device":"ipad"}`,
		"ua without browse": `{"preset":"codex","user_agent":"x"}`,
		"unknown device":    `{"preset":"codex","browser":true,"device":"nokia-3310"}`,
		"device+viewport":   `{"preset":"codex","browser":true,"device":"ipad","viewport":{"width":800,"height":600}}`,
		"too narrow":        `{"preset":"codex","browser":true,"viewport":{"width":100,"height":600}}`,
		"too tall":          `{"preset":"codex","browser":true,"viewport":{"width":800,"height":5000}}`,
		"scale too big":     `{"preset":"codex","browser":true,"viewport":{"width":800,"height":600,"scale":5}}`,
		"scale below one":   `{"preset":"codex","browser":true,"viewport":{"width":800,"height":600,"scale":0.5}}`,
		"ua newline":        `{"preset":"codex","browser":true,"user_agent":"a\nb"}`,
		"ua too long":       `{"preset":"codex","browser":true,"user_agent":"` + strings.Repeat("a", api.SandboxUserAgentMaxLen+1) + `"}`,
	} {
		var p api.Problem
		if _ = f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); p.Code != api.CodeValidation {
			t.Errorf("%s = %q, want %q", name, p.Code, api.CodeValidation)
		}
	}
}
