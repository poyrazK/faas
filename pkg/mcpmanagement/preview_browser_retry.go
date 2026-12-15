package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	planPreviewBrowserRetryTool  = "gregale_plan_preview_browser_retry"
	applyPreviewBrowserRetryTool = "gregale_apply_preview_browser_retry"
	getPreviewBrowserRetryTool   = "gregale_get_preview_browser_retry"
)

type browserRetryReviewArgs struct {
	App     string `json:"app" jsonschema:"Authorized parent app of the root preview"`
	Preview string `json:"preview" jsonschema:"Root PR preview slug"`
}

type browserRetryReceiptArgs struct {
	App     string `json:"app" jsonschema:"Authorized parent app of the root preview"`
	Preview string `json:"preview" jsonschema:"Root PR preview slug"`
	PlanID  string `json:"plan_id" jsonschema:"Exact browser retry review or receipt ID"`
}

func registerPreviewBrowserRetries(s *mcp.Server, m *management) {
	register(s, m, getPreviewBrowserRetryTool, "Track an exact browser retry receipt, including a resulting GitHub attempt after an interrupted apply. This never sends a rerun request.", m.getPreviewBrowserRetry)
	if m.opts.AllowWrites {
		register(s, m, planPreviewBrowserRetryTool, "Review an exact failed or cancelled GitHub browser job and its selected preview releases. Returns a review ID without rerunning the job.", m.planPreviewBrowserRetry)
		registerTool(s, m, applyPreviewBrowserRetryTool, "Apply the reviewed browser retry to its exact job and release. The same receipt can track an uncertain response without sending a second rerun.", false, m.applyPreviewBrowserRetry)
	}
}

func (m *management) planPreviewBrowserRetry(ctx context.Context, args browserRetryReviewArgs) (any, error) {
	if _, err := m.previewOf(ctx, args.App, args.Preview, true); err != nil {
		return nil, err
	}
	p, err := m.client.PlanPreviewBrowserRetry(ctx, args.Preview, args.App)
	if err != nil {
		return nil, err
	}
	if err := m.authorizeBrowserRetryWorkloads(ctx, args.App, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (m *management) getPreviewBrowserRetry(ctx context.Context, args browserRetryReceiptArgs) (any, error) {
	return m.readPreviewBrowserRetry(ctx, args, false)
}

func (m *management) applyPreviewBrowserRetry(ctx context.Context, args browserRetryReceiptArgs) (any, error) {
	if _, err := m.readPreviewBrowserRetry(ctx, args, true); err != nil {
		return nil, err
	}
	return m.client.ApplyPreviewBrowserRetry(ctx, args.Preview, args.PlanID, args.App)
}

func (m *management) readPreviewBrowserRetry(ctx context.Context, args browserRetryReceiptArgs, write bool) (api.PreviewBrowserRetry, error) {
	if !api.ValidDeploymentResponseCheckID(args.PlanID) {
		return api.PreviewBrowserRetry{}, invalid("invalid_argument", "a browser retry review or receipt ID is required")
	}
	if _, err := m.previewOf(ctx, args.App, args.Preview, write); err != nil {
		return api.PreviewBrowserRetry{}, err
	}
	p, err := m.client.GetPreviewBrowserRetry(ctx, args.Preview, args.PlanID)
	if err != nil {
		return p, err
	}
	return p, m.authorizeBrowserRetryWorkloads(ctx, args.App, p)
}

func (m *management) authorizeBrowserRetryWorkloads(ctx context.Context, parent string, p api.PreviewBrowserRetry) error {
	if p.ParentApp != parent {
		return invalid("app_access_denied", "the browser retry belongs to a different parent app")
	}
	for _, workload := range p.Workloads {
		if _, err := m.previewOf(ctx, workload.ParentApp, workload.Preview, false); err != nil {
			return err
		}
	}
	return nil
}
