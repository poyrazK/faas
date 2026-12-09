package api

import (
	"context"
	"net/http"
	"time"
)

const (
	DeploymentRebuildCacheReuse  = "reuse"
	DeploymentRebuildCacheBypass = "bypass"
	BuildCacheBypassed           = "bypassed"
)

type DeploymentRebuildRequest struct {
	CacheMode string `json:"cache_mode"`
}

type DeploymentRebuildSource struct {
	OriginalDeploymentID string `json:"original_deployment_id"`
	CacheMode            string `json:"cache_mode"`
}

type DeploymentRebuild struct {
	DeploymentRebuildSource
	ID               string    `json:"id"`
	App              string    `json:"app"`
	Repository       string    `json:"repository"`
	CommitSHA        string    `json:"commit_sha"`
	SourceRoot       string    `json:"source_root"`
	ProbePath        string    `json:"probe_path"`
	PredecessorID    string    `json:"predecessor_deployment_id"`
	PolicyRevision   int64     `json:"policy_revision"`
	RequiredChecks   []string  `json:"required_checks"`
	BrowserCheckSpec string    `json:"browser_check_spec,omitempty"`
	TrafficPercent   int       `json:"traffic_percent"`
	ExpiresAt        time.Time `json:"expires_at"`
	Status           string    `json:"status"`
	DeploymentID     string    `json:"deployment_id,omitempty"`
	BuildID          string    `json:"build_id,omitempty"`
	BuildStatus      string    `json:"build_status,omitempty"`
	BuildCacheStatus string    `json:"build_cache_status,omitempty"`
	DeploymentStatus string    `json:"deployment_status,omitempty"`
}

func ValidDeploymentRebuildCache(mode string) bool {
	return mode == DeploymentRebuildCacheReuse || mode == DeploymentRebuildCacheBypass
}

func (c *Client) PlanDeploymentRebuild(ctx context.Context, deploymentID, cacheMode string) (DeploymentRebuild, error) {
	var out DeploymentRebuild
	err := c.do(ctx, http.MethodPost, deploymentRebuildPath(deploymentID), DeploymentRebuildRequest{CacheMode: cacheMode}, &out)
	return out, err
}

func (c *Client) ApplyDeploymentRebuild(ctx context.Context, deploymentID, rebuildID string) (DeploymentRebuild, error) {
	var out DeploymentRebuild
	err := c.do(ctx, http.MethodPost, deploymentRebuildPath(deploymentID)+"/"+rebuildID+"/apply", struct{}{}, &out)
	return out, err
}

func (c *Client) GetDeploymentRebuild(ctx context.Context, deploymentID, rebuildID string) (DeploymentRebuild, error) {
	var out DeploymentRebuild
	err := c.do(ctx, http.MethodGet, deploymentRebuildPath(deploymentID)+"/"+rebuildID, nil, &out)
	return out, err
}

func deploymentRebuildPath(deploymentID string) string {
	return "/v1/deployments/" + deploymentID + "/rebuilds"
}
