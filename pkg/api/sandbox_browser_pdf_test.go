package api

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
)

// adr: 20261208072512 §2 — pdf takes Playwright's page.pdf() options,
// checked here, in the store, in apid and in vmmd alike; other kinds take
// none.
func TestValidateSandboxBrowserPDF(t *testing.T) {
	long := strings.Repeat("x", SandboxBrowserPDFTemplateMaxChars+1)
	for _, tc := range []struct {
		name, kind string
		p          *SandboxBrowserPDF
		want       string
	}{
		{"defaults", SandboxBrowserActionPDF, nil, ""},
		{"every option", SandboxBrowserActionPDF, &SandboxBrowserPDF{Path: "/workspace/out/a.pdf", Format: "A4", Landscape: true,
			Scale: 1.5, PrintBackground: true, PageRanges: "1-3, 5, 7-", Margin: &SandboxBrowserPDFMargin{Top: "1cm", Right: "0.5in",
				Bottom: "10mm", Left: "20px"}, DisplayHeaderFooter: true, HeaderTemplate: "<span class=title></span>",
			FooterTemplate: "<span class=pageNumber></span>", PreferCSSPageSize: true, Outline: true, Tagged: true}, ""},
		{"a paper size", SandboxBrowserActionPDF, &SandboxBrowserPDF{Width: "8.5in", Height: "1100"}, ""},
		{"a width alone", SandboxBrowserActionPDF, &SandboxBrowserPDF{Width: "8.5in"}, "go together"},
		{"a zero width", SandboxBrowserActionPDF, &SandboxBrowserPDF{Width: "0", Height: "1in"}, "more than 0"},
		{"a huge width", SandboxBrowserActionPDF, &SandboxBrowserPDF{Width: "300in", Height: "1in"}, "CSS lengths"},
		{"a bad unit", SandboxBrowserActionPDF, &SandboxBrowserPDF{Width: "8pt", Height: "1in"}, "CSS lengths"},
		{"a bad format", SandboxBrowserActionPDF, &SandboxBrowserPDF{Format: "a4"}, "pdf.format"},
		{"a small scale", SandboxBrowserActionPDF, &SandboxBrowserPDF{Scale: 0.05}, "0.1 to 2"},
		{"bad ranges", SandboxBrowserActionPDF, &SandboxBrowserPDF{PageRanges: "1-3; 5"}, "page_ranges"},
		{"page 0", SandboxBrowserActionPDF, &SandboxBrowserPDF{PageRanges: "0-2"}, "page_ranges"},
		{"a reversed range", SandboxBrowserActionPDF, &SandboxBrowserPDF{PageRanges: "1, 5-3"}, "page_ranges"},
		{"a bad margin", SandboxBrowserActionPDF, &SandboxBrowserPDF{Margin: &SandboxBrowserPDFMargin{Left: "-1cm"}}, "pdf.margin"},
		{"a long template", SandboxBrowserActionPDF, &SandboxBrowserPDF{FooterTemplate: long}, "at most"},
		{"outside the workspace", SandboxBrowserActionPDF, &SandboxBrowserPDF{Path: "/etc/a.pdf"}, "under /workspace"},
		{"a dotdot", SandboxBrowserActionPDF, &SandboxBrowserPDF{Path: "/workspace/../a.pdf"}, "under /workspace"},
		{"a Gregale file", SandboxBrowserActionPDF, &SandboxBrowserPDF{Path: "/workspace/.gregale-screenshot-x.pdf"}, "under /workspace"},
		{"a click with options", "click", &SandboxBrowserPDF{}, "takes no pdf"},
		{"a click without", "click", nil, ""},
	} {
		got := ValidateSandboxBrowserPDF(tc.kind, tc.p)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if SandboxBrowserDialogKind(SandboxBrowserActionPDF) {
		t.Error("pdf takes a dialog answer")
	}
}

func TestSandboxBrowserPDFLengthInches(t *testing.T) {
	for in, want := range map[string]float64{"1in": 1, "2.54cm": 1, "25.4mm": 1, "96px": 1, "48": 0.5, ".5in": 0.5} {
		if got := SandboxBrowserPDFLengthInches(in); math.Abs(got-want) > 1e-9 {
			t.Errorf("%s = %v in, want %v", in, got, want)
		}
	}
}

// adr: 20261208072512 §1 — full_page goes with a screenshot on a page
// action of the browser's own.
func TestValidateSandboxBrowserFullPage(t *testing.T) {
	for _, tc := range []struct {
		kind             string
		screenshot, full bool
		want             string
	}{
		{"snapshot", true, true, ""},
		{"click", false, false, ""},
		{"snapshot", false, true, "goes with screenshot"},
		{SandboxBrowserActionMCP, true, true, "takes no full_page"},
		{SandboxBrowserActionPDF, false, true, "takes no full_page"},
		{SandboxBrowserActionNetwork, false, true, "takes no full_page"},
		{SandboxBrowserActionStorageStateExport, false, true, "takes no full_page"},
		{"desktop_screenshot", true, true, "takes no full_page"},
	} {
		got := ValidateSandboxBrowserFullPage(tc.kind, tc.screenshot, tc.full)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s screenshot=%v full=%v: %q, want %q", tc.kind, tc.screenshot, tc.full, got, tc.want)
		}
	}
}

func TestSandboxActionRequestPDF(t *testing.T) {
	var r SandboxActionRequest
	raw := `{"kind":"pdf","pdf":{"path":"/workspace/a.pdf","format":"A4","margin":{"top":"1cm"},"print_background":true}}`
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	if r.PDF == nil || r.PDF.Format != "A4" || r.PDF.Margin == nil || r.PDF.Margin.Top != "1cm" || !r.PDF.PrintBackground {
		t.Fatalf("%+v", r.PDF)
	}
}

// TestGuestPDFBoundsMatchLimits keeps gregale-browser's PDF and full-page
// bounds equal to pkg/api's.
func TestGuestPDFBoundsMatchLimits(t *testing.T) {
	src, err := os.ReadFile("../../images/agent-base/gregale-browser.mjs")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		fmt.Sprintf("export const PDF_MAX_BYTES = %d << 20;", SandboxBrowserPDFMaxBytes>>20),
		fmt.Sprintf("export const PDF_TEMPLATE_MAX_CHARS = %d_%03d;", SandboxBrowserPDFTemplateMaxChars/1000, SandboxBrowserPDFTemplateMaxChars%1000),
		fmt.Sprintf("export const PDF_DEFAULT_PATH = '%s';", SandboxBrowserPDFDefaultPath),
		fmt.Sprintf("export const FULL_PAGE_MAX_PX = %d_%03d;", SandboxScreenshotFullPageMaxPx/1000, SandboxScreenshotFullPageMaxPx%1000),
		fmt.Sprintf("export const SCREENSHOT_MAX_BYTES = 1 << %d;", 20),
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("gregale-browser.mjs does not hold %q", want)
		}
	}
	if SandboxScreenshotMaxBytes != 1<<20 {
		t.Errorf("SandboxScreenshotMaxBytes = %d; update the guest's SCREENSHOT_MAX_BYTES", SandboxScreenshotMaxBytes)
	}
	for _, f := range SandboxBrowserPDFFormats {
		if !strings.Contains(string(src), "  "+f+": [") && !strings.Contains(string(src), " "+f+": [") {
			t.Errorf("gregale-browser.mjs's PDF_FORMATS lack %s", f)
		}
	}
}
