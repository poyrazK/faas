package api

import (
	"context"
	"net/http"
	"time"
)

// FirstGitTrackingRequest resumes the owner-approved production branch binding,
// or follows a push through that binding to the canonical production route.
type FirstGitTrackingRequest struct {
	OperationID  string `json:"operation_id"`
	ReviewToken  string `json:"review_token,omitempty"`
	CommitSHA    string `json:"commit_sha,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
}

type FirstGitProductionTracking struct {
	Status                 string                        `json:"status"`
	App                    string                        `json:"app"`
	Repository             string                        `json:"repository"`
	Branch                 string                        `json:"branch"`
	HeadSHA                string                        `json:"head_sha"`
	ServingCommitSHA       string                        `json:"serving_commit_sha"`
	ActivationDeploymentID string                        `json:"activation_deployment_id"`
	ProductionURL          string                        `json:"production_url"`
	ReviewToken            string                        `json:"review_token,omitempty"`
	ReviewExpiresAt        *time.Time                    `json:"review_expires_at,omitempty"`
	BindingID              string                        `json:"binding_id,omitempty"`
	EnabledAt              *time.Time                    `json:"enabled_at,omitempty"`
	Release                *GitHubPushRelease            `json:"release,omitempty"`
	PublicProof            *PromotionServingVerification `json:"public_proof,omitempty"`
}

func (c *Client) FirstGitProductionTracking(ctx context.Context, req FirstGitTrackingRequest) (FirstGitProductionTracking, error) {
	var out FirstGitProductionTracking
	return out, c.doWithoutIdempotencyKey(ctx, http.MethodPost, firstGitPreviewEndpoint+"production-tracking", req, &out)
}
