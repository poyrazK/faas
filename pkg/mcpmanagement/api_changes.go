package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// apiChangesTool reads a deploy's API change check (ADR-20270101120000).
const apiChangesTool = "gregale_get_api_changes"

func registerAPIChanges(s *mcp.Server, m *management) {
	register(s, m, apiChangesTool, "Read which API changes of a deployment break clients of the release before it: removed routes, new required inputs and changed responses, each with the customers that called it lately. Call it before you raise traffic or after a deploy is refused with api_changes_found. Status no_document, no_baseline, incomplete, not_checked or unavailable is not a pass, and a route without calls can still be used. Customer names are private. Read-only.", m.getAPIChanges)
}

type apiChangesArgs struct {
	DeploymentID string `json:"deployment_id" jsonschema:"Exact deployment ID"`
}

func (m *management) getAPIChanges(ctx context.Context, args apiChangesArgs) (any, error) {
	if err := validateSegment(args.DeploymentID, "deployment_id"); err != nil {
		return nil, err
	}
	d, err := m.client.GetDeployment(ctx, args.DeploymentID)
	if err != nil {
		return nil, err
	}
	if !promotionServingMatches(d.ID, args.DeploymentID) {
		return nil, invalid("invalid_response", "deployment does not match the requested ID")
	}
	if err := m.deploymentAccess(ctx, d); err != nil {
		return nil, err
	}
	changes, err := m.client.GetAPIChanges(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	if changes.DeploymentID != d.ID {
		return nil, invalid("invalid_response", "API changes do not match the requested deployment")
	}
	return changes, nil
}
