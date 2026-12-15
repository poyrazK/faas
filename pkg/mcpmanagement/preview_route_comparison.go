package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	verifyPreviewRouteTool        = "gregale_verify_preview_route"
	getPreviewRouteComparisonTool = "gregale_get_preview_route_comparison"
	checkStagedPreviewRouteTool   = "gregale_check_preview_route_staged"
)

type verifyPreviewRouteArgs struct {
	EvidenceURL string `json:"evidence_url" jsonschema:"Signed-in evidence link for the original failed GET"`
	TargetURL   string `json:"target_url" jsonschema:"Exact dashboard deployment link for the later release of the same workload and pull request"`
	Path        string `json:"path" jsonschema:"Confirm the original app-relative GET path"`
}

type previewRouteComparisonArgs struct {
	URL string `json:"url" jsonschema:"Signed-in preview request comparison link"`
}

type checkStagedPreviewRouteArgs struct {
	URL          string `json:"url" jsonschema:"Signed-in preview request comparison link"`
	Path         string `json:"path" jsonschema:"Confirm the original GET path without query parameters"`
	DeploymentID string `json:"deployment_id" jsonschema:"Exact staged production deployment ID returned by gregale_get_preview_route_comparison"`
}

func registerPreviewRouteComparisons(s *mcp.Server, m *management) {
	register(s, m, getPreviewRouteComparisonTool, "Read a saved comparison of two exact preview requests and its GitHub publication and staged production route status without sending application traffic. Requires diagnostic consent for the parent and workload. Open the signed-in comparison URL to review and approve publication.", m.getPreviewRouteComparison)
	if m.opts.AllowWrites {
		registerTool(s, m, checkStagedPreviewRouteTool, "Ask the user to confirm the original GET path and exact staged deployment from gregale_get_preview_route_comparison. Runs the GET on that deployment at zero production traffic and retains the outcome. An unsuccessful check holds promotion. Requires deploy and diagnostic consent.", false, m.checkStagedPreviewRoute)
		registerTool(s, m, verifyPreviewRouteTool, "After confirming the original GET path and exact target deployment with the user, run one traced request on the later preview release. Runs guest code. Uses deploy and diagnostic consent. Returns a signed-in link to compare the retained observations.", false, m.verifyPreviewRoute)
	}
}

func (m *management) verifyPreviewRoute(ctx context.Context, args verifyPreviewRouteArgs) (any, error) {
	req := api.PreviewRouteVerification{EvidenceURL: args.EvidenceURL, TargetURL: args.TargetURL, Path: args.Path}
	lookup, _, err := req.Targets()
	if err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	if err := m.authorizeToolArgs(ctx, appArgs{App: lookup.App}, true); err != nil {
		return nil, err
	}
	if lookup.WorkloadApp != lookup.App {
		if err := m.authorizeToolArgs(ctx, appArgs{App: lookup.WorkloadApp}, true); err != nil {
			return nil, err
		}
	}
	parent, workload, err := m.previewDiagnosticApps(ctx, lookup.App, lookup.WorkloadApp)
	if err != nil {
		return nil, err
	}
	req.AllowedAppIDs = []string{parent}
	if workload != parent {
		req.AllowedAppIDs = append(req.AllowedAppIDs, workload)
	}
	result, err := m.client.VerifyPreviewRoute(ctx, req)
	if err != nil {
		return nil, err
	}
	return m.guardedPreviewRouteComparison(result), nil
}

func (m *management) getPreviewRouteComparison(ctx context.Context, args previewRouteComparisonArgs) (any, error) {
	_, lookup, err := api.ParsePreviewRouteComparisonURL(args.URL)
	if err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	parent, workload, err := m.previewDiagnosticApps(ctx, lookup.Before.App, lookup.Before.WorkloadApp)
	if err != nil {
		return nil, err
	}
	allowedIDs := []string{parent}
	if workload != parent {
		allowedIDs = append(allowedIDs, workload)
	}
	result, err := m.client.GetPreviewRouteComparison(ctx, args.URL, allowedIDs)
	if err != nil {
		return nil, err
	}
	return m.guardedPreviewRouteComparison(result), nil
}

func (m *management) checkStagedPreviewRoute(ctx context.Context, args checkStagedPreviewRouteArgs) (any, error) {
	req := api.StagedPreviewRouteRequest{URL: args.URL, Path: args.Path, DeploymentID: args.DeploymentID}
	if err := req.Validate(); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	_, lookup, _ := api.ParsePreviewRouteComparisonURL(args.URL)
	if err := m.authorizeToolArgs(ctx, appArgs{App: lookup.Before.App}, true); err != nil {
		return nil, err
	}
	parent, workload, err := m.previewDiagnosticApps(ctx, lookup.Before.App, lookup.Before.WorkloadApp)
	if err != nil {
		return nil, err
	}
	if parent != workload {
		return nil, invalid("invalid_argument", "a staged route check requires a single-workload production handoff")
	}
	req.AllowedAppIDs = []string{parent}
	result, err := m.client.CheckStagedPreviewRoute(ctx, req)
	if err != nil {
		return nil, err
	}
	return m.guardedPreviewRouteComparison(result), nil
}

func (m *management) guardedPreviewRouteComparison(result api.PreviewRouteComparison) *guardedRead {
	return &guardedRead{value: result, check: func(ctx context.Context) error {
		parent, workload, err := m.previewDiagnosticApps(ctx, result.Before.App, result.Before.WorkloadApp)
		if err != nil {
			return err
		}
		if result.AppID != parent || result.WorkloadAppID != workload {
			return invalid("request_access_denied", "diagnostic app identity changed")
		}
		return nil
	}}
}
