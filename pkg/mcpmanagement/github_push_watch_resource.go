package mcpmanagement

import (
	"context"
	_ "embed"
	"html"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

const githubPushWatchURI = "ui://gregale/github-push-watch.html"

//go:embed github_push_watch.html
var githubPushWatchHTML string

func registerGitHubPushWatchResource(s *mcp.Server, publicAPIBase string) {
	host := previewrepro.DashboardHost(publicAPIBase)
	view := withReleaseWatchScripts(strings.Replace(githubPushWatchHTML, "__GREGALE_DASHBOARD_HOST__", html.EscapeString(host), 1))
	s.AddResource(&mcp.Resource{
		URI: githubPushWatchURI, Name: "github-push-watch", Title: "Gregale production release", MIMEType: mcpAppMIMEType,
	}, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
			URI: githubPushWatchURI, MIMEType: mcpAppMIMEType, Text: view,
			Meta: mcp.Meta{"ui": map[string]any{
				"csp": map[string]any{}, "permissions": map[string]any{"clipboardWrite": map[string]any{}},
			}},
		}}}, nil
	})
}
