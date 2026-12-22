package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// FirstGitPreviewPlanRequest describes a private preview of a connected GitHub source.
type FirstGitPreviewPlanRequest struct {
	PullRequest   string `json:"pull_request,omitempty"`
	RepositoryURL string `json:"repository_url,omitempty"`
	SourceRoot    string `json:"source_root,omitempty" jsonschema:"App dir, default repo root"`
	CheckPath     string `json:"check_path,omitempty" jsonschema:"GET, default health route or /"`
	// StartCommand pins the command when the repository's is missing or
	// only guessed (ADR-20261218222848 amendment 1). It becomes the app's
	// start command for previews and production.
	StartCommand string `json:"start_command,omitempty"`
}

// FirstGitWorkloadCandidate is one deployable root a first Git deploy plan
// found; re-plan with its source_root to choose it.
type FirstGitWorkloadCandidate struct {
	SourceRoot   string `json:"source_root"`
	Framework    string `json:"framework"`
	StartCommand string `json:"start_command,omitempty"`
}

type FirstGitPreviewOperation struct {
	OperationID string `json:"operation_id" jsonschema:"From the plan"`
	FreshProbe  bool   `json:"fresh_probe,omitempty"`
	// RepositoryScope is accepted by the enable-previews action only.
	RepositoryScope    bool   `json:"repository_scope,omitempty"`
	StageProduction    bool   `json:"stage_production,omitempty"`
	ActivateProduction bool   `json:"activate_production,omitempty"`
	ActivationReview   string `json:"activation_review,omitempty"`
}

// FirstGitPreview is the shared review and recovery receipt. OperationID binds
// the reviewed inputs; it does not grant access to the account or preview.
type FirstGitPreview struct {
	NextActions        []FirstGitNextAction           `json:"next_actions,omitempty"`
	OperationID        string                         `json:"operation_id,omitempty"`
	Status             string                         `json:"status"`
	PullRequest        string                         `json:"pull_request,omitempty"`
	RepositoryURL      string                         `json:"repository_url,omitempty"`
	Production         *FirstGitProductionStage       `json:"production,omitempty"`
	Activation         *FirstGitProductionActivation  `json:"activation,omitempty"`
	Quota              *FirstGitPreviewQuota          `json:"quota,omitempty"`
	CommitSHA          string                         `json:"commit_sha"`
	CurrentHeadSHA     string                         `json:"current_head_sha,omitempty"`
	HeadStatus         string                         `json:"head_status,omitempty"`
	SourceRoot         string                         `json:"source_root"`
	BaseBranch         string                         `json:"base_branch,omitempty"`
	PreviewAppLimit    int                            `json:"preview_app_limit,omitempty"`
	Framework          string                         `json:"framework"`
	StartCommand       string                         `json:"start_command"`
	StartCommandPinned bool                           `json:"start_command_pinned,omitempty"`
	CheckPath          string                         `json:"check_path"`
	App                string                         `json:"app"`
	PreviewApp         string                         `json:"preview_app"`
	Visibility         AppVisibility                  `json:"visibility"`
	ReviewURL          string                         `json:"review_url,omitempty"`
	PreviewURL         string                         `json:"preview_url,omitempty"`
	SecretEntry        *FirstGitPreviewSecretEntry    `json:"secret_entry,omitempty"`
	MissingKeys        []string                       `json:"missing_keys,omitempty"`
	ReviewExpires      *time.Time                     `json:"review_expires_at,omitempty"`
	DeploymentID       string                         `json:"deployment_id,omitempty"`
	DeploymentState    string                         `json:"deployment_status,omitempty"`
	Verification       *DeploymentResponseCheckResult `json:"verification,omitempty"`
	Proof              *PreviewVerificationResponse   `json:"proof,omitempty"`
	// VerificationCheckedAt is when the probe in Verification ran. Proof keeps
	// its own CheckedAt, so the saved proof and the latest probe stay apart.
	VerificationCheckedAt *time.Time `json:"verification_checked_at,omitempty"`
	AutomaticPreviews     bool       `json:"automatic_previews,omitempty"`
	RepositoryPreviews    bool       `json:"repository_previews,omitempty"`
	Verified              bool       `json:"verified"`
}

