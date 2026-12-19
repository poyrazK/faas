package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// PostgresAppRehearsalCheck evaluates the newest attempt and includes the
// last recorded passing receipt for the same environment lifetime.
type PostgresAppRehearsalCheck struct {
	App                string                `json:"app"`
	AppID              string                `json:"app_id"`
	Scope              string                `json:"scope"`
	ProjectID          string                `json:"project_id,omitempty"`
	EnvironmentID      string                `json:"environment_id,omitempty"`
	SourceDatabaseID   string                `json:"source_database_id"`
	Passed             bool                  `json:"passed"`
	Status             string                `json:"status"`
	Code               string                `json:"code"`
	Detail             string                `json:"detail"`
	NextAction         string                `json:"next_action"`
	EvaluatedAt        time.Time             `json:"evaluated_at"`
	MaxAgeSeconds      float64               `json:"max_age_seconds"`
	EvidenceRunID      string                `json:"evidence_run_id,omitempty"`
	EvidenceAgeSeconds *float64              `json:"evidence_age_seconds,omitempty"`
	LatestAttempt      *PostgresAppRehearsal `json:"latest_attempt,omitempty"`
	LastSuccess        *PostgresAppRehearsal `json:"last_success,omitempty"`
}

func (c *Client) GetPostgresAppRehearsalCheck(ctx context.Context, app, scope, databaseID string, maxAge time.Duration) (PostgresAppRehearsalCheck, error) {
	var out PostgresAppRehearsalCheck
	if scope == "" {
		scope = DefaultEnvScope
	}
	if !ValidAppSlug(app) || IsPreviewAppSlug(app) || !ValidDeploymentResponseCheckID(databaseID) || maxAge <= 0 ||
		(scope != DefaultEnvScope && !ValidProjectEnvironmentSlug(scope)) {
		return out, ErrValidation("select an app, its environment, a bound database and a positive max_age")
	}
	q := url.Values{"database_id": {databaseID}, "scope": {scope}, "max_age": {maxAge.String()}}
	if err := c.do(ctx, http.MethodGet, postgresAppRehearsalPath(app, "check")+"?"+q.Encode(), nil, &out); err != nil {
		return out, err
	}
	switch out.Status {
	case "passed", "missing", "pending", "failed", "stale", "unknown":
	default:
		return out, ErrValidation("the rehearsal check returned an invalid status")
	}
	if out.App != app || !ValidDeploymentResponseCheckID(out.AppID) || out.Scope != scope || out.SourceDatabaseID != databaseID ||
		!ValidPostgresAppRehearsalEnvironment(out.Scope, out.ProjectID, out.EnvironmentID) || out.MaxAgeSeconds != maxAge.Seconds() ||
		out.EvaluatedAt.IsZero() || out.Code == "" || out.Detail == "" || out.NextAction == "" || out.Passed != (out.Status == "passed") {
		return out, ErrValidation("the rehearsal check did not match the selected target and age limit")
	}
	for _, run := range []*PostgresAppRehearsal{out.LatestAttempt, out.LastSuccess} {
		if run == nil {
			continue
		}
		runScope := run.Scope
		if runScope == "" {
			runScope = DefaultEnvScope
		}
		if !ValidPostgresAppRehearsalID(run.ID) || run.App != app || run.SourceDatabaseID != databaseID || runScope != scope ||
			run.ProjectID != out.ProjectID || run.EnvironmentID != out.EnvironmentID {
			return out, ErrValidation("the rehearsal check included a receipt for a different target")
		}
	}
	if out.LastSuccess != nil && (!out.LastSuccess.HTTPCheckPassed() || out.LastSuccess.Cleanup != "complete" || out.LastSuccess.FinishedAt == nil) {
		return out, ErrValidation("the last successful rehearsal lacks a completed passing receipt")
	}
	if out.Passed {
		run := out.LatestAttempt
		if run == nil || !run.HTTPCheckPassed() || run.Cleanup != "complete" || run.FinishedAt == nil ||
			run.FinishedAt.IsZero() || run.FinishedAt.After(out.EvaluatedAt) || out.EvaluatedAt.Sub(*run.FinishedAt) > maxAge ||
			(scope != DefaultEnvScope && run.SourceStatus != "current") ||
			out.EvidenceRunID != run.ID || out.EvidenceAgeSeconds == nil || *out.EvidenceAgeSeconds != out.EvaluatedAt.Sub(*run.FinishedAt).Seconds() {
			return out, ErrValidation("the rehearsal check passed without a current, fresh and cleaned up receipt")
		}
	} else if out.EvidenceRunID != "" {
		return out, ErrValidation("the rehearsal check returned qualifying evidence for a nonpassing verdict")
	}
	return out, nil
}
