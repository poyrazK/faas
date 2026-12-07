// Package previewregression finds a regression in recorded PR preview checks.
package previewregression

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

const (
	HistoryLimit = 100
	Confirmed    = "confirmed"
	Inconclusive = "inconclusive"
)

var ErrInvalidTarget = errors.New("select an exact failed deployment of this recorded PR preview")

type Request struct {
	FailedDeploymentID string `json:"failed_deployment_id" jsonschema:"Exact deployment UUID from the failed preview"`
}

type Release struct {
	DeploymentID string `json:"deployment_id"`
	CommitSHA    string `json:"commit_sha"`
	Revision     int    `json:"revision,omitempty"`
	HTTPStatus   int    `json:"http_status,omitempty"`
	EvidenceURL  string `json:"evidence_url"`
}

type Gap struct {
	Revision int      `json:"revision"`
	Reason   string   `json:"reason"`
	Release  *Release `json:"release,omitempty"`
}

func (g Gap) Label() string {
	switch g.Reason {
	case "deployment_unavailable":
		return "Deployment unavailable"
	case "receipt_unavailable":
		return "Recorded check unavailable"
	case "check_changed":
		return "Check or contract changed"
	default:
		return "Evidence unavailable"
	}
}

type Result struct {
	Preview                 string          `json:"preview"`
	PRNumber                int             `json:"pr_number"`
	Outcome                 string          `json:"outcome"`
	Detail                  string          `json:"detail"`
	CheckName               string          `json:"check_name,omitempty"`
	CheckPath               string          `json:"check_path,omitempty"`
	Failed                  Release         `json:"failed"`
	LastPassing             *Release        `json:"last_passing,omitempty"`
	EarliestObservedFailure *Release        `json:"earliest_observed_failure,omitempty"`
	FirstFailing            *Release        `json:"first_failing,omitempty"`
	Gap                     *Gap            `json:"gap,omitempty"`
	SameCommit              bool            `json:"same_commit,omitempty"`
	ReviewURL               string          `json:"review_url"`
	ReleaseDiff             *ReleaseChanges `json:"release_diff,omitempty"`
	contractSHA256          string
}

func (r Request) Validate() error {
	if !api.ValidDeploymentResponseCheckID(r.FailedDeploymentID) {
		return ErrInvalidTarget
	}
	return nil
}

func ValidateTarget(preview api.AppResponse, request Request, failed api.DeploymentResponse) error {
	slug, err := api.PRPreviewSlug(preview.PreviewOfSlug, preview.PreviewPRNumber)
	if err != nil || slug != preview.Slug || preview.ID == "" || request.Validate() != nil ||
		!matchesPreview(preview, failed) || failed.Status != "failed" ||
		!strings.EqualFold(strings.ReplaceAll(failed.ID, "-", ""), strings.ReplaceAll(request.FailedDeploymentID, "-", "")) {
		return ErrInvalidTarget
	}
	return nil
}

// Find reads only deployment metadata and receipts. The history is anchored
// to the supplied release so a later push cannot replace the investigation.
func Find(ctx context.Context, client *api.Client, preview api.AppResponse, request Request, dashboardFallback string) (Result, error) {
	if err := request.Validate(); err != nil {
		return Result{}, err
	}
	failed, err := client.GetDeployment(ctx, request.FailedDeploymentID)
	if err != nil {
		return Result{}, err
	}
	if err := ValidateTarget(preview, request, failed); err != nil {
		return Result{}, err
	}
	var history []api.DeploymentResponse
	if failed.Revision > 1 {
		created, err := time.Parse(time.RFC3339Nano, failed.CreatedAt)
		if err != nil {
			return Result{}, errors.New("the failed deployment has no valid creation time")
		}
		page, err := client.ListAppDeployments(ctx, preview.Slug, HistoryBefore(created).Format(time.RFC3339Nano), HistoryLimit+1)
		if err != nil {
			return Result{}, err
		}
		history = page.Items
	}
	base := previewDashboardOrigin(ctx, client, preview)
	if base == "" {
		base = dashboardFallback
	}
	return Analyze(preview, failed, history, base), nil
}

// Hosted MCP can reach the API through an internal transport URL. Resolve
// browser links from a platform-issued link bound to this preview identity.
// The current head is used only to validate that link, never to select a release.
func previewDashboardOrigin(ctx context.Context, client *api.Client, preview api.AppResponse) string {
	env, err := client.GetRecordedPreviewEnvironment(ctx, preview)
	if err != nil || env == nil {
		return ""
	}
	member := env.RootMember(preview.ID)
	if member == nil || !api.ValidDeploymentResponseCheckID(member.DeploymentID) {
		return ""
	}
	origin := func(raw string, expected func(string, string, string) string) string {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
			raw != expected(u.Host, preview.Slug, member.DeploymentID) {
			return ""
		}
		return "https://" + u.Host
	}
	if diagnosis := env.Diagnosis; diagnosis != nil && diagnosis.Verification != nil {
		proof := diagnosis.Verification
		if proof.Matches(preview.Slug, env.CommitSHA, member.DeploymentID) {
			if proof.Verified {
				if base := origin(proof.ReviewURL, api.PreviewDeploymentReviewURL); base != "" {
					return base
				}
			} else if proof.Diagnostics != nil {
				if base := origin(proof.Diagnostics.URL, api.PreviewFailureDiagnosticsURL); base != "" {
					return base
				}
			}
		}
	}
	if env.Feedback != nil {
		return origin(env.Feedback.ReviewURL, api.PreviewFeedbackReviewURL)
	}
	return ""
}