// FirstGitProductionStage identifies the verified preview that supplies the
// staged production build's source. The production deployment ID and its
// response receipt are returned in FirstGitPreview's release fields.
type FirstGitProductionStage struct {
	PreviewDeploymentID string `json:"preview_deployment_id"`
	Scope               string `json:"scope"`
	TrafficPercent      int    `json:"traffic_percent"`
}

const (
	FirstGitActivationReviewRequired = "review_required"
	FirstGitActivationPending        = "pending"
	FirstGitActivationVerified       = "verified"
	FirstGitActivationWithdrawn      = "withdrawn"
	FirstGitActivationSuperseded     = "superseded"
)

// FirstGitProductionActivation describes the reviewed public route and the
// durable outcome of activating that exact release.
type FirstGitProductionActivation struct {
	ProductionURL   string                        `json:"production_url"`
	Visibility      AppVisibility                 `json:"visibility,omitempty"`
	TrafficPercent  int                           `json:"traffic_percent"`
	ReviewToken     string                        `json:"review_token,omitempty"`
	ReviewExpiresAt *time.Time                    `json:"review_expires_at,omitempty"`
	AcceptedAt      *time.Time                    `json:"accepted_at,omitempty"`
	Proof           *PromotionServingVerification `json:"proof,omitempty"`
}

// FirstGitPreviewQuota is a read-only preflight for a repository preview.
type FirstGitPreviewQuota struct {
	AppSlotsAvailable       int  `json:"app_slots_available"`
	DeveloperSlotsAvailable int  `json:"developer_slots_available"`
	NeedsAppSlot            bool `json:"needs_app_slot"`
	NeedsDeveloperSlot      bool `json:"needs_developer_slot"`
}

// FirstGitPreviewSecretEntry is the owner handoff for a missing preview key.
// Only the signed-in owner can use EntryURL to enter a value.
type FirstGitPreviewSecretEntry struct {
	Key       string `json:"key"`
	Scope     string `json:"scope"`
	EntryURL  string `json:"entry_url"`
	ExpiresAt string `json:"expires_at"`
}

const (
	FirstGitPreviewReviewTTL  = 15 * time.Minute
	FirstGitPreviewReceiptTTL = 24 * time.Hour
	firstGitPreviewEndpoint   = "/v1/first-git-previews/"
)

func (c *Client) PlanFirstGitPreview(ctx context.Context, req FirstGitPreviewPlanRequest) (FirstGitPreview, error) {
	var out FirstGitPreview
	return out, c.doWithoutIdempotencyKey(ctx, http.MethodPost, firstGitPreviewEndpoint+"plan", req, &out)
}

// FirstGitPreviewSource normalizes links before sending them to the API.
// A repository URL refers to its default branch, never to a pull request.
func FirstGitPreviewSource(raw string) (FirstGitPreviewPlanRequest, error) {
	if strings.HasPrefix(raw, "https://") {
		if repo := NormalizePreviewReleaseRepository(raw); repo != "" {
			return FirstGitPreviewPlanRequest{RepositoryURL: "https://github.com/" + repo}, nil
		}
		if repo, pr, err := ParseGitHubPullRequestURL(raw); err == nil {
			return FirstGitPreviewPlanRequest{PullRequest: fmt.Sprintf("https://github.com/%s/pull/%d", strings.ToLower(repo), pr)}, nil
		}
	}
	return FirstGitPreviewPlanRequest{}, errors.New("provide an HTTPS GitHub repository or pull request URL")
}

// ForSource preserves all matching attempts. Never guess among several reviews.
func (list FirstGitPreviewList) ForSource(source FirstGitPreviewPlanRequest) FirstGitPreviewList {
	if source.PullRequest == "" && source.RepositoryURL == "" {
		return list
	}
	out := FirstGitPreviewList{Items: []FirstGitPreview{}}
	for _, item := range list.Items {
		if strings.EqualFold(item.PullRequest, source.PullRequest) && strings.EqualFold(item.RepositoryURL, source.RepositoryURL) {
			out.Items = append(out.Items, item)
		}
	}
	return out
}

