package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const previewRouteComparisonPath = "/v1/previews/request-comparison"

type PreviewRouteVerification struct {
	EvidenceURL   string   `json:"evidence_url"`
	TargetURL     string   `json:"target_url"`
	Path          string   `json:"path"`
	AllowedAppIDs []string `json:"allowed_app_ids,omitempty"`
}

func (r PreviewRouteVerification) Targets() (PreviewRequestLookup, string, error) {
	sourceHost, before, err := ParsePreviewRequestEvidenceURL(r.EvidenceURL)
	if err != nil {
		return before, "", err
	}
	target := PreviewURLInspection{URL: r.TargetURL, Path: r.Path, AllowedWorkloadAppIDs: r.AllowedAppIDs}
	host, _, err := target.Target()
	if err != nil || r.Path == "" || host != sourceHost {
		return before, "", errors.New("use an exact preview deployment link from the same dashboard and confirm the app-relative GET path")
	}
	_, id, err := target.DashboardDeployment()
	if err != nil || id == before.DeploymentID {
		return before, "", errors.New("select a different exact preview deployment")
	}
	return before, id, nil
}

type PreviewRouteComparisonLookup struct {
	Before PreviewRequestLookup `json:"before"`
	After  PreviewRequestLookup `json:"after"`
}

func (l PreviewRouteComparisonLookup) valid() bool {
	return l.Before.Validate() == nil && l.After.Validate() == nil &&
		l.Before.App == l.After.App && l.Before.WorkloadApp == l.After.WorkloadApp &&
		l.Before.DeploymentID != l.After.DeploymentID && l.Before.RequestID != l.After.RequestID
}

func PreviewRouteComparisonURL(host string, lookup PreviewRouteComparisonLookup) string {
	link := url.URL{Scheme: "https", Host: host,
		Path: "/dashboard/apps/" + lookup.Before.App + "/preview-request-comparisons/" + lookup.Before.RequestID + "/" + lookup.After.RequestID,
		RawQuery: url.Values{"before_deployment": {lookup.Before.DeploymentID}, "after_deployment": {lookup.After.DeploymentID},
			"workload_app": {lookup.Before.WorkloadApp}}.Encode()}
	return link.String()
}

func ParsePreviewRouteComparisonURL(raw string) (string, PreviewRouteComparisonLookup, error) {
	bad := errors.New("use an exact Gregale preview request comparison link")
	u, err := parsePreviewInspectionURL(raw)
	if err != nil || u.RawPath != "" || strings.ContainsRune(raw, '#') {
		return "", PreviewRouteComparisonLookup{}, bad
	}
	pieces := strings.Split(u.Path, "/")
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(pieces) != 7 || pieces[0] != "" || pieces[1] != "dashboard" || pieces[2] != "apps" ||
		pieces[4] != "preview-request-comparisons" || len(query) != 3 || len(query["before_deployment"]) != 1 ||
		len(query["after_deployment"]) != 1 || len(query["workload_app"]) != 1 {
		return "", PreviewRouteComparisonLookup{}, bad
	}
	lookup := PreviewRouteComparisonLookup{
		Before: PreviewRequestLookup{App: pieces[3], WorkloadApp: query.Get("workload_app"), DeploymentID: query.Get("before_deployment"), RequestID: pieces[5]},
		After:  PreviewRequestLookup{App: pieces[3], WorkloadApp: query.Get("workload_app"), DeploymentID: query.Get("after_deployment"), RequestID: pieces[6]},
	}
	if !lookup.valid() {
		return "", PreviewRouteComparisonLookup{}, bad
	}
	return strings.ToLower(u.Host), lookup, nil
}

type PreviewRouteObservation struct {
	PreviewRequestLookup
	CommitSHA   string    `json:"commit_sha"`
	HTTPStatus  int       `json:"http_status"`
	ObservedAt  time.Time `json:"observed_at"`
	EvidenceURL string    `json:"evidence_url"`
}

type PreviewRouteComparison struct {
	AppID         string                   `json:"app_id"`
	WorkloadAppID string                   `json:"workload_app_id"`
	Before        PreviewRouteObservation  `json:"before"`
	After         PreviewRouteObservation  `json:"after"`
	Recovered     bool                     `json:"recovered"`
	ComparisonURL string                   `json:"comparison_url"`
	Publication   *PreviewRoutePublication `json:"publication,omitempty"`
	Production    *PreviewRouteProduction  `json:"production,omitempty"`
}

type PreviewRoutePublication struct {
	Status         string     `json:"status"`
	GitHubCheckURL string     `json:"github_check_url,omitempty"`
	PublishedAt    *time.Time `json:"published_at,omitempty"`
}

func (c PreviewRouteComparison) matches(host string, before PreviewRequestLookup, afterDeployment string, allowedIDs []string) bool {
	actualHost, lookup, err := ParsePreviewRouteComparisonURL(c.ComparisonURL)
	if err != nil || actualHost != host || lookup.Before != before || lookup.After.DeploymentID != afterDeployment ||
		c.Before.PreviewRequestLookup != lookup.Before || c.After.PreviewRequestLookup != lookup.After ||
		!ValidDeploymentResponseCheckID(c.AppID) || !ValidDeploymentResponseCheckID(c.WorkloadAppID) ||
		len(allowedIDs) != 0 && (!slices.Contains(allowedIDs, c.AppID) || !slices.Contains(allowedIDs, c.WorkloadAppID)) ||
		c.Before.HTTPStatus < 400 || c.Before.HTTPStatus > 599 || c.After.HTTPStatus < 200 || c.After.HTTPStatus > 599 ||
		c.Recovered != (c.After.HTTPStatus < 300) || c.After.ObservedAt.Before(c.Before.ObservedAt) {
		return false
	}
	for _, item := range []PreviewRouteObservation{c.Before, c.After} {
		evidenceHost, evidence, err := ParsePreviewRequestEvidenceURL(item.EvidenceURL)
		if err != nil || evidenceHost != host || evidence != item.PreviewRequestLookup ||
			!ValidSourceConfigurationCommit(item.CommitSHA) || item.ObservedAt.IsZero() {
			return false
		}
	}
	return true
}

func (c *Client) VerifyPreviewRoute(ctx context.Context, req PreviewRouteVerification) (PreviewRouteComparison, error) {
	var out PreviewRouteComparison
	before, after, err := req.Targets()
	if err != nil {
		return out, err
	}
	host, _, _ := ParsePreviewRequestEvidenceURL(req.EvidenceURL)
	if err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, previewRouteComparisonPath, req, &out); err != nil {
		return PreviewRouteComparison{}, err
	}
	if !out.matches(host, before, after, req.AllowedAppIDs) {
		return PreviewRouteComparison{}, errors.New("preview route comparison returned an invalid identity")
	}
	return out, nil
}

func (c *Client) GetPreviewRouteComparison(ctx context.Context, link string, allowedAppIDs []string) (PreviewRouteComparison, error) {
	var out PreviewRouteComparison
	host, lookup, err := ParsePreviewRouteComparisonURL(link)
	if err != nil {
		return out, err
	}
	query := url.Values{"url": {link}, "allowed_app_id": allowedAppIDs}
	if err := c.do(ctx, http.MethodGet, previewRouteComparisonPath+"?"+query.Encode(), nil, &out); err != nil {
		return PreviewRouteComparison{}, err
	}
	if out.After.PreviewRequestLookup != lookup.After || !out.matches(host, lookup.Before, lookup.After.DeploymentID, allowedAppIDs) {
		return PreviewRouteComparison{}, errors.New("preview route comparison returned an invalid identity")
	}
	return out, nil
}
