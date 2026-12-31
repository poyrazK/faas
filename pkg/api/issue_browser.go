// adr: 20261230093736
package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// IssueBrowserKeyPrefix starts a browser key. The key is public: it is built
// into the customer's pages and only reports errors from allowed origins.
const IssueBrowserKeyPrefix = "gib_"

// IssueSourceBrowser is the source kind of events a page reported.
const IssueSourceBrowser = "browser"

// IssueBrowserContext is what a browser occurrence says about its page view.
// All of it is claimed by the page, never verified.
type IssueBrowserContext struct {
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	// UserID is the opaque ID the app gave; it never counts as customer impact.
	UserID string `json:"user_id,omitempty"`
}

// IssueBrowserEvent is one error a page reports to POST /v1/issue-events/browser.
type IssueBrowserEvent struct {
	EventID       string    `json:"event_id"`
	OccurredAt    time.Time `json:"occurred_at"`
	ExceptionType string    `json:"exception_type"`
	Message       string    `json:"message"`
	StackTrace    string    `json:"stack_trace,omitempty"`
	// Page is the page's path; a query string or fragment is removed.
	Page string `json:"page,omitempty"`
	// DeploymentID names the deployment that built the page. Empty files the
	// event under the environment's live deployment.
	DeploymentID string                 `json:"deployment_id,omitempty"`
	UserID       string                 `json:"user_id,omitempty"`
	Tags         map[string]string      `json:"tags,omitempty"`
	Activity     []IssueBrowserActivity `json:"activity,omitempty"`
}

// IssueBrowserActivity is one page change or failed request before the error.
type IssueBrowserActivity struct {
	OccurredAt time.Time `json:"occurred_at"`
	Kind       string    `json:"kind"` // navigation | request
	Path       string    `json:"path"`
	Method     string    `json:"method,omitempty"`
	// Status is the response status; 0 means no response arrived.
	Status int `json:"status,omitempty"`
}

type IngestIssueBrowserEventsRequest struct {
	Events []IssueBrowserEvent `json:"events"`
}

// IssueBrowserEventsResponse is readable by anyone who opens the page, so it
// carries no issue ID, limit or usage.
type IssueBrowserEventsResponse struct {
	Accepted int                       `json:"accepted"`
	Dropped  IssueBrowserEventsDropped `json:"dropped"`
}

// IssueBrowserEventsDropped counts events that were not kept: malformed ones,
// ones from a browser extension or a script the browser hides, and ones over
// the app's limits.
type IssueBrowserEventsDropped struct {
	Invalid  int `json:"invalid"`
	Filtered int `json:"filtered"`
	Limit    int `json:"limit"`
}

type CreateIssueBrowserKeyRequest struct {
	Name           string   `json:"name"`
	Environment    string   `json:"environment,omitempty"`
	AllowedOrigins []string `json:"allowed_origins"`
}

type IssueBrowserKey struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Environment    string     `json:"environment"`
	Key            string     `json:"key"`
	AllowedOrigins []string   `json:"allowed_origins"`
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
}

type ListIssueBrowserKeysResponse struct {
	Items []IssueBrowserKey `json:"items"`
}

func (c *Client) CreateIssueBrowserKey(ctx context.Context, slug string, in CreateIssueBrowserKeyRequest) (IssueBrowserKey, error) {
	var out IssueBrowserKey
	err := c.do(ctx, http.MethodPost, issueAppPath(slug)+"/issue-browser-keys", in, &out)
	return out, err
}

func (c *Client) ListIssueBrowserKeys(ctx context.Context, slug string) ([]IssueBrowserKey, error) {
	var out ListIssueBrowserKeysResponse
	err := c.do(ctx, http.MethodGet, issueAppPath(slug)+"/issue-browser-keys", nil, &out)
	return out.Items, err
}

func (c *Client) RevokeIssueBrowserKey(ctx context.Context, slug, id string) error {
	return c.do(ctx, http.MethodDelete, issueAppPath(slug)+"/issue-browser-keys/"+url.PathEscape(id), nil, nil)
}
