package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

type previewFixVerificationArgs struct {
	ReviewURL            string `json:"review_url,omitempty" jsonschema:"Failed deployment, fix tracking or comparison link"`
	FailedDeploymentID   string `json:"failed_deployment_id,omitempty" jsonschema:"Required with app and preview"`
	FixCommitSHA         string `json:"fix_commit_sha,omitempty" jsonschema:"Full SHA, optional with comparison URL"`
	FixDeploymentID      string `json:"fix_deployment_id,omitempty" jsonschema:"From recheck when using app and preview"`
	FailedBrowserCheckID string `json:"failed_browser_check_id,omitempty" jsonschema:"Required check ID from the failed preview"`
	FixBrowserCheckID    string `json:"fix_browser_check_id,omitempty" jsonschema:"From recheck"`
	WaitSeconds          int    `json:"wait_seconds,omitempty" jsonschema:"Wait for a browser check, up to 30 seconds"`
}

const trackPreviewFixTool = "gregale_track_preview_fix"
const preparePreviewFixSubmissionTool = "gregale_prepare_preview_fix_submission"

type preparePreviewFixSubmissionArgs struct {
	ReviewURL         string `json:"review_url" jsonschema:"Signed-in Gregale failed deployment link from this connection"`
	FixCommitSHA      string `json:"fix_commit_sha" jsonschema:"Full SHA of the committed fix in the local repair checkout"`
	PublishComparison bool   `json:"publish_comparison,omitempty" jsonschema:"Include GitHub publication after verification in the local CLI plan for review"`
}

func (m *management) preparePreviewFixSubmission(ctx context.Context, args preparePreviewFixSubmissionArgs) (any, error) {
	review, err := previewrepro.ParseFixReviewLink(args.ReviewURL, m.client.BaseURL(), args.FixCommitSHA)
	if err != nil || review.Request.FixDeploymentID != "" {
		return nil, invalid("invalid_argument", "use the failed release link and the full SHA of the committed fix")
	}
	parent, err := m.consentedApp(ctx, review.ParentApp, false)
	if err != nil {
		return nil, err
	}
	preview, err := m.loadPreviewOf(ctx, review.ParentApp, parent.ID, review.Preview)
	if err != nil {
		return nil, err
	}
	target, err := previewrepro.ResolveFixSubmission(ctx, m.client, preview.App, review.Request.FailedDeploymentID)
	if err != nil {
		return nil, err
	}
	if args.FixCommitSHA == target.FailedCommitSHA {
		return nil, invalid("invalid_argument", "supply a fix commit distinct from the failed commit")
	}
	command := previewrepro.FixSubmissionCommand(target.ReviewURL, args.FixCommitSHA)
	if args.PublishComparison {
		command += " --publish-comparison"
	}
	return m.guardPreviewFixRead(review.ParentApp, parent.ID, preview.App, map[string]any{
		"target":         target,
		"fix_commit_sha": args.FixCommitSHA,
		"submit_command": command + " --json",
	}), nil
}

type trackPreviewFixArgs struct {
	ReviewURL    string `json:"review_url" jsonschema:"Signed-in Gregale failed deployment link from this connection"`
	FixCommitSHA string `json:"fix_commit_sha" jsonschema:"Full SHA of the pushed fix commit"`
}

func (m *management) trackPreviewFix(ctx context.Context, args trackPreviewFixArgs) (any, error) {
	target, err := previewrepro.ParseFixReviewLink(args.ReviewURL, m.client.BaseURL(), args.FixCommitSHA)
	if err != nil || target.Request.FixDeploymentID != "" {
		return nil, invalid("invalid_argument", "use the failed release link and the full SHA of the pushed fix")
	}
	if _, err := m.consentedApp(ctx, target.ParentApp, true); err != nil {
		return nil, err
	}
	track, err := m.client.PutAppsSlugPreviewFixTracksPreviewIDCommit(ctx, target.ParentApp, target.Preview,
		target.Request.FailedDeploymentID, target.Request.FixCommitSHA)
	if err != nil {
		return nil, err
	}
	return previewrepro.TrackedPreviewFix{PreviewFixTrackingResponse: track, TrackingURL: previewrepro.FixTrackingURL(m.client.BaseURL(), track)}, nil
}

