package mcpmanagement

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Tool pages exist only in the requesting catalog. Never cache them in the
// shared website index, and recheck visibility when opening a previous hit.
const toolDocsPrefix = "mcp-tools/"

func (m *management) toolDocsPage(ctx context.Context, name, section string) (docsPageView, error) {
	tool := m.visibleTool(ctx, name)
	if tool == nil {
		return docsPageView{}, invalid("docs_page_not_found", "tool is outside the current listing, search again with gregale_search_docs")
	}
	if section != "" {
		return docsPageView{}, invalid("docs_section_not_found", "omit section for a tool reference")
	}
	input, err := json.MarshalIndent(tool.InputSchema, "", "  ")
	if err != nil {
		return docsPageView{}, fmt.Errorf("encode tool inputs: %w", err)
	}
	var body strings.Builder
	fmt.Fprintf(&body, "# %s\n\n%s\n\n", name, tool.Description)
	if tool.Annotations != nil && tool.Annotations.ReadOnlyHint {
		body.WriteString("Read-only tool.\n\n")
	} else {
		body.WriteString("This tool can have side effects. Review its requirements before calling.\n\n")
	}
	// Discovery omits optional evidence to keep tools/list small. An exact
	// reference should list the fields accepted by the result validator.
	if fields, ok := toolSuccessSchema(name, true)["properties"].(map[string]any); ok && len(fields) > 0 {
		fmt.Fprintf(&body, "Result fields include %s.\n\n", strings.Join(slices.Sorted(maps.Keys(fields)), ", "))
	}
	fmt.Fprintf(&body, "Input schema\n\n```json\n%s\n```\n", input)
	markdown, truncated := truncateDocsMarkdown(body.String(), docsPageMaxBytes)
	return docsPageView{Page: toolDocsPrefix + name, Title: tool.Title, Markdown: markdown,
		Headings: []docsHeadingView{}, RetrievedAt: time.Now().UTC(), Truncated: truncated}, nil
}
