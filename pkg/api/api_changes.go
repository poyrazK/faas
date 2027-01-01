package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// API change check (ADR-20270101120000).

// States of a deploy's API change check, and what an app does about changes
// that break clients.
const (
	APIChangesClear        = "clear"
	APIChangesBreaking     = "breaking"
	APIChangesIncomplete   = "incomplete"
	APIChangesFirstRelease = "first_release"
	APIChangesNoBaseline   = "no_baseline"
	APIChangesNoDocument   = "no_document"
	APIChangesUnavailable  = "unavailable"
	APIChangesNotChecked   = "not_checked"

	APIChangePolicyWarn  = "warn"
	APIChangePolicyBlock = "block"

	// Whether the callers of a changed route are known.
	APICallersKnown       = "known"
	APICallersPlan        = "not_on_plan"
	APICallersUnavailable = "unavailable"
)

// ValidAPIChangePolicy reports an app's api_change_check setting; empty is
// "warn".
func ValidAPIChangePolicy(policy string) bool {
	return policy == "" || policy == APIChangePolicyWarn || policy == APIChangePolicyBlock
}

// EffectiveAPIChangePolicy names the default.
func EffectiveAPIChangePolicy(policy string) string {
	if policy == "" {
		return APIChangePolicyWarn
	}
	return policy
}

// APIChange is one change that breaks clients written for the release before.
type APIChange struct {
	// Kind is a stable name, such as operation_removed.
	Kind           string `json:"kind"`
	Method         string `json:"method,omitempty"`
	Path           string `json:"path,omitempty"`
	ResponseStatus string `json:"response_status,omitempty"`
	// Location is the place in the request or response.
	Location string `json:"location,omitempty"`
	Summary  string `json:"summary"`
	// Callers is absent when callers were not read.
	Callers *APIRouteCallers `json:"callers,omitempty"`
}

// APIRouteCallers is who called a changed route recently.
type APIRouteCallers struct {
	Requests int64 `json:"requests"`
	// AnonymousRequests came without a customer's key.
	AnonymousRequests int64       `json:"anonymous_requests"`
	LastCalledAt      *time.Time  `json:"last_called_at,omitempty"`
	Customers         []APICaller `json:"customers"`
	// Truncated means more customers called than are listed.
	Truncated bool `json:"truncated,omitempty"`
}

// APICaller is one customer of the app.
type APICaller struct {
	ConsumerID       string    `json:"consumer_id,omitempty"`
	PlatformTenantID string    `json:"platform_tenant_id,omitempty"`
	Name             string    `json:"name"`
	Requests         int64     `json:"requests"`
	LastCalledAt     time.Time `json:"last_called_at"`
}

// APIChanges is how a deploy's OpenAPI document differs from the serving
// release's.
type APIChanges struct {
	DeploymentID string `json:"deployment_id"`
	Status       string `json:"status"`
	// Policy is the app's setting when the deploy was made: warn or block.
	Policy string `json:"policy,omitempty"`
	// BaselineDeploymentID is the release that was serving; for a pull request
	// preview, the production release.
	BaselineDeploymentID string `json:"baseline_deployment_id,omitempty"`
	// Document is the path of the OpenAPI file in the source.
	Document string      `json:"document,omitempty"`
	Changes  []APIChange `json:"changes"`
	// Total counts every breaking change; Changes lists the first of them.
	Total int `json:"total"`
	// Unclassified counts differences the check could not judge.
	Unclassified int `json:"unclassified"`
	// Accepted means the deploy was told to go on with its changes.
	Accepted bool   `json:"accepted,omitempty"`
	Note     string `json:"note,omitempty"`
	// CallersStatus says whether callers could be read, and CallersSince from
	// when they are counted.
	CallersStatus string     `json:"callers_status,omitempty"`
	CallersSince  *time.Time `json:"callers_since,omitempty"`
	CheckedAt     *time.Time `json:"checked_at,omitempty"`
}

// APIChangesNote explains a status without changes.
func APIChangesNote(status string) string {
	switch status {
	case APIChangesIncomplete:
		return "no breaking change was found, but parts of the document could not be compared; review them yourself"
	case APIChangesFirstRelease:
		return "no release was serving, so no client can break"
	case APIChangesNoBaseline:
		return "the serving release has no OpenAPI document; the next deploy is compared with this one"
	case APIChangesNoDocument:
		return "the source has no openapi.json, openapi.yaml or openapi.yml"
	case APIChangesUnavailable:
		return "the OpenAPI document could not be read; it must be one OpenAPI 3.0 or 3.1 file that lists every path"
	case APIChangesNotChecked:
		return "only source deploys are checked"
	}
	return ""
}

// Operation is the changed operation, such as "GET /orders/{id}".
func (c APIChange) Operation() string { return strings.TrimSpace(c.Method + " " + c.Path) }

// GetAPIChanges reads how a deployment's API differs from the release that
// served before it, and who called what changed.
func (c *Client) GetAPIChanges(ctx context.Context, deploymentID string) (APIChanges, error) {
	var out APIChanges
	return out, c.do(ctx, http.MethodGet, "/v1/deployments/"+url.PathEscape(deploymentID)+"/api-changes", nil, &out)
}
