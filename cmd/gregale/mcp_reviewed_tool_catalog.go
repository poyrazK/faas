package main

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcphosting"
)

// validateMCPReviewedServerTools checks the tools the server itself exposes.
// The gateway adds account tools to what a signed-in caller sees when the
// owner turned them on; they are Gregale's, so the owner has nothing to
// review. While they are off, a tool with such a name is the server's own and
// needs review like any other.
func validateMCPReviewedServerTools(ctx context.Context, c *Client, slug string, cfg mcphosting.Config, report mcphosting.Report) error {
	gatewayTool := func(tool mcphosting.Tool) bool {
		_, reviewed := cfg.Auth.ToolScopes[tool.Name]
		return api.MCPAccountTool(tool.Name) && !reviewed
	}
	if slices.ContainsFunc(report.Tools, gatewayTool) {
		signup, err := c.GetConsumerSignup(ctx, slug)
		if err != nil && !isNotFound(err) {
			return fmt.Errorf("could not check whether account tools are on; fixtures and promotion blocked: %w", err)
		}
		if err == nil && signup.AccountTools {
			report.Tools = slices.DeleteFunc(slices.Clone(report.Tools), gatewayTool)
		}
	}
	return validateMCPReviewedToolCatalog(cfg, report)
}

// The reviewed allowlist is a promotion gate, not a post-promotion registry
// check. Protocol discovery itself never grants permission to execute fixtures.
func validateMCPReviewedToolCatalog(cfg mcphosting.Config, report mcphosting.Report) error {
	if !report.OK || len(cfg.Auth.ToolScopes) == 0 || len(report.Tools) != len(cfg.Auth.ToolScopes) {
		return errors.New("candidate tool catalog does not exactly match the reviewed tool_scopes; fixtures and promotion blocked")
	}
	seen := map[string]bool{}
	for _, tool := range report.Tools {
		if _, ok := cfg.Auth.ToolScopes[tool.Name]; !ok || seen[tool.Name] {
			return fmt.Errorf("candidate exposes unreviewed or duplicate tool %q; fixtures and promotion blocked", tool.Name)
		}
		seen[tool.Name] = true
	}
	return nil
}
