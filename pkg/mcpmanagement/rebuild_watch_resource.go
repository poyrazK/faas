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

func withRebuildPromotion(view string) string {
	return strings.Replace(view, "/* GREGALE_REBUILD_PROMOTION */", rebuildPromotionScript, 1)
}

func toolAppResource(tool string) string {
	switch tool {
	case previewReviewTool:
		return previewReviewURI
	case getDeploymentRebuildTool, openReleaseTool:
		return rebuildWatchURI
	case getGitHubPushReleaseTool:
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
			URI: rebuildWatchURI, MIMEType: mcpAppMIMEType, Text: withRebuildPromotion(rebuildWatchHTML),
			Meta: mcp.Meta{"ui": map[string]any{"csp": map[string]any{}}},
		}}}, nil
	})
}
