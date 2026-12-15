package api

import (
	"context"
	"net/http"
	"time"
)

const (
	PreviewBrowserRetryPlanned  = "planned"
	PreviewBrowserRetryUnknown  = "outcome_unknown"
	PreviewBrowserRetryAccepted = "accepted"
	PreviewBrowserRetryObserved = "attempt_observed"
	PreviewBrowserRetryRejected = "rejected"
)

// PreviewBrowserRetry is an expiring review and, once applied, a durable
// receipt for a single Actions job rerun.
type PreviewBrowserRetry struct {
	ID          string                   `json:"plan_id"`
	Preview     string                   `json:"preview"`
	ParentApp   string                   `json:"parent_app"`
	Repository  string                   `json:"repository"`
	Workflow    string                   `json:"workflow"`
	CommitSHA   string                   `json:"commit_sha"`
	Job         PreviewBrowserJob        `json:"job"`
	Workloads   []PreviewBrowserWorkload `json:"workloads"`
	Status      string                   `json:"status"`
	ExpiresAt   time.Time                `json:"expires_at"`
	NextAttempt int64                    `json:"next_attempt"`
	AttemptURL  string                   `json:"attempt_url,omitempty"`
}

type PreviewBrowserRetryRequest struct {
	ParentApp string `json:"parent_app,omitempty"`
}

func (c *Client) PlanPreviewBrowserRetry(ctx context.Context, slug, parent string) (PreviewBrowserRetry, error) {
	var out PreviewBrowserRetry
	err := c.do(ctx, http.MethodPost, "/v1/preview/"+slug+"/browser-retries",
		PreviewBrowserRetryRequest{ParentApp: parent}, &out)
	return out, err
}

func (c *Client) ApplyPreviewBrowserRetry(ctx context.Context, slug, id, parent string) (PreviewBrowserRetry, error) {
	var out PreviewBrowserRetry
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, "/v1/preview/"+slug+"/browser-retries/"+id+"/apply",
		PreviewBrowserRetryRequest{ParentApp: parent}, &out)
	return out, err
}

func (c *Client) GetPreviewBrowserRetry(ctx context.Context, slug, id string) (PreviewBrowserRetry, error) {
	var out PreviewBrowserRetry
	err := c.do(ctx, http.MethodGet, "/v1/preview/"+slug+"/browser-retries/"+id, nil, &out)
	return out, err
}
