package mcpmanagement

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

func (m *management) compareBrowserFix(ctx context.Context, app, slug string, args previewFixVerificationArgs,
	link previewrepro.BrowserFixReviewTarget, linked bool) (any, error) {
	if args.FailedDeploymentID != "" || args.FixDeploymentID != "" || args.WaitSeconds < 0 || args.WaitSeconds > 30 {
		return nil, invalid("invalid_argument", "use browser check selectors and a wait between 0 and 30 seconds")
	}
	req := api.PreviewBrowserFixRequest{FailedCheckID: args.FailedBrowserCheckID, FixCheckID: args.FixBrowserCheckID}
	if linked {
		if app != "" || slug != "" || req.FailedCheckID != "" || req.FixCheckID != "" {
			return nil, invalid("invalid_argument", "use the selectors in the browser comparison link")
		}
		app, slug, req = link.ParentApp, link.Preview, link.Request
	} else if args.ReviewURL != "" || app == "" || slug == "" {
		return nil, invalid("invalid_argument", "provide app and preview or an exact browser comparison link")
	}
	if args.FixCommitSHA != "" {
		if req.FixCommitSHA != "" && req.FixCommitSHA != args.FixCommitSHA {
			return nil, invalid("invalid_argument", "use the fix commit from the browser tracking link")
		}
		req.FixCommitSHA = args.FixCommitSHA
	}
	if err := req.Validate(); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	parent, err := m.consentedApp(ctx, app, false)
	if err != nil {
		return nil, err
	}
	preview, err := m.loadPreviewOf(ctx, app, parent.ID, slug)
	if err != nil {
		return nil, err
	}
	waitCtx := ctx
	if args.WaitSeconds > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, time.Duration(args.WaitSeconds)*time.Second)
		defer cancel()
	}
	result, err := previewrepro.ReadBrowserFix(waitCtx, m.client, slug, req, args.WaitSeconds > 0)
	if err != nil && (!errors.Is(waitCtx.Err(), context.DeadlineExceeded) || ctx.Err() != nil || result.Before.ID == "") {
		return nil, err
	}
	output := map[string]any{"preview_fix_verification": result}
	if result.ComparisonURL != "" {
		output["preview_fix_comparison_url"] = result.ComparisonURL
	}
	guard := m.guardPreviewFixRead(app, parent.ID, preview.App, output)
	verifyPreview := guard.check
	guard.check = func(ctx context.Context) error {
		if err := verifyPreview(ctx); err != nil {
			return err
		}
		if !m.canReadPreviewBrowserCheck(ctx, preview.App, &result.Before) ||
			(result.After != nil && !m.canReadPreviewBrowserCheck(ctx, preview.App, result.After)) {
			return invalid("app_access_denied", "browser comparisons require access to every workload in both runs")
		}
		return nil
	}
	return guard, nil
}
