package apihostingreceipt

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

type PreviewFixRequest struct {
	FailedDeploymentID string `json:"failed_deployment_id" jsonschema:"Exact deployment from the original failed preview"`
	FixCommitSHA       string `json:"fix_commit_sha" jsonschema:"Full commit SHA of the proposed fix"`
	FixDeploymentID    string `json:"fix_deployment_id,omitempty" jsonschema:"Exact fix deployment from a previous comparison"`
}

func (r PreviewFixRequest) Validate() error {
	if !api.ValidDeploymentResponseCheckID(r.FailedDeploymentID) || !api.ValidSourceConfigurationCommit(r.FixCommitSHA) ||
		(r.FixDeploymentID != "" && !api.ValidDeploymentResponseCheckID(r.FixDeploymentID)) {
		return errors.New("provide the failed deployment UUID, full fix commit SHA and optional fix deployment UUID")
	}
	if r.FixDeploymentID != "" && samePreviewDeployment(r.FailedDeploymentID, r.FixDeploymentID) {
		return errors.New("choose a different deployment for the fix")
	}
	return nil
}

type PreviewFixRelease struct {
	CommitSHA    string              `json:"commit_sha"`
	DeploymentID string              `json:"deployment_id,omitempty"`
	Check        *NativePreviewCheck `json:"check,omitempty"`
	Build        *PreviewBuild       `json:"build,omitempty"`
}

type PreviewFixComparison struct {
	Preview     string                 `json:"preview"`
	PRNumber    int                    `json:"pr_number"`
	Outcome     string                 `json:"outcome"`
	Detail      string                 `json:"detail"`
	Before      PreviewFixRelease      `json:"before"`
	After       PreviewFixRelease      `json:"after"`
	Recheck     PreviewFixRequest      `json:"recheck"`
	AwaitingFix bool                   `json:"awaiting_fix,omitempty"`
	ReviewURL   string                 `json:"-"`
	Publication *PreviewFixPublication `json:"publication,omitempty"`
}

const (
	PreviewFixVerified      = "verified"
	PreviewBuildFixVerified = "build_verified"
)

func (c PreviewFixComparison) Verified() bool {
	return c.Outcome == PreviewFixVerified || c.Outcome == PreviewBuildFixVerified
}

// PreviewFixReviewURL addresses both immutable deployments on a signed-in page.
func PreviewFixReviewURL(host, preview, failedID, fixID string) string {
	if host == "" || !api.ValidPreviewAppSlug(preview) ||
		!api.ValidDeploymentResponseCheckID(failedID) || !api.ValidDeploymentResponseCheckID(fixID) ||
		samePreviewDeployment(failedID, fixID) {
		return ""
	}
	u := url.URL{Scheme: "https", Host: host, Path: "/dashboard/apps/" + preview + "/deployments/" + fixID + "/preview-fix",
		RawQuery: url.Values{"failed_deployment": {failedID}}.Encode()}
	return u.String()
}

