package api

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Sandbox browser PDFs and full-page screenshots (ADR-20261208072512).

// SandboxBrowserActionPDF prints the active tab to a PDF (§2).
const SandboxBrowserActionPDF = "pdf"

// SandboxBrowserPDFDefaultPath is where pdf writes without a path.
const SandboxBrowserPDFDefaultPath = "/workspace/page.pdf"

// SandboxBrowserPDFFormats are the paper formats pdf takes, as Playwright's
// page.pdf() names them.
var SandboxBrowserPDFFormats = []string{"Letter", "Legal", "Tabloid", "Ledger", "A0", "A1", "A2", "A3", "A4", "A5", "A6"}

// SandboxBrowserPDF is a pdf action's workspace file and print options:
// Playwright's page.pdf() options in snake case (§2).
type SandboxBrowserPDF struct {
	Path                string                   `json:"path,omitempty"`
	Format              string                   `json:"format,omitempty"`
	Width               string                   `json:"width,omitempty"`
	Height              string                   `json:"height,omitempty"`
	Landscape           bool                     `json:"landscape,omitempty"`
	Scale               float64                  `json:"scale,omitempty"`
	PrintBackground     bool                     `json:"print_background,omitempty"`
	PageRanges          string                   `json:"page_ranges,omitempty"`
	Margin              *SandboxBrowserPDFMargin `json:"margin,omitempty"`
	DisplayHeaderFooter bool                     `json:"display_header_footer,omitempty"`
	HeaderTemplate      string                   `json:"header_template,omitempty"`
	FooterTemplate      string                   `json:"footer_template,omitempty"`
	PreferCSSPageSize   bool                     `json:"prefer_css_page_size,omitempty"`
	Outline             bool                     `json:"outline,omitempty"`
	Tagged              bool                     `json:"tagged,omitempty"`
}

// SandboxBrowserPDFMargin is a PDF's page margins, each a CSS length.
type SandboxBrowserPDFMargin struct {
	Top    string `json:"top,omitempty"`
	Right  string `json:"right,omitempty"`
	Bottom string `json:"bottom,omitempty"`
	Left   string `json:"left,omitempty"`
}

// SandboxBrowserPDFWritten is a pdf action's result: the file it wrote.
type SandboxBrowserPDFWritten struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

// pdfLength is a CSS length Playwright's page.pdf() takes: a number,
// optionally with px, in, cm or mm.
var pdfLength = regexp.MustCompile(`^(\d{1,4}(\.\d{1,4})?|\.\d{1,4})(px|in|cm|mm)?$`)

// pdfPageRanges is Chromium's pageRanges: page numbers and ranges, comma
// separated; an open end runs to the last page.
var pdfPageRanges = regexp.MustCompile(`^\s*\d{1,5}\s*(-\s*\d{0,5}\s*)?(,\s*\d{1,5}\s*(-\s*\d{0,5}\s*)?)*$`)

// pdfPageRangesMaxChars bounds page_ranges.
const pdfPageRangesMaxChars = 200

// validPDFPageRanges is page_ranges Chromium prints: the syntax, pages
// from 1, and no range that ends before it starts.
func validPDFPageRanges(s string) bool {
	if len(s) > pdfPageRangesMaxChars || !pdfPageRanges.MatchString(s) {
		return false
	}
	for _, part := range strings.Split(s, ",") {
		from, to, ranged := strings.Cut(part, "-")
		first, _ := strconv.Atoi(strings.TrimSpace(from))
		if first < 1 {
			return false
		}
		if to = strings.TrimSpace(to); ranged && to != "" {
			if last, _ := strconv.Atoi(to); last < first {
				return false
			}
		}
	}
	return true
}

// SandboxBrowserPDFLengthInches is a valid PDF length in inches, as
// Chromium's Page.printToPDF takes paper sizes and margins.
func SandboxBrowserPDFLengthInches(v string) float64 {
	unit := 1.0 / 96
	switch {
	case strings.HasSuffix(v, "px"):
		v = strings.TrimSuffix(v, "px")
	case strings.HasSuffix(v, "in"):
		v, unit = strings.TrimSuffix(v, "in"), 1
	case strings.HasSuffix(v, "cm"):
		v, unit = strings.TrimSuffix(v, "cm"), 1/2.54
	case strings.HasSuffix(v, "mm"):
		v, unit = strings.TrimSuffix(v, "mm"), 1/25.4
	}
	n, _ := strconv.ParseFloat(v, 64)
	return n * unit
}

