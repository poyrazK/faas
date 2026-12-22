package previewrepro

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/wire"
)

type FixReviewTarget struct {
	Preview   string
	ParentApp string
	Request   apihostingreceipt.PreviewFixRequest
}

type previewReviewLink struct {
	url                                    *url.URL
	preview, parentApp, deploymentID, page string
}

// ParseDeploymentReviewLink resolves a signed-in deployment or failure
// diagnostics URL to an exact selector for the configured connection.
func ParseDeploymentReviewLink(raw, apiBase string) (preview, deploymentID string, err error) {
	link, ok := parsePreviewReviewLink(raw, apiBase)
	if !ok || !link.isDeploymentReview() {
		return "", "", errors.New("use an exact Gregale deployment or failed-request link from this connection")
	}
	return link.preview, link.deploymentID, nil
}

// ParseFixReviewLink treats a signed-in dashboard link as a local selector.
// Callers still read and authorize the releases through their API connection.
func ParseFixReviewLink(raw, apiBase, fixCommit string) (FixReviewTarget, error) {
	invalid := errors.New("use an exact Gregale failed deployment or fix comparison link from this connection")
	link, ok := parsePreviewReviewLink(raw, apiBase)
	if !ok {
		return FixReviewTarget{}, invalid
	}
	target := FixReviewTarget{Preview: link.preview, ParentApp: link.parentApp}
	target.Request.FixCommitSHA = fixCommit
	if link.isDeploymentReview() {
		target.Request.FailedDeploymentID = link.deploymentID
		return target, target.Request.Validate()
	}
	query, err := url.ParseQuery(link.url.RawQuery)
	failed := query["failed_deployment"]
	if link.page != "preview-fix" || link.url.Fragment != "" || err != nil || len(query) != 1 || len(failed) != 1 ||
		!api.ValidDeploymentResponseCheckID(failed[0]) || normalizedDeploymentID(failed[0]) == normalizedDeploymentID(link.deploymentID) {
		return FixReviewTarget{}, invalid
	}
	target.Request.FailedDeploymentID, target.Request.FixDeploymentID = failed[0], link.deploymentID
	if fixCommit != "" {
		return target, target.Request.Validate()
	}
	return target, nil
}

func parsePreviewReviewLink(raw, apiBase string) (previewReviewLink, bool) {
	link, err := url.Parse(raw)
	dashboard, apiHost := fixReviewHosts(apiBase)
	if err != nil || dashboard == "" || link.Scheme != "https" || link.Host == "" || link.User != nil ||
		(!strings.EqualFold(link.Host, dashboard) && !strings.EqualFold(link.Host, apiHost)) ||
		link.RawPath != "" || link.RawFragment != "" || link.ForceQuery {
		return previewReviewLink{}, false
	}
	path := strings.Split(link.Path, "/")
	if (len(path) != 6 && len(path) != 7) || path[0] != "" || path[1] != "dashboard" ||
		path[2] != "apps" || path[4] != "deployments" || !api.ValidPreviewAppSlug(path[3]) ||
		!api.ValidDeploymentResponseCheckID(path[5]) {
		return previewReviewLink{}, false
	}
	slug := path[3]
	prText, parent, _ := strings.Cut(strings.TrimPrefix(slug, "pr-"), "-")
	pr, err := strconv.Atoi(prText)
	canonical, slugErr := api.PRPreviewSlug(parent, pr)
	if err != nil || slugErr != nil || canonical != slug {
		return previewReviewLink{}, false
	}
	target := previewReviewLink{url: link, preview: slug, parentApp: parent, deploymentID: path[5]}
	if len(path) == 7 {
		if path[6] == "" {
			return previewReviewLink{}, false
		}
		target.page = path[6]
	}
	return target, true
}

func (link previewReviewLink) isDeploymentReview() bool {
	return link.page == "" && ((link.url.RawQuery == "" && (link.url.Fragment == "" || link.url.Fragment == "preview-response")) ||
		(link.url.RawQuery == "diagnose_preview=1" && link.url.Fragment == "preview-diagnostics"))
}

// ResolveFixReviewCommit obtains the SHA for a link carrying both release IDs.
// The comparison also checks this SHA against its own exact deployment read.
func ResolveFixReviewCommit(ctx context.Context, client *api.Client, preview api.AppResponse, req apihostingreceipt.PreviewFixRequest) (apihostingreceipt.PreviewFixRequest, error) {
	if req.FixCommitSHA != "" || req.FixDeploymentID == "" {
		return req, req.Validate()
	}
	d, err := client.GetDeployment(ctx, req.FixDeploymentID)
	if err != nil {
		return req, err
	}
	if !api.ValidDeploymentResponseCheckID(d.ID) || normalizedDeploymentID(d.ID) != normalizedDeploymentID(req.FixDeploymentID) ||
		d.AppID != preview.ID || d.Kind != "preview" || d.PRNumber != preview.PreviewPRNumber ||
		(d.Scope != "" && d.Scope != api.DefaultEnvScope) || !api.ValidSourceConfigurationCommit(d.CommitSHA) {
		return req, errors.New("the fix deployment in the link does not match the selected PR preview")
	}
	req.FixCommitSHA = d.CommitSHA
	return req, req.Validate()
}

func FixComparisonURL(apiBase string, result apihostingreceipt.PreviewFixComparison) string {
	return apihostingreceipt.PreviewFixReviewURL(DashboardHost(apiBase), result.Preview, result.Before.DeploymentID, result.After.DeploymentID)
}

// DashboardHost gives the canonical review host for an API connection.
func DashboardHost(apiBase string) string {
	host, _ := fixReviewHosts(apiBase)
	return host
}

// AuthenticatedDashboardHost addresses the dashboard on the API origin.
func AuthenticatedDashboardHost(apiBase string) string {
	dashboard, apiHost := fixReviewHosts(apiBase)
	if dashboard == "" {
		return ""
	}
	if apiHost == "" || apiHost == dashboard {
		return "api." + dashboard
	}
	return apiHost
}

func fixReviewHosts(apiBase string) (dashboard, apiHost string) {
	u, err := url.Parse(apiBase)
	if err != nil || u.Hostname() == "" {
		return "", ""
	}
	if ip := net.ParseIP(u.Hostname()); strings.EqualFold(u.Hostname(), "localhost") || (ip != nil && ip.IsLoopback()) {
		// A local API serves the platform's links, which name the
		// signed-in dashboard on the API origin as production does.
		return wire.PlatformHost, "api." + wire.PlatformHost
	}
	if u.Scheme != "https" {
		return "", ""
	}
	apiHost = strings.ToLower(u.Host)
	return strings.TrimPrefix(apiHost, "api."), apiHost
}

func normalizedDeploymentID(id string) string {
	return strings.ToLower(strings.ReplaceAll(id, "-", ""))
}
