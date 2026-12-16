// Package deploymentrebuild projects the native evidence for one saved
// rebuild. Both watch surfaces use the receipt's exact IDs for every read.
package deploymentrebuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

const PollInterval = 4 * time.Second
const githubAttestationMissing = "attestation_missing"

var ErrIdentity = errors.New("rebuild evidence did not match the saved receipt")

type Watch struct {
	api.DeploymentRebuild
	Observation      Observation                        `json:"observation"`
	Promotion        *Promotion                         `json:"promotion,omitempty"`
	Repair           *previewrepro.ProductionFixPreview `json:"repair,omitempty"`
	RepairSubmission *api.PromotionRepairSubmission     `json:"repair_submission,omitempty"`
}

type Observation struct {
	Phase      string     `json:"phase"`
	Terminal   bool       `json:"terminal"`
	Stage      string     `json:"stage,omitempty"`
	Step       string     `json:"step,omitempty"`
	FailedStep string     `json:"failed_step,omitempty"`
	ErrorCode  string     `json:"error_code,omitempty"`
	Message    string     `json:"message,omitempty"`
	ReleaseURL string     `json:"release_url,omitempty"`
	HTTPCheck  *HTTPCheck `json:"http_check,omitempty"`
	Blocker    *Blocker   `json:"blocker,omitempty"`
}

type HTTPCheck struct {
	DeploymentID string `json:"deployment_id"`
	Path         string `json:"path"`
	Status       string `json:"status"`
	HTTPStatus   int    `json:"http_status"`
}

type Blocker struct {
	Kind   string `json:"kind"`
	Name   string `json:"name,omitempty"`
	Status string `json:"status"`
	detail string
}

// Apply reads the saved receipt before sending a mutation. If a previous
// request already reached the platform, the exact deployment can be recovered
// without starting another approval or build.
func Apply(ctx context.Context, client *api.Client, originalID, rebuildID string) (api.DeploymentRebuild, error) {
	receipt, err := client.GetDeploymentRebuild(ctx, originalID, rebuildID)
	if err != nil {
		return api.DeploymentRebuild{}, err
	}
	if !matchesReceipt(receipt, originalID, rebuildID, nil) {
		return api.DeploymentRebuild{}, ErrIdentity
	}
	if receipt.Status == "accepted" || receipt.Status == "submitting" {
		return receipt, nil
	}
	submitted, err := client.ApplyDeploymentRebuild(ctx, originalID, rebuildID)
	if err == nil && !matchesReceipt(submitted, originalID, rebuildID, &Watch{DeploymentRebuild: receipt}) {
		return api.DeploymentRebuild{}, ErrIdentity
	}
	return submitted, err
}

// Read observes an existing receipt without invoking the app or applying a
// rebuild. appID pins the authorized app when the caller has already resolved
// that identity. previous pins the first accepted target during a CLI watch.
func Read(ctx context.Context, client *api.Client, appID, originalID, rebuildID, dashboardBase string, previous *Watch) (Watch, error) {
	receipt, err := client.GetDeploymentRebuild(ctx, originalID, rebuildID)
	if err != nil {
		return Watch{}, err
	}
	if !matchesReceipt(receipt, originalID, rebuildID, previous) {
		return Watch{}, ErrIdentity
	}
	out := Watch{DeploymentRebuild: receipt, Observation: Observation{Phase: receipt.Status, Terminal: receipt.Status != "submitting"}}
	if receipt.Status != "accepted" {
		return out, nil
	}
	d, err := client.GetDeployment(ctx, receipt.DeploymentID)
	if err != nil {
		return Watch{}, err
	}
	var stage state.StageState
	if err := json.Unmarshal(d.StageState, &stage); err != nil {
		return Watch{}, ErrIdentity
	}
	if !matchesDeployment(d, stage, receipt, appID) {
		return Watch{}, ErrIdentity
	}
	out.DeploymentStatus = d.Status
	out.Observation = describeDeployment(out, d, stage, dashboardBase)
	switch out.Observation.Phase {
	case "building", "failed":
		readBuildSteps(ctx, client, &out)
	case "checking", "superseded":
		if err := readStagingChecks(ctx, client, &out, d.AppID, stage.StagedGitHubCheck); err != nil {
			return Watch{}, err
		}
		if p := out.Promotion; p != nil && p.Failure != nil && api.ValidPreviewReviewPath(p.Failure.Path) {
			selection := previewrepro.ProductionRepair{App: out.App, AppID: d.AppID, PromotionAttemptID: p.AttemptID,
				DeploymentID: out.DeploymentID, Repository: out.Repository, CommitSHA: out.CommitSHA, Path: p.Failure.Path}
			if repair, err := previewrepro.ReadRegisteredPromotionFix(ctx, client, selection); err == nil {
				out.Repair = repair
			}
			if out.Repair == nil {
				if submission, err := client.GetPromotionRepairSubmission(ctx, out.App, p.AttemptID); err == nil &&
					submission.App == out.App && submission.PromotionAttemptID == p.AttemptID &&
					submission.Path == p.Failure.Path && strings.EqualFold(submission.Repository, out.Repository) {
					out.RepairSubmission = &submission
				}
			}
		}
	}
	return out, nil
}