// sandboxBrowserPDFMaxInches bounds a paper side and a margin: 200 in, past
// A0's longest side (46.8 in) with room for banners.
const sandboxBrowserPDFMaxInches = 200

// validPDFLength reports whether v is "" or a CSS length within bounds.
func validPDFLength(v string) bool {
	return v == "" || pdfLength.MatchString(v) && SandboxBrowserPDFLengthInches(v) <= sandboxBrowserPDFMaxInches
}

// ValidateSandboxBrowserPDF says why p is not what kind takes, or "".
// Store, apid and vmmd apply the same rules.
func ValidateSandboxBrowserPDF(kind string, p *SandboxBrowserPDF) string {
	if kind != SandboxBrowserActionPDF {
		if p != nil {
			return kind + " takes no pdf"
		}
		return ""
	}
	if p == nil {
		return ""
	}
	switch {
	case p.Path != "" && (!ValidSandboxUploadPath(p.Path) || strings.HasPrefix(p.Path, "/workspace/.gregale-")):
		return "pdf.path must be a clean path of a file under /workspace"
	case p.Format != "" && !slices.Contains(SandboxBrowserPDFFormats, p.Format):
		return "pdf.format must be one of " + strings.Join(SandboxBrowserPDFFormats, ", ")
	case !validPDFLength(p.Width) || !validPDFLength(p.Height):
		return "pdf.width and pdf.height are CSS lengths such as 8.5in, 210mm, 21cm or 800px, at most 200in"
	case (p.Width == "") != (p.Height == ""):
		return "pdf.width and pdf.height go together"
	case p.Width != "" && (SandboxBrowserPDFLengthInches(p.Width) == 0 || SandboxBrowserPDFLengthInches(p.Height) == 0):
		return "pdf.width and pdf.height must be more than 0"
	case p.Scale != 0 && (p.Scale < 0.1 || p.Scale > 2):
		return "pdf.scale must be 0.1 to 2"
	case p.PageRanges != "" && !validPDFPageRanges(p.PageRanges):
		return "pdf.page_ranges is page numbers from 1 and ranges such as 1-5, 8, 11-13"
	case utf8.RuneCountInString(p.HeaderTemplate) > SandboxBrowserPDFTemplateMaxChars ||
		utf8.RuneCountInString(p.FooterTemplate) > SandboxBrowserPDFTemplateMaxChars:
		return "pdf.header_template and pdf.footer_template are at most " + strconv.Itoa(SandboxBrowserPDFTemplateMaxChars) + " characters each"
	case !utf8.ValidString(p.HeaderTemplate) || !utf8.ValidString(p.FooterTemplate):
		return "pdf.header_template and pdf.footer_template must be UTF-8"
	}
	if m := p.Margin; m != nil && (!validPDFLength(m.Top) || !validPDFLength(m.Right) || !validPDFLength(m.Bottom) || !validPDFLength(m.Left)) {
		return "pdf.margin's sides are CSS lengths such as 1cm, 0.5in, 10mm or 20px, at most 200in"
	}
	return ""
}

// SandboxBrowserTakesFullPage reports whether kind's screenshot may be the
// whole page (ADR-20261208072512 §1): a page action of the browser's own,
// not mcp, a capture read, a storage state action, pdf, extract or a
// desktop kind.
func SandboxBrowserTakesFullPage(kind string) bool {
	return slices.Contains(SandboxBrowserActionKinds, kind) && kind != SandboxBrowserActionMCP && kind != SandboxBrowserActionPDF &&
		kind != SandboxBrowserActionExtract && !IsSandboxBrowserCaptureKind(kind) && !IsSandboxBrowserStorageStateKind(kind)
}

// ValidateSandboxBrowserFullPage says why full_page does not go with kind
// and screenshot, or "".
func ValidateSandboxBrowserFullPage(kind string, screenshot, fullPage bool) string {
	switch {
	case !fullPage:
		return ""
	case !SandboxBrowserTakesFullPage(kind):
		return kind + " takes no full_page"
	case !screenshot:
		return "full_page goes with screenshot"
	}
	return ""
}
