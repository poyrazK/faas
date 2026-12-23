package api

import (
	"context"
	"net/http"
	"time"
)

// Unfinished deploy work (ADR-20261219224215). The API names the next step
// as an action, never as a CLI command or MCP tool: each client maps it.
const (
	UnfinishedKindFirstGitPreview = "first_git_preview"
	UnfinishedKindRelease         = "release"
	// Amendment 1: flows that wait on a person, a schedule or another
	// environment.
	UnfinishedKindReleaseApproval      = "release_approval"
	UnfinishedKindEnvironmentPromotion = "environment_promotion"
	UnfinishedKindAgentApproval        = "agent_approval"
	UnfinishedKindScheduledRelease     = "scheduled_release"

	UnfinishedActionReview             = "review"
	UnfinishedActionApply              = "apply"
	UnfinishedActionVerify             = "verify"
	UnfinishedActionStageProduction    = "stage_production"
	UnfinishedActionActivateProduction = "activate_production"
	UnfinishedActionPromote            = "promote"
	UnfinishedActionWait               = "wait"
	UnfinishedActionInspect            = "inspect"
	// UnfinishedActionApprove is a decision the caller may give, always by
	// a person on the page in Next.URL.
	UnfinishedActionApprove = "approve"

	// UnfinishedLimit caps the items one read returns.
	UnfinishedLimit = 50
)

// UnfinishedWork lists deploy flows a person or agent left in progress.
type UnfinishedWork struct {
	Items     []UnfinishedItem `json:"items"`
	Truncated bool             `json:"truncated,omitempty"`
}

// UnfinishedItem is one flow in progress and the step that continues it.
type UnfinishedItem struct {
	Kind        string `json:"kind"`
	OperationID string `json:"operation_id,omitempty"`
	// ID names the approval request, schedule or promotion of the kinds
	// added in amendment 1.
	ID           string         `json:"id,omitempty"`
	Project      string         `json:"project,omitempty"`
	Environment  string         `json:"environment,omitempty"`
	DeploymentID string         `json:"deployment_id,omitempty"`
	App          string         `json:"app,omitempty"`
	Status       string         `json:"status"`
	UpdatedAt    time.Time      `json:"updated_at"`
	Summary      string         `json:"summary"`
	Next         UnfinishedNext `json:"next"`
}

// UnfinishedNext is the step that continues an item. Arguments carry the
// flags the step needs (for a first Git preview, the continue flags).
type UnfinishedNext struct {
	Action string `json:"action"`
	Label  string `json:"label,omitempty"`
	// URL is the page where a person takes the step, such as an approval.
	URL              string          `json:"url,omitempty"`
	Arguments        map[string]bool `json:"arguments,omitempty"`
	RequiresApproval bool            `json:"requires_approval,omitempty"`
	ExpiresAt        *time.Time      `json:"expires_at,omitempty"`
}

// ListUnfinished reads the caller's unfinished deploy work. It never wakes an
// app or starts a build.
func (c *Client) ListUnfinished(ctx context.Context) (UnfinishedWork, error) {
	var out UnfinishedWork
	err := c.do(ctx, http.MethodGet, "/v1/unfinished", nil, &out)
	return out, err
}
