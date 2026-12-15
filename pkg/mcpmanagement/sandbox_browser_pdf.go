package mcpmanagement

// Printing a browser session's page to a PDF on the hosted MCP server
// (ADR-20261208072512 §4): the PDF is written into the session's
// /workspace, and the answer carries its path, size and pdf_url, which
// serves a kept copy for a day after the session ends.

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

type browserPDFArgs struct {
	SandboxID           string                       `json:"sandbox_id" jsonschema:"Browser session (gregale_create_sandbox with browser: true)"`
	Path                string                       `json:"path,omitempty" jsonschema:"Where to write it under /workspace; /workspace/page.pdf by default"`
	Format              string                       `json:"format,omitempty" jsonschema:"Letter, Legal, Tabloid, Ledger or A0-A6; Letter by default"`
	Width               string                       `json:"width,omitempty" jsonschema:"Paper width as a CSS length such as 8.5in or 210mm; with height, in place of format"`
	Height              string                       `json:"height,omitempty" jsonschema:"Paper height as a CSS length"`
	Landscape           bool                         `json:"landscape,omitempty"`
	Scale               float64                      `json:"scale,omitempty" jsonschema:"0.1 to 2; 1 by default"`
	PrintBackground     bool                         `json:"print_background,omitempty" jsonschema:"Print background colours and images"`
	PageRanges          string                       `json:"page_ranges,omitempty" jsonschema:"Such as 1-5, 8, 11-13; every page by default"`
	Margin              *api.SandboxBrowserPDFMargin `json:"margin,omitempty" jsonschema:"top, right, bottom and left, each a CSS length such as 1cm"`
	DisplayHeaderFooter bool                         `json:"display_header_footer,omitempty"`
	HeaderTemplate      string                       `json:"header_template,omitempty" jsonschema:"HTML; elements with class date, title, url, pageNumber or totalPages are filled in"`
	FooterTemplate      string                       `json:"footer_template,omitempty" jsonschema:"HTML, as header_template"`
	PreferCSSPageSize   bool                         `json:"prefer_css_page_size,omitempty" jsonschema:"The page's CSS @page size wins over format, width and height"`
	Outline             bool                         `json:"outline,omitempty" jsonschema:"Add bookmarks from the headings"`
	Tagged              bool                         `json:"tagged,omitempty" jsonschema:"Write an accessible (tagged) PDF"`
}

const browserPDFTool = "gregale_sandbox_browser_pdf"

func init() {
	toolsetOf[browserPDFTool] = ToolsetSandbox
	toolCapability[browserPDFTool] = sandboxCapability
	sandboxForegroundTools[browserPDFTool] = true
	sandboxToolTimeouts[browserPDFTool] = browserToolTimeout
}

func registerSandboxBrowserPDF(s *mcp.Server, m *management) {
	desc := fmt.Sprintf("Print a browser session's active tab to a PDF with Playwright's page.pdf() options, into its workspace. "+
		"Answers the path, its size and pdf_url, which serves the PDF to the account's credential for a day after the session ends; "+
		"read the file itself with gregale_read_sandbox_file. At most %d MiB.", api.SandboxBrowserPDFMaxBytes>>20)
	registerTool(s, m, browserPDFTool, desc, false, func(ctx context.Context, a browserPDFArgs) (any, error) {
		return m.browserPDFCall(ctx, a.SandboxID, api.SandboxBrowserPDF{Path: a.Path, Format: a.Format, Width: a.Width, Height: a.Height,
			Landscape: a.Landscape, Scale: a.Scale, PrintBackground: a.PrintBackground, PageRanges: a.PageRanges, Margin: a.Margin,
			DisplayHeaderFooter: a.DisplayHeaderFooter, HeaderTemplate: a.HeaderTemplate, FooterTemplate: a.FooterTemplate,
			PreferCSSPageSize: a.PreferCSSPageSize, Outline: a.Outline, Tagged: a.Tagged})
	})
}

// browserPDFCall runs a pdf action, waits for its end and answers what it
// wrote and where the kept copy is served.
func (m *management) browserPDFCall(ctx context.Context, id string, p api.SandboxBrowserPDF) (any, error) {
	if err := validateSegment(id, "sandbox_id"); err != nil {
		return nil, err
	}
	if problem := api.ValidateSandboxBrowserPDF(api.SandboxBrowserActionPDF, &p); problem != "" {
		return nil, invalid("invalid_argument", problem)
	}
	accepted, err := m.client.CreateSandboxAction(ctx, id, api.SandboxActionRequest{Kind: api.SandboxBrowserActionPDF, PDF: &p})
	if err != nil {
		return nil, err
	}
	res, err := m.waitBrowserAction(ctx, id, accepted.Seq)
	if err != nil {
		return nil, err
	}
	if err := browserActionEndStatus(res); err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(res.Result, &out); err != nil {
		return nil, invalid("invalid_response", "the browser answered an unreadable result")
	}
	out["sandbox_id"], out["seq"] = id, res.Seq
	if res.PDFURL != "" {
		out["pdf_url"] = res.PDFURL
	}
	return out, nil
}
