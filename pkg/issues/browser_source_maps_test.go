// adr: 20261230093736
package issues

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// The fixture is esbuild's minified output of two files, and the stack is
// what Chrome's engine reported when it ran.
const (
	fixtureScript = "/assets/index-BsK2a9f1.js"
	fixtureStack  = `TypeError: Cannot read properties of undefined (reading 'toFixed')
    at o (https://cdn.example/assets/index-BsK2a9f1.js:1:88)
    at https://cdn.example/assets/index-BsK2a9f1.js:1:43
    at Array.map (<anonymous>)
    at r (https://cdn.example/assets/index-BsK2a9f1.js:1:36)
    at n (https://cdn.example/assets/index-BsK2a9f1.js:1:128)
    at https://cdn.example/assets/vendor.js:1:158`
)

func fixtureMap(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/browser/index-BsK2a9f1.js.map")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func loadFixture(t *testing.T, raw []byte) BrowserMapLoader {
	t.Helper()
	parsed, err := ParseBrowserSourceMap(raw)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := parsed.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), "toFixed(2)") {
		t.Fatal("source text is stored")
	}
	if parsed, err = DecodeBrowserSourceMap(stored); err != nil {
		t.Fatal(err)
	}
	return func(paths []string) (map[string]*BrowserSourceMap, string, error) {
		if strings.Join(paths, " ") != fixtureScript+" /assets/vendor.js" {
			t.Fatalf("paths = %q", paths)
		}
		return map[string]*BrowserSourceMap{fixtureScript: parsed}, strings.Repeat("a", 64), nil
	}
}

func TestBrowserSourceMapsNameTheSource(t *testing.T) {
	report := func(message, stack string, load BrowserMapLoader) (api.IssueEvent, string) {
		t.Helper()
		event, fingerprint, _, err := NormalizeBrowser(browserEvent(func(in *api.IssueBrowserEvent) { in.Message, in.StackTrace = message, stack }), chromeUA, browserNow, api.PlanHobby.IssueLimits(), load)
		if err != nil {
			t.Fatal(err)
		}
		return event, fingerprint
	}
	load := loadFixture(t, fixtureMap(t))
	event, fingerprint := report("a", fixtureStack, load)
	want := []api.IssueFrame{
		{File: "src/cart.js", Function: "priceOf", Line: 6, Column: 21, InApp: true},
		{File: "src/cart.js", Function: "<anonymous>", Line: 2, Column: 35, InApp: true}, // called by Array.map
		{File: "src/cart.js", Function: "cartTotal", Line: 2, Column: 21, InApp: true},
		{File: "src/main.js", Function: "<anonymous>", Line: 4, Column: 20, InApp: true}, // its caller has no map
		{File: "https://cdn.example/assets/vendor.js", Line: 1, Column: 158, InApp: true},
	}
	for i, f := range event.Frames {
		if i >= len(want) || f != want[i] {
			t.Errorf("frame %d = %+v", i, f)
		}
	}
	if s := event.Symbolication; s == nil || s.MappedFrames != 4 || s.UnmappedFrames != 1 || len(s.ManifestSHA256) != 64 {
		t.Errorf("symbolication = %+v", s)
	}
	if !strings.Contains(event.StackTrace, "index-BsK2a9f1.js:1:88") {
		t.Error("the reported stack changed")
	}
	// The function decides, whatever the message says and the release is called.
	if _, other := report("b", fixtureStack, load); other != fingerprint {
		t.Error("the same function gave two issues")
	}
	// The throwing callback has no name, so the message decides as well.
	callback := "Error\n    at https://cdn.example/assets/index-BsK2a9f1.js:1:43\n    at Array.map (<anonymous>)\n    at https://cdn.example/assets/vendor.js:1:158"
	_, first := report("a", callback, load)
	if _, second := report("b", callback, load); first == second {
		t.Error("two errors of unnamed functions became one issue")
	}
	unavailable := func([]string) (map[string]*BrowserSourceMap, string, error) {
		return nil, "", ErrBrowserMapsUnavailable
	}
	if _, _, _, err := NormalizeBrowser(browserEvent(nil), chromeUA, browserNow, api.PlanHobby.IssueLimits(), unavailable); !errors.Is(err, ErrBrowserMapsUnavailable) {
		t.Errorf("err = %v", err)
	}
}

