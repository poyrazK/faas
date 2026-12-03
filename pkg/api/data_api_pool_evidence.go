package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

const DataAPIPoolEvidenceSource = "data_api_runtime_report"

// DataAPIPoolEvidence is the matching pool size reported by the serving
// managed Data API replicas for one binding. It carries no guest identities,
// runtime values other than the connection count, or credentials.
type DataAPIPoolEvidence struct {
	Version          int        `json:"version"`
	AppID            string     `json:"app_id"`
	Scope            string     `json:"scope"`
	ProjectID        string     `json:"project_id,omitempty"`
	EnvironmentID    string     `json:"environment_id,omitempty"`
	DatabaseID       string     `json:"database_id"`
	BindingID        string     `json:"binding_id"`
	DeploymentID     string     `json:"deployment_id,omitempty"`
	Status           string     `json:"status"`
	Code             string     `json:"code"`
	Source           string     `json:"source"`
	PoolMax          int        `json:"pool_max,omitempty"`
	ObservedReplicas int64      `json:"observed_replicas,omitempty"`
	ObservedAt       *time.Time `json:"observed_at,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
}

func (c *Client) GetDataAPIPoolEvidence(ctx context.Context, app, scope, binding string) (DataAPIPoolEvidence, error) {
	var out DataAPIPoolEvidence
	path := "/v1/apps/" + url.PathEscape(app) + "/data-api/pool-evidence/" + url.PathEscape(binding)
	if scope != "" && scope != DefaultEnvScope {
		path += "?environment=" + url.QueryEscape(scope)
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}
