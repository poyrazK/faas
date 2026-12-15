package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"
)

type ProductionReplayRequest struct {
	DeploymentID string          `json:"deployment_id"`
	Fixture      json.RawMessage `json:"fixture"`
}

type ProductionReplay struct {
	ID                   string     `json:"replay_id"`
	Kind                 string     `json:"kind"`
	App                  string     `json:"app"`
	PromotionAttemptID   string     `json:"promotion_attempt_id"`
	DeploymentID         string     `json:"deployment_id"`
	IsolatedDeploymentID string     `json:"isolated_deployment_id,omitempty"`
	ArtifactPin          string     `json:"artifact_pin"`
	Method               string     `json:"method"`
	Path                 string     `json:"path"`
	Status               string     `json:"status"`
	HTTPStatus           int        `json:"http_status,omitempty"`
	CheckedAt            *time.Time `json:"checked_at,omitempty"`
	Blocker              string     `json:"blocker,omitempty"`
}

func (c *Client) StartProductionReplay(ctx context.Context, app, attempt, id string, req ProductionReplayRequest) (ProductionReplay, error) {
	var out ProductionReplay
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPut, productionReplayPath(app, attempt, id), req, &out)
	return out, err
}

func (c *Client) GetProductionReplay(ctx context.Context, app, attempt, id string) (ProductionReplay, error) {
	var out ProductionReplay
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, productionReplayPath(app, attempt, id), nil, &out)
	return out, err
}

func productionReplayPath(app, attempt, id string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/deployment-promotions/" + url.PathEscape(attempt) + "/replays/" + url.PathEscape(id)
}
