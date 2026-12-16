package api

import (
	"context"
	"net/http"
	"net/url"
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
	Targets                 []AppRollbackTarget `json:"targets"`
}

func (c *Client) AppRollbackTargets(ctx context.Context, slug string) (AppRollbackTargets, error) {
	var out AppRollbackTargets
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/rollbacks/targets", nil, &out)
	return out, err
}

func (c *Client) ProtectAppRollback(ctx context.Context, slug string, req AppRollbackProtectionRequest) (AppRollbackProtection, error) {
	var out AppRollbackProtection
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/rollbacks/protect", req, &out)
	return out, err
}
