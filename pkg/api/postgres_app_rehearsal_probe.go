package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

// PostgresAppRehearsalProbe is the reusable HTTP expectation of a completed
// passing rehearsal. It carries the original scope for identity checks.
type PostgresAppRehearsalProbe struct {
	RunID            string `json:"run_id"`
	App              string `json:"app"`
	AppID            string `json:"app_id"`
	Scope            string `json:"scope"`
	ProjectID        string `json:"project_id,omitempty"`
	EnvironmentID    string `json:"environment_id,omitempty"`
	SourceDatabaseID string `json:"source_database_id"`
	ProbePath        string `json:"probe_path"`
	ExpectedSHA256   string `json:"expected_body_sha256"`
}

func ValidPostgresAppRehearsalProbe(path, digest string) bool {
	return ValidRestoreIdentityDigest(digest) && ValidStagedProductionVerificationPath(path) &&
		ValidDeploymentResponseCheckPath(path) && !strings.Contains(path, "%")
}

// GetPostgresAppRehearsalProbe reads the reusable expectation for the
// selected app, database and exact environment lifetime.
func (c *Client) GetPostgresAppRehearsalProbe(ctx context.Context, app, runID, databaseID string, review AppReleaseReview) (PostgresAppRehearsalProbe, error) {
	var out PostgresAppRehearsalProbe
	scope := review.Scope
	if scope == "" {
		scope = DefaultEnvScope
	}
	if !ValidAppSlug(app) || IsPreviewAppSlug(app) || !ValidPostgresAppRehearsalID(runID) ||
		!ValidDeploymentResponseCheckID(databaseID) || !ValidDeploymentResponseCheckID(review.AppID) ||
		!ValidPostgresAppRehearsalEnvironment(scope, review.ProjectID, review.EnvironmentID) {
		return out, ErrValidation("select a rehearsal and its app, database and environment")
	}
	q := url.Values{"database_id": {databaseID}, "scope": {scope}}
	if scope != DefaultEnvScope {
		q.Set("project_id", review.ProjectID)
		q.Set("environment_id", review.EnvironmentID)
	}
	if err := c.do(ctx, http.MethodGet, postgresAppRehearsalPath(app, runID)+"/probe?"+q.Encode(), nil, &out); err != nil {
		return PostgresAppRehearsalProbe{}, err
	}
	if out.RunID != runID || out.App != app || out.AppID != review.AppID || out.Scope != scope ||
		out.ProjectID != review.ProjectID || out.EnvironmentID != review.EnvironmentID ||
		out.SourceDatabaseID != databaseID || !ValidPostgresAppRehearsalProbe(out.ProbePath, out.ExpectedSHA256) {
		return PostgresAppRehearsalProbe{}, ErrValidation("the reusable probe did not match the selected rehearsal and target")
	}
	return out, nil
}
