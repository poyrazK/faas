package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const AppRollbackProtectionMaxSeconds = ProjectRollbackProtectionMaxSeconds

type AppRollbackProtectionRequest struct {
	TargetDeploymentID string `json:"target_deployment_id"`
	TTLSeconds         int    `json:"ttl_seconds"`
}

type AppRollbackProtection struct {
	UndoUntil      *time.Time `json:"undo_until,omitempty"`
	DeploymentID   string     `json:"deployment_id"`
	ManualUntil    *time.Time `json:"manual_until,omitempty"`
	AutomaticUntil *time.Time `json:"automatic_until,omitempty"`
	LayerBytes     int64      `json:"layer_bytes"`
}

type AppRollbackTarget struct {
	AppRollbackProtection
	Revision    int                   `json:"revision"`
	Health      string                `json:"health"`
	ObservedAt  *time.Time            `json:"observed_at,omitempty"`
	Source      string                `json:"source,omitempty"`
	Ready       bool                  `json:"ready"`
	BlockerCode string                `json:"blocker_code,omitempty"`
	Blocker     string                `json:"blocker,omitempty"`
	Warnings    []BindingCheckFinding `json:"warnings,omitempty"`
}

type AppRollbackTargets struct {
	AppID                   string              `json:"app_id"`
	CurrentDeploymentID     string              `json:"current_deployment_id"`
	CurrentRevision         int                 `json:"current_revision"`
	LastHealthyDeploymentID string              `json:"last_healthy_deployment_id,omitempty"`
	NextBeforeRevision      int                 `json:"next_before_revision,omitempty"`
	NextCursor              string              `json:"next_cursor,omitempty"`
	Targets                 []AppRollbackTarget `json:"targets"`
}

func (c *Client) AppRollbackTargets(ctx context.Context, slug string) (AppRollbackTargets, error) {
	return c.AppRollbackTargetsPage(ctx, slug, 0)
}

// AppRollbackTargetsPage returns a page before the supplied revision. Zero
// selects the first page, including the most recently verified target.
func (c *Client) AppRollbackTargetsPage(ctx context.Context, slug string, beforeRevision int) (AppRollbackTargets, error) {
	query := url.Values{}
	if beforeRevision != 0 {
		query.Set("before_revision", strconv.Itoa(beforeRevision))
	}
	return c.listAppRollbackTargets(ctx, slug, query)
}

// AppRollbackTargetsAfter follows the previous page's pin-stable cursor.
func (c *Client) AppRollbackTargetsAfter(ctx context.Context, slug, cursor string) (AppRollbackTargets, error) {
	query := url.Values{}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	return c.listAppRollbackTargets(ctx, slug, query)
}

func (c *Client) listAppRollbackTargets(ctx context.Context, slug string, query url.Values) (AppRollbackTargets, error) {
	path := "/v1/apps/" + url.PathEscape(slug) + "/rollbacks/targets"
	if len(query) != 0 {
		path += "?" + query.Encode()
	}
	var out AppRollbackTargets
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) ProtectAppRollback(ctx context.Context, slug string, req AppRollbackProtectionRequest) (AppRollbackProtection, error) {
	var out AppRollbackProtection
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/rollbacks/protect", req, &out)
	return out, err
}
