package mcpmanagement

import (
	"context"
	_ "embed"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const rebuildWatchURI = "ui://gregale/rebuild-watch.html"

//go:embed rebuild_watch.html
var rebuildWatchHTML string

//go:embed rebuild_promotion.js
var rebuildPromotionScript string

//go:embed release_watch_retry.js
var releaseWatchRetryScript string

func withReleaseWatchScripts(view string) string {
	view = strings.Replace(view, "/* GREGALE_REBUILD_PROMOTION */", rebuildPromotionScript, 1)
	return strings.Replace(view, "/* GREGALE_RELEASE_WATCH_RETRY */", releaseWatchRetryScript, 1)
}

func toolAppResource(tool string) string {
	switch tool {
	case previewReviewTool:
		return previewReviewURI
	case getDeploymentRebuildTool, openReleaseTool:
		return rebuildWatchURI
	case getGitHubPushReleaseTool, verifyGitHubPushReleaseTool:
		return githubPushWatchURI
	default:
		return ""
	}
}

func registerRebuildWatchResource(s *mcp.Server) {
	s.AddResource(&mcp.Resource{
		URI: rebuildWatchURI, Name: "rebuild-watch", Title: "Gregale rebuild status", MIMEType: mcpAppMIMEType,
	}, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
			URI: rebuildWatchURI, MIMEType: mcpAppMIMEType, Text: withReleaseWatchScripts(rebuildWatchHTML),
			Meta: mcp.Meta{"ui": map[string]any{"csp": map[string]any{}}},
		}}}, nil
	})
}