// Next.js writes sections, and one may run into the next, which then wins.
func TestBrowserSourceMapSections(t *testing.T) {
	m, err := ParseBrowserSourceMap([]byte(`{"version":3,"sections":[
		{"offset":{"line":0,"column":10},"map":{"version":3,"sources":["turbopack:///[project]/app/page.js"],"names":[],"mappings":"AAAA,UACA"}},
		{"offset":{"line":0,"column":15},"map":{"version":3,"sources":["turbopack:///[project]/node_modules/x/i.js",null],"names":["go"],"mappings":"AAAAA;CCAA"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for column, want := range map[int]string{5: "", 11: "app/page.js", 15: "app/page.js", 16: "node_modules/x/i.js", 90: "node_modules/x/i.js"} {
		got := ""
		if s, ok := m.at(api.IssueFrame{Line: 1, Column: column}); ok {
			got = m.sources[s.source]
		}
		if got != want {
			t.Errorf("column %d = %q, want %q", column, got, want)
		}
	}
	// The second line's column does not carry the section's offset, and a
	// mapping without a source names nothing.
	if s, ok := m.at(api.IssueFrame{Line: 2, Column: 2}); ok {
		t.Errorf("a mapping without a source = %+v", s)
	}
}

func TestBrowserSourcePath(t *testing.T) {
	for _, tc := range []struct {
		root, source, want string
		library            bool
	}{
		{"", "../../src/main.jsx", "src/main.jsx", false},
		{"", "../../../node_modules/react/index.js", "node_modules/react/index.js", true},
		{"", "webpack://_N_E/./src/a.js?1a2b", "src/a.js", false},
		{"", "webpack://_N_E/webpack/runtime/chunk loaded", "webpack/runtime/chunk loaded", true},
		{"", "turbopack:///[project]/app/page.js", "app/page.js", false},
		{"", "turbopack:///[turbopack]/browser/runtime.ts", "[turbopack]/browser/runtime.ts", true},
		{"", "\x00vite/preload-helper.js", "vite/preload-helper.js", true},
		{"/src/", "a.ts", "src/a.ts", false},
	} {
		if got := browserSourcePath(tc.root, tc.source); got != tc.want || browserLibrarySource(got) != tc.library {
			t.Errorf("%q = %q, library %v", tc.source, got, browserLibrarySource(got))
		}
	}
}

func TestBrowserSourceMapsAreChecked(t *testing.T) {
	flat := func(mappings string) string {
		return `{"version":3,"sources":["a.js"],"names":["n"],"mappings":"` + mappings + `"}`
	}
	for name, raw := range map[string]string{
		"not JSON":           "<html>",
		"version":            `{"version":2,"sources":[],"names":[],"mappings":""}`,
		"source out of list": flat("ACAA"),
		"name out of list":   flat("AAAAC"),
		"negative line":      flat("AADA"),
		"two fields":         flat("AA"),
		"bad character":      flat("A!AA"),
		"cut off":            flat("AAAg"),
		"too many mappings":  flat(strings.Repeat(",", api.IssueBrowserSourceMapSegmentsMax)),
		"section order":      `{"version":3,"sections":[{"offset":{"line":1,"column":0},"map":` + flat("") + `},{"offset":{"line":0,"column":0},"map":` + flat("") + `}]}`,
		"section by address": `{"version":3,"sections":[{"offset":{"line":0,"column":0},"url":"https://evil.example/m"}]}`,
	} {
		if _, err := ParseBrowserSourceMap([]byte(raw)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// Some bundlers write a line's mappings out of order.
	m, err := ParseBrowserSourceMap([]byte(flat("UAAAA,FAAA")))
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := m.at(api.IssueFrame{Line: 1, Column: 9}); !ok || s.column != 8 {
		t.Errorf("unsorted mapping = %+v %v", s, ok)
	}
}

func TestWithoutSourceText(t *testing.T) {
	raw := fixtureMap(t)
	sections := []byte(`{"version":3,"sections":[{"offset":{"line":0,"column":0},"map":` + string(raw) + `}]}`)
	for name, in := range map[string][]byte{"plain": raw, "sections": sections} {
		out, err := WithoutSourceText(in)
		if err != nil || !json.Valid(out) || strings.Contains(string(out), "toFixed(2)") {
			t.Fatalf("%s: %s %v", name, out, err)
		}
		loadFixture(t, out)
	}
}

func TestBrowserScriptPath(t *testing.T) {
	for file, want := range map[string]string{
		"https://cdn.example/_next/static/chunks/app/%5Bslug%5D/page.js?v=1": "/_next/static/chunks/app/[slug]/page.js",
		"https://shop.example/":          "",
		"blob:https://shop.example/0b8f": "",
		"<anonymous>":                    "/<anonymous>",
	} {
		if got := BrowserScriptPath(file); got != want {
			t.Errorf("%q = %q", file, got)
		}
	}
	for _, bad := range []string{"", "a.js", "/a/../b.js", "/a.js?v=1", "https://x.example/a.js", "/dir/"} {
		if ValidBrowserBundle(bad, strings.Repeat("a", 64)) {
			t.Errorf("%q is a valid script path", bad)
		}
	}
	if ValidBrowserBundle("/a.js", "ABC") || !ValidBrowserBundle("/a.js", strings.Repeat("0", 64)) {
		t.Error("digest check")
	}
}