func matchesReceipt(receipt api.DeploymentRebuild, originalID, rebuildID string, previous *Watch) bool {
	if !sameReleaseID(receipt.ID, rebuildID) || !sameReleaseID(receipt.OriginalDeploymentID, originalID) || !api.ValidAppSlug(receipt.App) ||
		!api.ValidSourceConfigurationCommit(receipt.CommitSHA) || !api.ValidDeploymentRebuildCache(receipt.CacheMode) {
		return false
	}
	if previous != nil && (receipt.App != previous.App || receipt.CommitSHA != previous.CommitSHA ||
		previous.DeploymentID != "" && previous.DeploymentID != receipt.DeploymentID ||
		previous.BuildID != "" && previous.BuildID != receipt.BuildID) {
		return false
	}
	switch receipt.Status {
	case "accepted":
		return api.ValidDeploymentResponseCheckID(receipt.DeploymentID) && !sameReleaseID(receipt.DeploymentID, originalID) &&
			api.ValidDeploymentResponseCheckID(receipt.BuildID)
	case "planned", "submitting", "resume_available", "expired":
		return receipt.BuildID == ""
	default:
		return false
	}
}

func sameReleaseID(a, b string) bool {
	if a == b {
		return true
	}
	left, leftErr := uuid.Parse(a)
	right, rightErr := uuid.Parse(b)
	return leftErr == nil && rightErr == nil && left == right
}

func matchesDeployment(d api.DeploymentResponse, stage state.StageState, receipt api.DeploymentRebuild, appID string) bool {
	return d.ID == receipt.DeploymentID && d.BuildID == receipt.BuildID && d.CommitSHA == receipt.CommitSHA &&
		d.Kind == string(state.DeploymentKindGitHub) && (d.Scope == "" || d.Scope == api.DefaultEnvScope) &&
		api.ValidDeploymentResponseCheckID(d.AppID) && (appID == "" || d.AppID == appID) &&
		stage.Rebuild != nil && *stage.Rebuild == receipt.DeploymentRebuildSource &&
		stage.StagedResponsePath == receipt.ProbePath && stage.StagedPredecessorID == receipt.PredecessorID
}

func describeDeployment(out Watch, d api.DeploymentResponse, stage state.StageState, dashboardBase string) Observation {
	view := Observation{Phase: "building", Stage: string(stage.Current)}
	if host := previewrepro.DashboardHost(dashboardBase); host != "" {
		view.ReleaseURL = (&url.URL{Scheme: "https", Host: host, Path: "/dashboard/releases/" + d.ID}).String()
	}
	if check := apihostingreceipt.StagedDeploymentResponse(d); check != nil && check.HTTPStatus != 0 {
		view.HTTPCheck = &HTTPCheck{DeploymentID: d.ID, Path: check.Path, Status: check.Status, HTTPStatus: check.HTTPStatus}
	}
	switch {
	case d.Status == string(state.DeployFailed), out.BuildStatus == string(state.BuildFailed):
		view.Phase, view.Terminal, view.ErrorCode, view.Message = "failed", true, d.ErrorCode, d.ErrorHint
		for _, item := range stage.History {
			if item.Status == "failed" {
				view.Stage = string(item.Name)
				break
			}
		}
	case d.Status == string(state.DeployCancelled), d.Status == string(state.DeploySuperseded), d.Status == string(state.DeployBuilt):
		view.Phase, view.Terminal = d.Status, true
	case out.BuildStatus == string(state.BuildCancelled):
		view.Phase, view.Terminal = "cancelled", true
	case d.Status == string(state.DeployLive) && out.BuildStatus == string(state.BuildSucceeded):
		view.Phase = "checking"
	}
	return view
}