// ComparePreviewFix reads the two stored checks for a single recorded PR
// preview. A first read resolves only the requested current head. Later reads
// accept the returned deployment ID and never substitute the current release.
func ComparePreviewFix(ctx context.Context, c *api.Client, preview api.AppResponse, req PreviewFixRequest) (PreviewFixComparison, error) {
	var out PreviewFixComparison
	if err := req.Validate(); err != nil {
		return out, err
	}
	slug, err := api.PRPreviewSlug(preview.PreviewOfSlug, preview.PreviewPRNumber)
	if err != nil || slug != preview.Slug || preview.ID == "" {
		return out, errors.New("select a recorded GitHub PR preview")
	}
	env, err := c.GetPreviewRepairEnvironment(ctx, preview)
	if err != nil {
		return out, err
	}
	if env == nil {
		return out, errors.New("fix verification requires a recorded PR preview workload")
	}
	member := env.Member(preview.ID, preview.Slug)
	before, err := readPreviewFixRelease(ctx, c, preview, req.FailedDeploymentID, "")
	if err != nil {
		return out, err
	}
	if before.Status != "failed" {
		return out, errors.New("the original deployment did not fail")
	}
	beforeCheck, _ := ReadNativePreviewCheck(before)
	beforeBuild := ReadPreviewBuildFailure(before)
	if repo, ok := PinnedPreviewRepository(before); !ok || !strings.EqualFold(repo, env.RepoFullName) {
		beforeBuild = nil
	}
	if env.TotalWorkloads > 1 && (beforeBuild == nil || beforeCheck != nil) {
		return out, errors.New("multi-workload repair requires a recorded build failure")
	}
	out = PreviewFixComparison{Preview: slug, PRNumber: preview.PreviewPRNumber,
		Before: PreviewFixRelease{CommitSHA: before.CommitSHA, DeploymentID: before.ID, Check: beforeCheck, Build: beforeBuild},
		After:  PreviewFixRelease{CommitSHA: req.FixCommitSHA}, Recheck: req}
	out.Recheck.FailedDeploymentID = before.ID
	fixID := req.FixDeploymentID
	if fixID == "" {
		if env.CommitSHA != req.FixCommitSHA || env.Phase == "closed" {
			out.Outcome, out.Detail = "fix_head_unavailable", "The fix commit is outside the current open PR head. Supply its exact deployment ID."
			out.AwaitingFix = env.Phase != "closed" && (beforeBuild != nil || beforeCheck != nil && beforeCheck.Path != "")
			return out, nil
		}
		fixID = member.DeploymentID
		if fixID == "" {
			out.Outcome, out.Detail = "fix_pending", "The fix commit is waiting for a preview deployment."
			out.AwaitingFix = beforeBuild != nil || beforeCheck != nil && beforeCheck.Path != ""
			return out, nil
		}
	}
	if !api.ValidDeploymentResponseCheckID(fixID) || samePreviewDeployment(before.ID, fixID) {
		return out, errors.New("choose a different exact deployment for the fix")
	}
	after, err := readPreviewFixRelease(ctx, c, preview, fixID, req.FixCommitSHA)
	if err != nil {
		return out, err
	}
	out = compareRecordedPreviewFix(out, before, after)
	out.Publication = out.Publication.ForCurrentRelease(env.Phase != "closed" && env.CommitSHA == after.CommitSHA &&
		(member.DeploymentID == "" || samePreviewDeployment(member.DeploymentID, after.ID)))
	if proof := env.Diagnosis; out.Outcome == PreviewFixVerified && proof != nil && proof.Verification != nil {
		verified := proof.Verification
		u, err := url.Parse(verified.ReviewURL)
		if err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && verified.Verified &&
			verified.Matches(slug, env.CommitSHA, member.DeploymentID) &&
			api.PreviewDeploymentReviewURL(u.Host, slug, verified.DeploymentID) == verified.ReviewURL {
			out.ReviewURL = PreviewFixReviewURL(u.Host, slug, before.ID, after.ID)
		}
	}
	return out, nil
}

// CompareRecordedPreviewFix projects a validated pair without contacting the
// preview. Callers bind the deployment identities to an authorized PR first.
func CompareRecordedPreviewFix(slug string, before, after api.DeploymentResponse) PreviewFixComparison {
	check, _ := ReadNativePreviewCheck(before)
	out := PreviewFixComparison{Preview: slug, PRNumber: before.PRNumber,
		Before:  PreviewFixRelease{CommitSHA: before.CommitSHA, DeploymentID: before.ID, Check: check, Build: ReadPreviewBuildFailure(before)},
		After:   PreviewFixRelease{CommitSHA: after.CommitSHA},
		Recheck: PreviewFixRequest{FailedDeploymentID: before.ID, FixCommitSHA: after.CommitSHA, FixDeploymentID: after.ID}}
	return compareRecordedPreviewFix(out, before, after)
}