func (m *management) comparePreviewFix(ctx context.Context, app, slug string, args previewFixVerificationArgs) (any, error) {
	browserLink, linked := previewrepro.ParseBrowserFixReviewLink(args.ReviewURL, m.client.BaseURL())
	if linked || args.FailedBrowserCheckID != "" || args.FixBrowserCheckID != "" {
		return m.compareBrowserFix(ctx, app, slug, args, browserLink, linked)
	}
	if args.WaitSeconds != 0 {
		return nil, invalid("invalid_argument", "wait_seconds requires a browser fix comparison")
	}
	req := apihostingreceipt.PreviewFixRequest{FailedDeploymentID: args.FailedDeploymentID,
		FixCommitSHA: args.FixCommitSHA, FixDeploymentID: args.FixDeploymentID}
	apiBase := m.client.BaseURL()
	if args.ReviewURL != "" {
		if app != "" || slug != "" || args.FailedDeploymentID != "" || args.FixDeploymentID != "" {
			return nil, invalid("invalid_argument", "use the app and deployment selectors in the review link")
		}
		if target, err := previewrepro.ParseFixTrackingLink(args.ReviewURL, apiBase); err == nil {
			if args.FixCommitSHA != "" {
				return nil, invalid("invalid_argument", "use the fix commit from the tracking link")
			}
			parent, err := m.consentedApp(ctx, target.ParentApp, false)
			if err != nil {
				return nil, err
			}
			preview, err := m.loadPreviewOf(ctx, target.ParentApp, parent.ID, target.Preview)
			if err != nil {
				return nil, err
			}
			track, err := previewrepro.ReadTrackedPreviewFix(ctx, m.client, target)
			if err != nil {
				return nil, err
			}
			output := map[string]any{}
			if track.Comparison != nil {
				output = previewFixOutput(apiBase, *track.Comparison)
			}
			output["preview_fix_tracking"] = track
			return m.guardPreviewFixRead(target.ParentApp, parent.ID, preview.App, output), nil
		}
		target, err := previewrepro.ParseFixReviewLink(args.ReviewURL, apiBase, args.FixCommitSHA)
		if err != nil {
			return nil, invalid("invalid_argument", err.Error())
		}
		app, slug, req = target.ParentApp, target.Preview, target.Request
	} else {
		if app == "" || slug == "" {
			return nil, invalid("invalid_argument", "provide app and preview or a review link")
		}
		if err := req.Validate(); err != nil {
			return nil, invalid("invalid_argument", err.Error())
		}
	}
	parent, err := m.consentedApp(ctx, app, false)
	if err != nil {
		return nil, err
	}
	preview, err := m.loadPreviewOf(ctx, app, parent.ID, slug)
	if err != nil {
		return nil, err
	}
	if req.FixCommitSHA == "" {
		req, err = previewrepro.ResolveFixReviewCommit(ctx, m.client, preview.App, req)
		if err != nil {
			return nil, err
		}
	}
	result, err := apihostingreceipt.ComparePreviewFix(ctx, m.client, preview.App, req)
	if err != nil {
		return nil, err
	}
	return m.guardPreviewFixRead(app, parent.ID, preview.App, previewFixOutput(apiBase, result)), nil
}

func previewFixOutput(apiBase string, result apihostingreceipt.PreviewFixComparison) map[string]any {
	output := map[string]any{"preview_fix_verification": result}
	if link := previewrepro.FixComparisonURL(apiBase, result); link != "" {
		output["preview_fix_comparison_url"] = link
		if result.Outcome == apihostingreceipt.PreviewBuildFixVerified {
			output["preview_fix_review_url"] = link
		}
	}
	if result.ReviewURL != "" {
		output["preview_fix_review_url"] = result.ReviewURL
	}
	return output
}

func (m *management) guardPreviewFixRead(app, parentID string, preview api.AppResponse, output map[string]any) *guardedRead {
	return &guardedRead{
		value: output,
		check: func(ctx context.Context) error {
			if !m.previewParentStillAllowed(ctx, app, parentID) {
				return invalid("app_access_denied", "the preview parent changed during fix verification")
			}
			fresh, err := m.loadPreviewOf(ctx, app, parentID, preview.Slug)
			if err != nil || fresh.App.ID != preview.ID || fresh.App.PreviewPRNumber != preview.PreviewPRNumber {
				return invalid("app_access_denied", "the preview identity changed during fix verification")
			}
			return nil
		},
	}
}