func readStagingChecks(ctx context.Context, client *api.Client, out *Watch, appID string, requirement *state.StagedGitHubCheck) error {
	view := &out.Observation
	if view.HTTPCheck == nil || view.HTTPCheck.Status != "verified" {
		return nil
	}
	timeline, err := client.GetReleaseTimeline(ctx, out.DeploymentID)
	if err != nil {
		return err
	}
	if timeline.DeploymentID != out.DeploymentID || timeline.App != out.App || timeline.CommitSHA != out.CommitSHA ||
		(timeline.Scope != "" && timeline.Scope != api.DefaultEnvScope) ||
		timeline.Evidence != nil && timeline.Evidence.AppID != appID {
		return ErrIdentity
	}
	if timeline.Evidence != nil && timeline.Evidence.Promotion != nil {
		out.Promotion = readPromotion(ctx, client, *out, timeline.Evidence)
	}
	if view.Phase == "superseded" || timeline.Phase == api.ReleasePhaseSuperseded {
		view.Phase, view.Terminal = "superseded", true
		return nil
	}
	if timeline.Evidence == nil || timeline.Evidence.Staging == nil {
		return nil
	}
	staging := timeline.Evidence.Staging
	if staging.Path != view.HTTPCheck.Path || staging.Status != "verified" || staging.HTTPStatus != view.HTTPCheck.HTTPStatus {
		return ErrIdentity
	}
	switch timeline.Evidence.ApprovalState {
	case api.ReleaseApprovalStateRejected:
		view.Phase, view.Terminal = "blocked", true
		view.Blocker = &Blocker{Kind: "release_approval", Status: api.ReleaseApprovalStateRejected}
		view.Message = "The release approval was rejected. Review a new release before trying again."
		return nil
	case api.ReleaseApprovalStateExpired:
		view.Phase, view.Terminal = "blocked", true
		view.Blocker = &Blocker{Kind: "release_approval", Status: api.ReleaseApprovalStateExpired}
		view.Message = "The release approval expired. Review a new release before trying again."
		return nil
	}
	if blocker, err := firstBlocker(*out, staging, requirement); err != nil {
		return err
	} else if blocker != nil {
		view.Blocker, view.Message = blocker, blocker.detail
		switch blocker.Status {
		case "failed", api.DeploymentCheckPolicyChanged, githubAttestationMissing, apihostingreceipt.StagedBrowserCheckExpired:
			view.Phase, view.Terminal = "blocked", true
		}
		return nil
	}
	switch timeline.Evidence.ApprovalState {
	case api.ReleaseApprovalStateWaiting:
		view.Phase, view.Terminal = "awaiting_approval", true
		return nil
	case api.ReleaseApprovalStateApproved, api.ReleaseApprovalStateNotRequired:
		view.Phase, view.Terminal = "verified", true
	default:
		view.Blocker = &Blocker{Kind: "release_approval", Status: "unavailable"}
		view.Message = "The release approval status could not be read. The watch will retry."
		return nil
	}
	if out.Promotion == nil && timeline.Evidence.Promotion == nil {
		out.Promotion = readPromotion(ctx, client, *out, timeline.Evidence)
	}
	return nil
}

func firstBlocker(out Watch, staging *api.ReleaseStagingEvidence, requirement *state.StagedGitHubCheck) (*Blocker, error) {
	var pending *Blocker
	observed := make(map[string]api.GitHubReleaseCheckEvidence)
	if policy := staging.CheckPolicy; policy != nil {
		if policy.Revision != out.PolicyRevision || policy.Status == api.DeploymentCheckPolicyChanged {
			return &Blocker{Kind: "deployment_policy", Status: api.DeploymentCheckPolicyChanged}, nil
		}
		if policy.Status == api.GitHubReleaseCheckUnavailable && len(policy.Checks) == 0 {
			pending = &Blocker{Kind: "deployment_policy", Status: api.GitHubReleaseCheckUnavailable,
				detail: "The current deployment check policy could not be read. The watch will retry."}
		}
		for _, job := range policy.Checks {
			if job.DeploymentID != out.DeploymentID || job.CommitSHA != out.CommitSHA {
				return nil, fmt.Errorf("%w: GitHub job", ErrIdentity)
			}
			observed[job.Workflow+":"+job.Job] = job
		}
	}
	if job := staging.GitHubCheck; job != nil {
		selector := job.Workflow + ":" + job.Job
		commitScoped := requirement != nil && requirement.Policy == nil && !requirement.DeploymentScoped &&
			requirement.JobSelector() == selector
		if job.CommitSHA != out.CommitSHA || (job.DeploymentID != out.DeploymentID && (!commitScoped || job.DeploymentID != "")) {
			return nil, fmt.Errorf("%w: GitHub job", ErrIdentity)
		}
		observed[selector] = *job
	}
	for _, selector := range out.RequiredChecks {
		job := observed[selector]
		status := job.Status
		if status == api.GitHubReleaseCheckUnavailable && job.DeploymentAttestationMissing {
			detail := job.Detail()
			if job.RunURL != "" {
				detail += " GitHub Actions run: " + job.RunURL
			}
			return &Blocker{Kind: "github_job", Name: selector, Status: githubAttestationMissing, detail: detail}, nil
		}
		if status == api.GitHubReleaseCheckPassed {
			continue
		}
		if status == "" {
			status = api.GitHubReleaseCheckPending
		}
		b := &Blocker{Kind: "github_job", Name: selector, Status: status}
		if status == api.GitHubReleaseCheckFailed {
			return b, nil
		}
		if pending == nil {
			pending = b
		}
	}
	if out.BrowserCheckSpec != "" && staging.BrowserStatus != api.PreviewBrowserCheckPassed {
		status := staging.BrowserStatus
		if status == "" {
			status = "pending"
		}
		browser := &Blocker{Kind: "browser_check", Name: out.BrowserCheckSpec, Status: status}
		if status == api.PreviewBrowserCheckFailed || status == apihostingreceipt.StagedBrowserCheckExpired {
			browser.detail = apihostingreceipt.StagedBrowserCheckDetail(status, staging.FirstFailure, staging.BrowserRunURL)
			return browser, nil
		}
		if pending == nil {
			return browser, nil
		}
	}
	return pending, nil
}
