package mcpmanagement

import (
	"context"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

func (m *management) readPreviewBrowserCheck(ctx context.Context, args previewArgs) (any, error) {
	if _, err := uuid.Parse(args.BrowserCheckID); err != nil || args.App == "" || args.Preview == "" ||
		args.PRNumber != 0 || args.PullRequestURL != "" || args.FailureEvidence != nil || args.FixHandoff != nil ||
		args.FixVerification != nil || args.Regression != nil {
		return nil, invalid("invalid_argument", "browser_check_id requires the parent app and root preview")
	}
	preview, err := m.previewOf(ctx, args.App, args.Preview, false)
	if err != nil {
		return nil, err
	}
	check, err := m.client.GetPreviewBrowserCheck(ctx, args.Preview, args.BrowserCheckID)
	if err != nil {
		return nil, err
	}
	id, _ := uuid.Parse(args.BrowserCheckID)
	if check.ID != id.String() || !m.canReadPreviewBrowserCheck(ctx, preview.App, &check) {
		return nil, invalid("app_access_denied", "reading this check requires access to its preview workloads")
	}
	check = *m.projectBrowserCheckDiagnostics(ctx, preview.App, &check)
	return struct {
		BrowserCheck               api.PreviewBrowserCheck `json:"browser_check"`
		BrowserRunURL              string                  `json:"browser_run_url,omitempty"`
		BrowserReproductionCommand string                  `json:"browser_reproduction_command,omitempty"`
	}{check, check.WorkflowURL(check.Repository), previewrepro.BrowserRepairCommand(args.Preview, check)}, nil
}

func (m *management) canReadPreviewBrowserCheck(ctx context.Context, root api.AppResponse, check *api.PreviewBrowserCheck) bool {
	if check == nil || check.ID == "" || !api.ValidSourceConfigurationCommit(check.CommitSHA) || len(check.Workloads) == 0 {
		return false
	}
	hasRoot := false
	for _, workload := range check.Workloads {
		slug, err := api.PRPreviewSlug(workload.ParentApp, root.PreviewPRNumber)
		if err != nil || slug != workload.Preview || !api.ValidDeploymentResponseCheckID(workload.DeploymentID) ||
			!api.ValidSourceConfigurationCommit(workload.CommitSHA) {
			return false
		}
		if workload.Preview == root.Slug && workload.ParentApp == root.PreviewOfSlug {
			hasRoot = true
			continue
		}
		if _, err := m.previewOf(ctx, workload.ParentApp, workload.Preview, false); err != nil {
			return false
		}
	}
	return hasRoot
}

func (m *management) projectBrowserCheckDiagnostics(ctx context.Context, root api.AppResponse, check *api.PreviewBrowserCheck) *api.PreviewBrowserCheck {
	if check.FailedRequest == nil {
		return check
	}
	view := *check
	view.FailedRequest = nil
	if !m.toolListedForContext(ctx, previewRequestEvidenceTool) {
		return &view
	}
	failure := check.FailedRequest
	if _, err := failure.Lookup.Host(); err != nil || len(failure.Lookup.AllowedAppIDs) != 0 {
		return &view
	}
	if _, _, err := m.previewDiagnosticApps(ctx, root.PreviewOfSlug, failure.WorkloadApp); err == nil {
		view.FailedRequest = failure
	}
	return &view
}
