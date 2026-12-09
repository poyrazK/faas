package previewrepro

import (
	"context"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type BrowserFixReviewTarget struct {
	Preview   string
	ParentApp string
	Request   api.PreviewBrowserFixRequest
}

const BrowserFixTrackingPage = "preview-browser-fix-track"

func BrowserFixTrackingURL(apiBase, root string, before api.PreviewBrowserCheck, commit string) string {
	if !api.ValidDeploymentResponseCheckID(before.ID) || !api.ValidSourceConfigurationCommit(commit) || commit == before.CommitSHA {
		return ""
	}
	for _, workload := range before.Workloads {
		if workload.Preview != root {
			continue
		}
		link, err := url.Parse(api.PreviewDeploymentReviewURL(DashboardHost(apiBase), root, workload.DeploymentID))
		if err != nil || link.Host == "" {
			return ""
		}
		link.Path += "/" + BrowserFixTrackingPage
		link.RawQuery = url.Values{"failed_browser_check": {before.ID}, "commit": {commit}}.Encode()
		link.Fragment = ""
		return link.String()
	}
	return ""
}

func ParseBrowserFixReviewLink(raw, apiBase string) (BrowserFixReviewTarget, bool) {
	link, ok := parsePreviewReviewLink(raw, apiBase)
	if !ok || link.url.Fragment != "" {
		return BrowserFixReviewTarget{}, false
	}
	query, err := url.ParseQuery(link.url.RawQuery)
	failed := query["failed_browser_check"]
	if err != nil || len(query) != 2 || len(failed) != 1 {
		return BrowserFixReviewTarget{}, false
	}
	req := api.PreviewBrowserFixRequest{FailedCheckID: failed[0]}
	switch link.page {
	case BrowserFixTrackingPage:
		if len(query["commit"]) != 1 {
			return BrowserFixReviewTarget{}, false
		}
		req.FixCommitSHA = query.Get("commit")
	case api.PreviewBrowserFixReviewPage:
		if len(query["fix_browser_check"]) != 1 {
			return BrowserFixReviewTarget{}, false
		}
		req.FixCheckID = query.Get("fix_browser_check")
	default:
		return BrowserFixReviewTarget{}, false
	}
	if req.Validate() != nil {
		return BrowserFixReviewTarget{}, false
	}
	return BrowserFixReviewTarget{Preview: link.preview, ParentApp: link.parentApp, Request: req}, true
}

// ReadBrowserFix preserves a selected attempt as soon as the API returns it.
// When interrupted, it returns the most recent comparison for a resumed read.
func ReadBrowserFix(ctx context.Context, client *api.Client, preview string, req api.PreviewBrowserFixRequest,
	wait bool) (api.PreviewBrowserFixComparison, error) {
	out := api.PreviewBrowserFixComparison{Preview: preview, Recheck: req, Outcome: api.PreviewBrowserFixPending}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		fresh, err := client.ComparePreviewBrowserFix(ctx, preview, out.Recheck)
		if err == nil {
			out = fresh
			if !wait || out.Outcome != api.PreviewBrowserFixPending {
				return out, nil
			}
		} else if !wait || !api.TransientReadError(err) {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-ticker.C:
		}
	}
}