// HasExactPreviewProof accepts either an in-flight probe result or the stored
// proof of an earlier check against this private deployment.
func (v FirstGitPreview) HasExactPreviewProof() bool {
	if v.Status != "verified" || !v.Verified || v.Visibility != AppVisibilityInternal || v.DeploymentID == "" ||
		v.PreviewApp == "" || v.CommitSHA == "" || v.CheckPath == "" {
		return false
	}
	if check := v.Verification; check != nil && (check.DeploymentID != v.DeploymentID || check.HTTPStatus < 200 || check.HTTPStatus >= 300) {
		return false
	}
	if proof := v.Proof; proof != nil {
		// A fresh 2xx probe may answer with a different 2xx than the saved
		// proof; both being successful is what matters.
		return proof.Verified && proof.CheckedPath == v.CheckPath && proof.Matches(v.PreviewApp, v.CommitSHA, v.DeploymentID) &&
			proof.HTTPStatus >= 200 && proof.HTTPStatus < 300
	}
	return v.Verification != nil
}

// ResponseEvidence describes the saved proof and the latest probe as
// separate lines, so a later failed check never reads as the saved proof and
// a saved proof never hides a failing app.
func (v FirstGitPreview) ResponseEvidence() []string {
	var lines []string
	proof, check := v.Proof, v.Verification
	if proof != nil {
		verb := "Checked"
		if proof.Verified {
			verb = "Verified"
		}
		lines = append(lines, fmt.Sprintf("%s at %s: GET %s returned HTTP %d from deployment %s",
			verb, proof.CheckedAt.UTC().Format(time.RFC3339), proof.CheckedPath, proof.HTTPStatus, proof.DeploymentID))
	}
	if check == nil || proof != nil && sameResponseCheck(*proof, *check, v.VerificationCheckedAt) {
		return lines
	}
	when := "Last checked"
	if v.VerificationCheckedAt != nil {
		when += " at " + v.VerificationCheckedAt.UTC().Format(time.RFC3339)
	}
	return append(lines, fmt.Sprintf("%s: GET %s returned HTTP %d from deployment %s", when, v.CheckPath, check.HTTPStatus, check.DeploymentID))
}

// sameResponseCheck reports whether the saved proof was recorded by the probe
// in Verification, which then needs no second line.
func sameResponseCheck(proof PreviewVerificationResponse, check DeploymentResponseCheckResult, checkedAt *time.Time) bool {
	if proof.HTTPStatus != check.HTTPStatus || proof.DeploymentID != check.DeploymentID {
		return false
	}
	if checkedAt == nil {
		return true
	}
	gap := checkedAt.Sub(proof.CheckedAt)
	return gap < time.Minute && gap > -time.Minute
}

// FirstGitPreviewList contains the most recent signed reviews for this account.
type FirstGitPreviewList struct {
	Items []FirstGitPreview `json:"items"`
}

func (c *Client) ListFirstGitPreviews(ctx context.Context) (FirstGitPreviewList, error) {
	var out FirstGitPreviewList
	err := c.do(ctx, http.MethodGet, "/v1/first-git-previews", nil, &out)
	return out, err
}

// ApplyFirstGitPreview submits the reviewed immutable source, then observes
// the durable deployment receipt. Use ContinueFirstGitPreview to verify it.
func (c *Client) ApplyFirstGitPreview(ctx context.Context, operation string) (FirstGitPreview, error) {
	return c.submitFirstGitBuild(ctx, FirstGitPreviewOperation{OperationID: operation})
}

// Apply returns a native deployment acceptance or a review receipt (for
// configuration and recovered stages). Bind the subsequent status read to
// the exact accepted deployment before returning it to a CLI or MCP client.
func (c *Client) submitFirstGitBuild(ctx context.Context, req FirstGitPreviewOperation) (FirstGitPreview, error) {
	var accepted struct {
		FirstGitPreview
		ID string `json:"id"`
	}
	if err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, firstGitPreviewEndpoint+"apply", req, &accepted); err != nil {
		return FirstGitPreview{}, err
	}
	mismatch := errors.New("first Git receipt does not match the accepted deployment")
	if accepted.OperationID != "" && accepted.OperationID != req.OperationID {
		return FirstGitPreview{}, mismatch
	}
	if accepted.ID == "" && accepted.OperationID == req.OperationID &&
		(accepted.Status == "configuration_required" || req.StageProduction && accepted.Production != nil) {
		return accepted.FirstGitPreview, nil
	}
	id := accepted.ID
	if id == "" {
		id = accepted.DeploymentID
	}
	if id == "" || accepted.DeploymentID != "" && accepted.DeploymentID != id {
		return FirstGitPreview{}, mismatch
	}
	out, err := c.firstGitPreviewStatus(ctx, req, "status")
	if err != nil {
		return FirstGitPreview{}, err
	}
	if out.OperationID != req.OperationID || out.DeploymentID != id {
		return FirstGitPreview{}, mismatch
	}
	return out, nil
}