// HistoryBefore includes the anchor's second because deployment detail
// responses round creation times to seconds. Analyze orders by revision.
func HistoryBefore(created time.Time) time.Time {
	return created.UTC().Truncate(time.Second).Add(time.Second)
}

// Analyze expects an authorized and validated failed deployment and a bounded
// history from the same app. Revision holes count as missing evidence.
func Analyze(preview api.AppResponse, failed api.DeploymentResponse, history []api.DeploymentResponse, dashboardBase string) Result {
	release := func(d api.DeploymentResponse, check *apihostingreceipt.NativePreviewCheck) Release {
		out := Release{DeploymentID: d.ID, CommitSHA: d.CommitSHA, Revision: d.Revision,
			EvidenceURL: deploymentLink(dashboardBase, preview.Slug, d.ID, "", "preview-response")}
		if check != nil {
			out.HTTPStatus = check.HTTPStatus
		}
		return out
	}
	baseline, _ := apihostingreceipt.ReadNativePreviewCheck(failed)
	out := Result{Preview: preview.Slug, PRNumber: preview.PreviewPRNumber, Outcome: Inconclusive,
		Failed: release(failed, baseline), ReviewURL: ReviewURL(dashboardBase, preview.Slug, failed.ID)}
	if baseline == nil || baseline.Path == "" {
		out.Detail = "The selected deployment has no comparable recorded HTTP check."
		return out
	}
	observed := out.Failed
	out.EarliestObservedFailure = &observed
	out.CheckName, out.CheckPath = baseline.Name, baseline.Path
	out.contractSHA256 = baseline.ContractSHA256
	if failed.Revision <= 0 {
		out.Detail = "The selected deployment has no revision to order its history."
		return out
	}

	oldest := max(1, failed.Revision-HistoryLimit)
	byRevision := make(map[int]api.DeploymentResponse, len(history))
	for _, d := range history {
		if d.Revision >= oldest && d.Revision < failed.Revision {
			byRevision[d.Revision] = d
		}
	}
	for revision := failed.Revision - 1; revision >= oldest; revision-- {
		d := byRevision[revision]
		if !matchesPreview(preview, d) {
			if out.Gap == nil {
				out.Gap = &Gap{Revision: revision, Reason: "deployment_unavailable"}
			}
			continue
		}
		check, _ := apihostingreceipt.ReadNativePreviewCheck(d)
		item := release(d, check)
		switch {
		case check == nil || check.Path == "":
			if out.Gap == nil {
				out.Gap = &Gap{Revision: revision, Reason: "receipt_unavailable", Release: &item}
			}
		case check.Name != baseline.Name || check.Path != baseline.Path || check.ContractSHA256 != baseline.ContractSHA256:
			if out.Gap == nil {
				out.Gap = &Gap{Revision: revision, Reason: "check_changed", Release: &item}
			}
		case check.Verified:
			out.LastPassing = &item
		case out.Gap == nil:
			out.EarliestObservedFailure = &item
		}
		if out.LastPassing != nil {
			break
		}
	}
	switch {
	case out.Gap != nil:
		out.Detail = "The recorded checks leave a gap in the regression range."
	case out.LastPassing == nil:
		out.Detail = "No prior passing result for this check was found in the inspected history."
	default:
		out.Outcome = Confirmed
		out.Detail = "The same recorded check changed from passing to failing between these deployments."
		out.FirstFailing = out.EarliestObservedFailure
		out.SameCommit = out.LastPassing.CommitSHA == out.FirstFailing.CommitSHA
	}
	return out
}

func matchesPreview(preview api.AppResponse, d api.DeploymentResponse) bool {
	return d.AppID == preview.ID && d.PRNumber == preview.PreviewPRNumber && d.Kind == "preview" &&
		(d.Scope == "" || d.Scope == api.DefaultEnvScope) &&
		api.ValidDeploymentResponseCheckID(d.ID) && api.ValidSourceConfigurationCommit(d.CommitSHA)
}

func ReviewURL(base, slug, deploymentID string) string {
	return deploymentLink(base, slug, deploymentID, "/preview-regression", "")
}

func (r Result) ChangesURL() string {
	return r.ReviewURL + "?changes=1#preview-regression-changes"
}

// FirstFailureCheck revalidates the recorded HTTP evidence of the first
// failing deployment before including it in a fix handoff.
func (r Result) FirstFailureCheck(preview api.AppResponse, failed api.DeploymentResponse) *apihostingreceipt.NativePreviewCheck {
	if r.Outcome != Confirmed || r.FirstFailing == nil || r.Preview != preview.Slug ||
		ValidateTarget(preview, Request{FailedDeploymentID: r.FirstFailing.DeploymentID}, failed) != nil ||
		failed.CommitSHA != r.FirstFailing.CommitSHA || failed.Revision != r.FirstFailing.Revision {
		return nil
	}
	check, _ := apihostingreceipt.ReadNativePreviewCheck(failed)
	if check == nil || check.Verified || check.Name != r.CheckName || check.Path != r.CheckPath ||
		check.ContractSHA256 != r.contractSHA256 || check.HTTPStatus != r.FirstFailing.HTTPStatus {
		return nil
	}
	return check
}

func deploymentLink(base, slug, deploymentID, suffix, fragment string) string {
	if !api.ValidPreviewAppSlug(slug) || !api.ValidDeploymentResponseCheckID(deploymentID) {
		return ""
	}
	path := url.URL{Path: "/dashboard/apps/" + slug + "/deployments/" + deploymentID + suffix, Fragment: fragment}
	if origin, err := url.Parse(base); err == nil && origin.Host != "" && origin.User == nil &&
		(origin.Scheme == "https" || origin.Scheme == "http") {
		path.Scheme, path.Host = origin.Scheme, origin.Host
	}
	return path.String()
}
