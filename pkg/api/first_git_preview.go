package api

import (
	"context"
	"net/http"
	"time"
)

// FirstGitPreviewPlanRequest describes a private preview of a connected GitHub source.
type FirstGitPreviewPlanRequest struct {
	PullRequest   string `json:"pull_request,omitempty" jsonschema:"GitHub pull request URL from an already connected repository; provide either pull_request or repository_url"`
	RepositoryURL string `json:"repository_url,omitempty" jsonschema:"Connected GitHub repository URL for a preview of its default branch without a pull request"`
	SourceRoot    string `json:"source_root,omitempty" jsonschema:"Repository-relative FastAPI root; defaults to the repository root"`
	CheckPath     string `json:"check_path,omitempty" jsonschema:"Application GET route to verify; defaults to inferred health route or /"`
}

type FirstGitPreviewOperation struct {
	OperationID string `json:"operation_id" jsonschema:"Operation ID returned by the first preview plan"`
	// RepositoryScope is accepted by the enable-previews action only.
	RepositoryScope    bool   `json:"repository_scope,omitempty"`
	StageProduction    bool   `json:"stage_production,omitempty"`
	ActivateProduction bool   `json:"activate_production,omitempty"`
	ActivationReview   string `json:"activation_review,omitempty"`
}

// FirstGitPreview is the shared review and recovery receipt. OperationID binds
// the reviewed inputs; it does not grant access to the account or preview.
type FirstGitPreview struct {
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
	AutomaticPreviews  bool                           `json:"automatic_previews,omitempty"`
	RepositoryPreviews bool                           `json:"repository_previews,omitempty"`
	Verified           bool                           `json:"verified"`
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

// ApplyFirstGitPreview submits the reviewed immutable source, then observes
// the durable deployment receipt. Use ContinueFirstGitPreview to verify it.
func (c *Client) ApplyFirstGitPreview(ctx context.Context, operation string) (FirstGitPreview, error) {
	req := FirstGitPreviewOperation{OperationID: operation}
	// Apply returns the configuration handoff while blocked, or the native
	// deployment acceptance. Inspect an accepted deployment via its receipt.
	var out FirstGitPreview
	if err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, firstGitPreviewEndpoint+"apply", req, &out); err != nil {
		return FirstGitPreview{}, err
	}
	if out.Status == "configuration_required" && out.OperationID == operation {
		return out, nil
	}
	return c.GetFirstGitPreviewStatus(ctx, operation)
}

// GetFirstGitPreviewStatus observes the operation without waking the preview.
func (c *Client) GetFirstGitPreviewStatus(ctx context.Context, operation string) (FirstGitPreview, error) {
	return c.firstGitPreviewStatus(ctx, FirstGitPreviewOperation{OperationID: operation}, "status")
}

func (c *Client) ContinueFirstGitPreview(ctx context.Context, operation string) (FirstGitPreview, error) {
	return c.firstGitPreviewStatus(ctx, FirstGitPreviewOperation{OperationID: operation}, "verify")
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
	req := FirstGitPreviewOperation{OperationID: operation, StageProduction: true}
	out, err := c.firstGitPreviewStatus(ctx, req, "apply")
	if err != nil || out.Production != nil {
		return out, err
	}
	return c.firstGitPreviewStatus(ctx, req, "status")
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
