package previewrepro

import (
	"context"
	"errors"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

type TrackedPreviewFix struct {
	api.PreviewFixTrackingResponse
	TrackingURL   string                                  `json:"tracking_url"`
	ComparisonURL string                                  `json:"comparison_url,omitempty"`
	Comparison    *apihostingreceipt.PreviewFixComparison `json:"comparison,omitempty"`
}

func FixTrackingURL(apiBase string, track api.PreviewFixTrackingResponse) string {
	host := DashboardHost(apiBase)
	if host == "" || !api.ValidPreviewAppSlug(track.Preview) ||
		!api.ValidDeploymentResponseCheckID(track.FailedDeploymentID) || !api.ValidSourceConfigurationCommit(track.FixCommitSHA) {
		return ""
	}
	u := url.URL{Scheme: "https", Host: host,
		Path:     "/dashboard/apps/" + track.Preview + "/deployments/" + track.FailedDeploymentID + "/preview-fix-track",
		RawQuery: url.Values{"commit": {track.FixCommitSHA}}.Encode()}
	return u.String()
}

func ParseFixTrackingLink(raw, apiBase string) (FixReviewTarget, error) {
	invalid := errors.New("use a signed-in Gregale preview fix tracking link from this connection")
	link, ok := parsePreviewReviewLink(raw, apiBase)
	if !ok || link.page != "preview-fix-track" || link.url.Fragment != "" {
		return FixReviewTarget{}, invalid
	}
	query, err := url.ParseQuery(link.url.RawQuery)
	commit := query["commit"]
	if err != nil || len(query) != 1 || len(commit) != 1 || !api.ValidSourceConfigurationCommit(commit[0]) {
		return FixReviewTarget{}, invalid
	}
	return FixReviewTarget{Preview: link.preview, ParentApp: link.parentApp, Request: apihostingreceipt.PreviewFixRequest{
		FailedDeploymentID: link.deploymentID, FixCommitSHA: commit[0],
	}}, nil
}

// ReadTrackedPreviewFix uses the deployment pinned by the server, even when
// the current PR head or the most recent rebuild has changed.
func ReadTrackedPreviewFix(ctx context.Context, client *api.Client, target FixReviewTarget) (TrackedPreviewFix, error) {
	track, err := client.GetAppsSlugPreviewFixTracksPreviewIDCommit(ctx, target.ParentApp, target.Preview,
		target.Request.FailedDeploymentID, target.Request.FixCommitSHA)
	out := TrackedPreviewFix{PreviewFixTrackingResponse: track, TrackingURL: FixTrackingURL(client.BaseURL(), track)}
	if err != nil || track.FixDeploymentID == "" {
		return out, err
	}
	preview, err := client.GetPreview(ctx, track.Preview)
	if err != nil {
		return out, err
	}
	if preview.App.Slug != target.Preview || preview.App.PreviewOfSlug != target.ParentApp {
		return out, errors.New("tracked release does not belong to the selected preview")
	}
	result, err := apihostingreceipt.ComparePreviewFix(ctx, client, preview.App, apihostingreceipt.PreviewFixRequest{
		FailedDeploymentID: track.FailedDeploymentID, FixCommitSHA: track.FixCommitSHA, FixDeploymentID: track.FixDeploymentID,
	})
	if err != nil {
		return out, err
	}
	out.Comparison, out.ComparisonURL = &result, FixComparisonURL(client.BaseURL(), result)
	return out, nil
}
