package mcpmanagement

import (
	"context"
	"maps"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const previewInspectionTool = "gregale_inspect_preview"

type previewInspectionArgs struct {
	App          string `json:"app,omitempty" jsonschema:"Root app slug"`
	PRNumber     int    `json:"pr_number,omitempty" jsonschema:"Pull request number"`
	DeploymentID string `json:"deployment_id,omitempty" jsonschema:"Deployment UUID"`
	Method       string `json:"method,omitempty" jsonschema:"GET (default) or HEAD"`
	Path         string `json:"path,omitempty" jsonschema:"Required with a dashboard deployment URL"`
	Workload     string `json:"workload,omitempty" jsonschema:"Defaults to root"`
	URL          string `json:"url,omitempty" jsonschema:"Preview route or dashboard deployment URL with path"`
	Trace        bool   `json:"trace,omitempty"`
}

func (m *management) previewRequestGrant() bool {
	return m.opts.agentKey && m.opts.AllowedApps != nil && slices.Contains(m.opts.Capabilities, api.ScopePreviewsRequest)
}

func registerPreviewInspection(s *mcp.Server, m *management) {
	if m.opts.AllowWrites || m.previewRequestGrant() {
		registerTool(s, m, previewInspectionTool,
			"Run GET or HEAD on a protected preview. Wakes the app and runs guest code. Uses deploy consent or previews:request.", m.previewRequestGrant(), m.inspectPreview)
	}
}

func (m *management) inspectPreview(ctx context.Context, args previewInspectionArgs) (any, error) {
	if args.URL != "" {
		return m.inspectPreviewURL(ctx, args)
	}
	request := api.PreviewInspection{PRNumber: args.PRNumber, DeploymentID: args.DeploymentID, Method: args.Method, Path: args.Path, Workload: args.Workload, Trace: args.Trace}
	if !api.ValidAppSlug(args.App) || api.IsPreviewAppSlug(args.App) {
		return nil, invalid("invalid_argument", "a production parent app is required")
	}
	if err := request.Validate(); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	// APID checks these immutable app IDs before sending the request, so
	// consent still applies if the workload is remapped after discovery.
	if args.Workload != "" && m.opts.AllowedApps != nil {
		request.AllowedWorkloadAppIDs = slices.Sorted(maps.Values(m.opts.AllowedApps))
	}
	result, err := m.client.InspectPreview(ctx, args.App, request)
	if err != nil {
		return nil, err
	}
	args.Trace = false
	args.DeploymentID, args.PRNumber, args.Method, args.Workload = result.DeploymentID, result.PRNumber, result.Method, result.Workload
	out := struct {
		api.PreviewInspectionResult
		Recheck previewInspectionArgs `json:"recheck"`
	}{result, args}
	if m.previewRequestGrant() {
		return out, nil
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		if err := m.authorizeToolArgs(ctx, args, true); err != nil {
			return err
		}
		if result.WorkloadApp != "" && result.WorkloadApp != args.App {
			return m.authorizeToolArgs(ctx, appArgs{App: result.WorkloadApp}, true)
		}
		return nil
	}}, nil
}

func (m *management) inspectPreviewURL(ctx context.Context, args previewInspectionArgs) (any, error) {
	if args.App != "" || args.PRNumber != 0 || args.DeploymentID != "" || args.Workload != "" {
		return nil, invalid("invalid_argument", "use the preview URL as the only target")
	}
	request := api.PreviewURLInspection{URL: args.URL, Method: args.Method, Path: args.Path, Trace: args.Trace}
	if m.opts.AllowedApps != nil {
		if len(m.opts.AllowedApps) == 0 {
			return nil, invalid("app_access_denied", "this connection has no app consent")
		}
		request.AllowedWorkloadAppIDs = slices.Sorted(maps.Values(m.opts.AllowedApps))
	}
	if _, _, err := request.Target(); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	result, err := m.client.InspectPreviewURL(ctx, request)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: result, check: func(ctx context.Context) error {
		write := !m.previewRequestGrant()
		if err := m.authorizeToolArgs(ctx, appArgs{App: result.Recheck.App}, write); err != nil {
			return err
		}
		if result.WorkloadApp != result.Recheck.App {
			return m.authorizeToolArgs(ctx, appArgs{App: result.WorkloadApp}, write)
		}
		return nil
	}}, nil
}