// GetFirstGitPreviewStatus observes the operation without waking the preview.
func (c *Client) GetFirstGitPreviewStatus(ctx context.Context, operation string) (FirstGitPreview, error) {
	return c.firstGitPreviewStatus(ctx, FirstGitPreviewOperation{OperationID: operation}, "status")
}

func (c *Client) ContinueFirstGitPreview(ctx context.Context, operation string) (FirstGitPreview, error) {
	return c.firstGitPreviewStatus(ctx, FirstGitPreviewOperation{OperationID: operation}, "verify")
}

// ProbeFirstGitPreview requests a new GET even when saved evidence is available.
func (c *Client) ProbeFirstGitPreview(ctx context.Context, operation string) (FirstGitPreview, error) {
	return c.firstGitPreviewStatus(ctx, FirstGitPreviewOperation{OperationID: operation, FreshProbe: true}, "verify")
}

// InspectFirstGitProduction reads staging or activation without probing a route.
func (c *Client) InspectFirstGitProduction(ctx context.Context, operation string, activation bool) (FirstGitPreview, error) {
	return c.firstGitPreviewStatus(ctx, FirstGitPreviewOperation{OperationID: operation, StageProduction: !activation, ActivateProduction: activation}, "status")
}

// EnableFirstGitPreviewAutomation enables preview-only GitHub updates for the reviewed PR.
func (c *Client) EnableFirstGitPreviewAutomation(ctx context.Context, operation string) (FirstGitPreview, error) {
	return c.firstGitPreviewStatus(ctx, FirstGitPreviewOperation{OperationID: operation}, "enable-previews")
}

// EnableFirstGitRepositoryPreviews approves private previews for eligible PRs against the reviewed base branch.
func (c *Client) EnableFirstGitRepositoryPreviews(ctx context.Context, operation string) (FirstGitPreview, error) {
	return c.firstGitPreviewStatus(ctx, FirstGitPreviewOperation{OperationID: operation, RepositoryScope: true}, "enable-previews")
}

// StageFirstGitProduction applies a first production stage using the reviewed preview.
func (c *Client) StageFirstGitProduction(ctx context.Context, operation string) (FirstGitPreview, error) {
	return c.submitFirstGitBuild(ctx, FirstGitPreviewOperation{OperationID: operation, StageProduction: true})
}

// ContinueFirstGitProduction reviews or verifies the exact staged production release.
func (c *Client) ContinueFirstGitProduction(ctx context.Context, operation string) (FirstGitPreview, error) {
	return c.firstGitPreviewStatus(ctx, FirstGitPreviewOperation{OperationID: operation, StageProduction: true}, "verify")
}

// ContinueFirstGitProductionActivation reviews an activation or resumes its public check.
func (c *Client) ContinueFirstGitProductionActivation(ctx context.Context, operation string) (FirstGitPreview, error) {
	return c.firstGitPreviewStatus(ctx, FirstGitPreviewOperation{OperationID: operation, ActivateProduction: true}, "verify")
}

// ActivateFirstGitProduction publishes the reviewed deployment after explicit approval.
func (c *Client) ActivateFirstGitProduction(ctx context.Context, operation, review string) (FirstGitPreview, error) {
	return c.firstGitPreviewStatus(ctx, FirstGitPreviewOperation{OperationID: operation, ActivateProduction: true, ActivationReview: review}, "apply")
}

func (c *Client) firstGitPreviewStatus(ctx context.Context, req FirstGitPreviewOperation, action string) (FirstGitPreview, error) {
	var out FirstGitPreview
	return out, c.doWithoutIdempotencyKey(ctx, http.MethodPost, firstGitPreviewEndpoint+action, req, &out)
}
