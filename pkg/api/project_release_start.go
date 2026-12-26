package api

import (
	"context"
	"net/http"
	"time"
)

// CodeProjectReleaseStartNotEnabled refuses a first production release while
// project_release_start_enabled is off (ADR-20261223170000).
const CodeProjectReleaseStartNotEnabled = "project_release_start_not_enabled"

// CodeProjectReleaseStartBlocked refuses a start whose plan has blockers.
const CodeProjectReleaseStartBlocked = "project_release_start_blocked"

// ProjectReleaseStartTimeout bounds a release start: it waits for the copies'
// cold boots inside the request.
const ProjectReleaseStartTimeout = 2 * time.Minute

// ProjectReleaseStartPlan previews a project's first production release set:
// the running deployment each app keeps, and the variables and secrets copied
// with it. It names keys, never values.
type ProjectReleaseStartPlan struct {
	ProjectSlug string `json:"project_slug"`
	Environment string `json:"environment"`
	// Ready is true when nothing in Blockers stops the start.
	Ready bool `json:"ready"`
	// PlanHash confirms this exact plan when starting.
	PlanHash   string                       `json:"plan_hash"`
	TTLSeconds int                          `json:"ttl_seconds"`
	Apps       []ProjectReleaseStartApp     `json:"apps"`
	Blockers   []ProjectReleaseStartBlocker `json:"blockers"`
}

type ProjectReleaseStartApp struct {
	App string `json:"app"`
	// DeploymentID serves production now; the release runs a copy of it.
	DeploymentID string   `json:"deployment_id,omitempty"`
	Variables    []string `json:"variables"`
	Secrets      []string `json:"secrets"`
	// PostgresBindings are the keys of the managed Postgres bindings that get a
	// production login on the same database.
	PostgresBindings []string `json:"postgres_bindings,omitempty"`
	// BucketBindings are the variable prefixes of the bucket bindings that get
	// a production key on the same bucket.
	BucketBindings []string `json:"bucket_bindings,omitempty"`
	// SecretSyncs are the sources of the secret syncs that write production
	// from the start on.
	SecretSyncs []string `json:"secret_syncs,omitempty"`
	// ReplacedVariables and ReplacedSecrets are production values that no
	// deployment reads today and that a start replaces when asked to.
	ReplacedVariables []string `json:"replaced_variables,omitempty"`
	ReplacedSecrets   []string `json:"replaced_secrets,omitempty"`
	// Checked is true when the copy must answer a request before the switch.
	// Workers and internal services are not checked.
	Checked bool `json:"checked"`
}

type ProjectReleaseStartBlocker struct {
	Code    string `json:"code"`
	App     string `json:"app,omitempty"`
	Message string `json:"message"`
}

// StartProjectReleaseRequest confirms a plan.
type StartProjectReleaseRequest struct {
	PlanHash string `json:"plan_hash"`
	// ReplaceProductionValues replaces the values the plan lists as replaced.
	ReplaceProductionValues bool `json:"replace_production_values,omitempty"`
}

// StartProjectReleaseResponse is the project's first production release set.
type StartProjectReleaseResponse struct {
	Release ProjectReleaseSetResponse `json:"release"`
	Plan    ProjectReleaseStartPlan   `json:"plan"`
}

// PlanProjectReleaseStart previews a project's first production release set.
func (c *Client) PlanProjectReleaseStart(ctx context.Context, project string, replaceProductionValues bool) (ProjectReleaseStartPlan, error) {
	var out ProjectReleaseStartPlan
	path := projectReleaseSetsPath(project, "production") + "/start"
	if replaceProductionValues {
		path += "?replace_production_values=true"
	}
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// StartProjectRelease publishes the first production release set of a plan.
func (c *Client) StartProjectRelease(ctx context.Context, project string, req StartProjectReleaseRequest) (StartProjectReleaseResponse, error) {
	var out StartProjectReleaseResponse
	client, ctx := c.longOperation(ctx)
	return out, client.do(ctx, http.MethodPost, projectReleaseSetsPath(project, "production")+"/start", req, &out)
}

// longOperation returns a client and context for a request the server answers
// only when its work is done, past the default timeout. A timeout the caller
// chose still applies.
func (c *Client) longOperation(ctx context.Context) (*Client, context.Context) {
	if c.requestTimeoutExplicit {
		return c, ctx
	}
	client := *c
	client.http = c.operationHTTP(ProjectReleaseStartTimeout)
	return &client, context.WithValue(ctx, projectReleaseStartKey{}, true)
}

// projectReleaseStartKey marks a request that waits ProjectReleaseStartTimeout
// for its response headers.
type projectReleaseStartKey struct{}
