// adr: 20261230093736
package issues

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const chromeUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.7444.12 Safari/537.36"

var browserNow = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

func browserEvent(edit func(*api.IssueBrowserEvent)) api.IssueBrowserEvent {
	in := api.IssueBrowserEvent{
		EventID: "0b8f8a52-6f0e-4d0c-9f3c-0a1b2c3d4e5f", OccurredAt: browserNow, ExceptionType: "TypeError",
		Message:    "Cannot read properties of undefined (reading 'total')",
		StackTrace: "TypeError: x\n    at Ue (https://shop.example/assets/index-BsK2a9f1.js:1:4821)\n    at https://shop.example/assets/vendor-Qm3xT7aa.js:9:12",
		Page:       "/cart",
	}
	if edit != nil {
		edit(&in)
	}
	return in
}

func normalizeBrowserTest(t *testing.T, edit func(*api.IssueBrowserEvent)) (api.IssueEvent, string) {
	t.Helper()
	event, fingerprint, _, err := NormalizeBrowser(browserEvent(edit), chromeUA, browserNow, api.PlanHobby.IssueLimits(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return event, fingerprint
}

func TestNormalizeBrowserKeepsOnlyTheAgreedData(t *testing.T) {
	event, _ := normalizeBrowserTest(t, func(in *api.IssueBrowserEvent) {
		in.Page = "https://user:hunter2@shop.example/cart?coupon=SECRET1#frag-SECRET2"
		in.Message = "Failed to fetch https://user:SECRET3@api.example/pay?card=SECRET4"
		in.StackTrace = "TypeError: at https://shop.example/x?t=SECRET5\n    at Ue (https://shop.example/a.js?v=SECRET6:1:4821)"
		in.UserID = "u_42"
		in.Activity = []api.IssueBrowserActivity{
			{OccurredAt: browserNow, Kind: "navigation", Path: "/cart?step=SECRET7"},
			{OccurredAt: browserNow, Kind: "request", Method: "POST", Path: "https://api.example/pay?card=SECRET8", Status: 502},
			{OccurredAt: browserNow, Kind: "request", Method: "GET", Path: "/me"},
			{OccurredAt: browserNow, Kind: "click", Path: "/SECRET9"},
			{OccurredAt: browserNow, Kind: "request", Method: "SECRET 10", Path: "/me"},
		}
	})
	raw, _ := json.Marshal(event)
	for _, secret := range []string{"SECRET", "hunter2", "Macintosh", "AppleWebKit"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("stored event contains %q: %s", secret, raw)
		}
	}
	if event.Route != "/cart" || event.SourceKind != "browser" || *event.Browser != (api.IssueBrowserContext{Name: "Chrome", Version: "143", UserID: "u_42"}) {
		t.Fatalf("context = %q %q %+v", event.Route, event.SourceKind, event.Browser)
	}
	var got []string
	for _, b := range event.Breadcrumbs {
		got = append(got, b.Message)
	}
	if strings.Join(got, "|") != "Page changed to /cart|POST /pay: 502|GET /me: no response" || event.BreadcrumbsDropped != 2 {
		t.Fatalf("breadcrumbs = %q, dropped %d", got, event.BreadcrumbsDropped)
	}
	if f := event.Frames[0]; f.File != "https://shop.example/a.js" || f.Line != 1 || f.Column != 4821 || f.Function != "Ue" || !f.InApp {
		t.Fatalf("frame = %+v", f)
	}
}

// The page decides what it sends, so no address may need to be a valid one.
func TestBrowserPathKeepsNoHostOrCredentials(t *testing.T) {
	for in, want := range map[string]string{
		"/cart?a=1#b":                           "/cart",
		"cart":                                  "/cart",
		"https://user:pw@shop.example/100%?x=1": "/100%",
		"//user:pw@shop.example/x":              "/x",
		"https://shop.example?mail=a@b.c":       "/",
		"HTTPS://u:p@shop.example":              "/",
		"data:text/html,secret":                 "",
		"about:blank":                           "",
		"":                                      "",
	} {
		if got := browserPath(in); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"fetch https://shop.example?email=jane@corp.com failed":   "fetch https://shop.example failed",
		"at f (https://u:p@shop.example/a.js?v=x@y:1:22)":         "at f (https://shop.example/a.js:1:22)",
		"fetch https://shop.example/100%?email=jane@corp.com now": "fetch https://shop.example/100% now",
	} {
		if got := stripAddressQueries(in); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
}

func TestBrowserStackFormats(t *testing.T) {
	for name, tc := range map[string]struct {
		stack    string
		function string
	}{
		"chrome":       {"Error: x\n    at async load (https://a.example/m.js:3:7)", "load"},
		"chrome bare":  {"Error: x\n    at https://a.example/m.js:3:7", ""},
		"firefox":      {"load@https://a.example/m.js:3:7", "load"},
		"firefox bare": {"@https://a.example/m.js:3:7", ""},
		"safari":       {"global code@https://a.example/m.js:3:7", "global code"},
	} {
		frames, _ := parseBrowserStack(tc.stack)
		if len(frames) != 1 || frames[0] != (api.IssueFrame{File: "https://a.example/m.js", Function: tc.function, Line: 3, Column: 7, InApp: true}) {
			t.Errorf("%s: %+v", name, frames)
		}
	}
}

func TestBrowserGrouping(t *testing.T) {
	event, base := normalizeBrowserTest(t, nil)
	if explained := ExplainGrouping(event, GroupingVersionFor(event), base); explained == nil || explained.Basis != "browser-script" || explained.Frames[0].File != "/assets/index-*.js" {
		t.Fatalf("explanation = %+v", explained)
	}
	for name, tc := range map[string]struct {
		edit func(*api.IssueBrowserEvent)
		same bool
	}{
		"next build": {func(in *api.IssueBrowserEvent) {
			in.StackTrace = "    at q (https://cdn.example/assets/index-Zx81_pQr.js:1:9)"
		}, true},
		"other page": {func(in *api.IssueBrowserEvent) { in.Page = "/checkout" }, true},
		"other script": {func(in *api.IssueBrowserEvent) {
			in.StackTrace = "    at q (https://shop.example/assets/admin-BsK2a9f1.js:1:9)"
		}, false},
		"other message": {func(in *api.IssueBrowserEvent) { in.Message = "x is not a function" }, false},
	} {
		if _, got := normalizeBrowserTest(t, tc.edit); (got == base) != tc.same {
			t.Errorf("%s: same group = %v", name, got == base)
		}
	}
	// With source maps the original function decides, whatever the message.
	mapped := event
	mapped.Symbolication = &api.IssueSymbolicationResult{MappedFrames: 1}
	mapped.Frames = []api.IssueFrame{{File: "/src/cart.ts", Function: "total", Line: 4, InApp: true}}
	first, _ := groupingResult(mapped)
	mapped.Message = "another"
	if second, _ := groupingResult(mapped); first != second || first == base {
		t.Fatal("mapped frames should group by original file and function")
	}
}

func TestStableScriptPath(t *testing.T) {
	for in, want := range map[string]string{
		"https://a.example/assets/index-aB-x9Kd2.js":               "/assets/index-*.js",
		"https://a.example/assets/index-BsKaqfxy.js":               "/assets/index-*.js",
		"https://a.example/_next/static/chunks/4bd1b696-0f3e2d.js": "/_next/static/chunks/*-0f3e2d.js",
		"https://a.example/static/js/main.3f2a1b9c.chunk.js":       "/static/js/main.*.chunk.js",
		"https://a.example/js/checkout-settings.js":                "/js/checkout-settings.js",
		"https://a.example/js/myShoppingCart.js":                   "/js/myShoppingCart.js",
	} {
		if got := stableScriptPath(in); got != want {
			t.Errorf("%s = %s, want %s", in, got, want)
		}
	}
}

func TestBrowserNoiseIsFiltered(t *testing.T) {
	for name, tc := range map[string]struct {
		message, stack string
		filtered       bool
	}{
		"extension":        {"x", "    at f (chrome-extension://abc/c.js:1:2)", true},
		"safari extension": {"x", "f@safari-web-extension://abc/c.js:1:2", true},
		"hidden script":    {"Script error.", "", true},
		"extension on top": {"x", "    at f (chrome-extension://abc/c.js:1:2)\n    at g (https://a.example/m.js:1:2)", false},
		"no stack":         {"boom", "", false},
	} {
		_, _, _, err := NormalizeBrowser(browserEvent(func(in *api.IssueBrowserEvent) { in.Message, in.StackTrace = tc.message, tc.stack }), "", browserNow, api.PlanHobby.IssueLimits(), nil)
		if errors.Is(err, ErrBrowserFiltered) != tc.filtered || !tc.filtered && err != nil {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestBrowserEvidenceNeedsTheBrowserPath(t *testing.T) {
	base := api.IssueEvent{EventID: "0b8f8a52-6f0e-4d0c-9f3c-0a1b2c3d4e5f", OccurredAt: browserNow, ExceptionType: "E", Message: "m"}
	for name, edit := range map[string]func(*api.IssueEvent){
		"source kind": func(e *api.IssueEvent) { e.SourceKind = "browser" },
		"both":        func(e *api.IssueEvent) { e.SourceKind, e.GroupingStrategy = "browser", BrowserStrategy },
		"strategy":    func(e *api.IssueEvent) { e.GroupingStrategy = BrowserStrategy },
		"context":     func(e *api.IssueEvent) { e.Browser = &api.IssueBrowserContext{Name: "Chrome"} },
	} {
		event := base
		edit(&event)
		if _, _, _, err := Normalize(event, browserNow, api.PlanHobby.IssueLimits()); err == nil {
			t.Errorf("%s: a server event carried browser evidence", name)
		}
	}
}

func TestBrowserFromUserAgent(t *testing.T) {
	for header, want := range map[string]string{
		chromeUA:                "Chrome 143",
		chromeUA + " Edg/143.0": "Edge 143",
		"Mozilla/5.0 (X11; Linux x86_64; rv:146.0) Gecko/20100101 Firefox/146.0":                        "Firefox 146",
		"Mozilla/5.0 (Macintosh) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.1 Safari/605.1.15": "Safari 19",
		"curl/8.7.1": " ",
	} {
		if name, version := browserFromUserAgent(header); name+" "+version != want {
			t.Errorf("%s = %s %s, want %s", header, name, version, want)
		}
	}
}