func compareRecordedPreviewFix(out PreviewFixComparison, before, after api.DeploymentResponse) PreviewFixComparison {
	afterCheck, _ := ReadNativePreviewCheck(after)
	beforeCheck := out.Before.Check
	out.After.DeploymentID, out.After.Check = after.ID, afterCheck
	out.Recheck.FixDeploymentID = after.ID
	out.Publication = ReadPreviewFixPublication(after.StageState, out.Before.DeploymentID)
	if beforeCheck == nil && out.Before.Build != nil {
		out.After.Build = recordedPreviewBuild(after)
		switch {
		case before.BuildID == after.BuildID || !previewBuildSourceMatches(before, after):
			out.Outcome, out.Detail = "build_source_changed", "The deployments recorded different GitHub build sources or workload roots."
		case out.After.Build != nil && out.After.Build.Status == "completed":
			out.Outcome, out.Detail = PreviewBuildFixVerified, "The selected fix deployment completed its recorded build stage."
		case out.After.Build != nil:
			out.Outcome, out.Detail = "still_failing", "The selected fix deployment recorded a failed build step."
		case previewFixInProgress(after.Status):
			out.Outcome, out.Detail, out.AwaitingFix = "fix_pending", "The selected fix deployment is still building.", true
		default:
			out.Outcome, out.Detail = "evidence_unavailable", "The selected fix deployment has no recorded build completion."
		}
		return out
	}
	switch {
	case beforeCheck == nil:
		out.Outcome, out.Detail = "evidence_unavailable", "The original release has no recorded built-in HTTP check."
	case afterCheck == nil && previewFixInProgress(after.Status):
		out.Outcome, out.Detail = "fix_pending", "The selected fix deployment is still preparing its check."
		out.AwaitingFix = beforeCheck.Path != ""
	case afterCheck == nil:
		out.Outcome, out.Detail = "evidence_unavailable", "The fix release has no recorded built-in HTTP check."
	case beforeCheck.Name != afterCheck.Name || beforeCheck.ContractSHA256 != afterCheck.ContractSHA256 ||
		(beforeCheck.Path != "" && afterCheck.Path != "" && beforeCheck.Path != afterCheck.Path):
		out.Outcome, out.Detail = "check_changed", "The fix release recorded a different HTTP check or verification contract."
	case beforeCheck.Path == "" || afterCheck.Path == "":
		out.Outcome, out.Detail = "evidence_unavailable", "The HTTP check path is unavailable for comparison."
	case afterCheck.Verified:
		out.Outcome, out.Detail = PreviewFixVerified, "The original HTTP check passed on the selected fix deployment."
	default:
		out.Outcome, out.Detail = "still_failing", "The original HTTP check still failed on the selected fix deployment."
	}
	return out
}

func readPreviewFixRelease(ctx context.Context, c *api.Client, preview api.AppResponse, id, commit string) (api.DeploymentResponse, error) {
	d, err := c.GetDeployment(ctx, id)
	if err != nil {
		return d, err
	}
	if !api.ValidDeploymentResponseCheckID(d.ID) || !samePreviewDeployment(d.ID, id) || d.AppID != preview.ID ||
		d.Kind != "preview" || d.PRNumber != preview.PreviewPRNumber || (d.Scope != "" && d.Scope != api.DefaultEnvScope) ||
		!api.ValidSourceConfigurationCommit(d.CommitSHA) || (commit != "" && d.CommitSHA != commit) {
		return d, errors.New("the deployment does not match the selected PR preview and commit")
	}
	return d, nil
}

func samePreviewDeployment(a, b string) bool {
	return strings.EqualFold(strings.ReplaceAll(a, "-", ""), strings.ReplaceAll(b, "-", ""))
}

func previewFixInProgress(status string) bool {
	switch status {
	case "pending", "building", "imaging", "snapshotting":
		return true
	}
	return false
}
