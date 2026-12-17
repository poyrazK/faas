package api

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
)

// StartPostgresAppRehearsalRequest submits the identities from a reviewed
// plan. The platform rechecks them before it restores or boots anything.
type StartPostgresAppRehearsalRequest struct {
	Approved                 bool      `json:"approved"`
	Scope                    string    `json:"scope,omitempty"`
	ProjectID                string    `json:"project_id,omitempty"`
	EnvironmentID            string    `json:"environment_id,omitempty"`
	AppID                    string    `json:"app_id"`
	DeploymentID             string    `json:"deployment_id"`
	ConfigurationHash        string    `json:"configuration_hash"`
	RuntimeConfigFingerprint string    `json:"runtime_config_fingerprint,omitempty"`
	SourceDatabaseID         string    `json:"source_database_id"`
	SourceBindingID          string    `json:"source_binding_id"`
	EnvironmentKey           string    `json:"environment_key"`
	PointInTime              time.Time `json:"point_in_time"`
	ProbePath                string    `json:"probe_path"`
	ExpectedSHA256           string    `json:"expected_body_sha256"`
}

// PostgresAppRehearsalTarget holds only catalog identities and the restore point.
type PostgresAppRehearsalTarget struct {
	Scope, ProjectID, EnvironmentID                   string
	AppID, DeploymentID, ConfigurationHash            string
	SourceDatabaseID, SourceBindingID, EnvironmentKey string
	PointInTime                                       time.Time
}

func (r StartPostgresAppRehearsalRequest) Target() PostgresAppRehearsalTarget {
	return PostgresAppRehearsalTarget{
		Scope: r.Scope, ProjectID: r.ProjectID, EnvironmentID: r.EnvironmentID,
		AppID: r.AppID, DeploymentID: r.DeploymentID, ConfigurationHash: r.ConfigurationHash,
		SourceDatabaseID: r.SourceDatabaseID, SourceBindingID: r.SourceBindingID,
		EnvironmentKey: r.EnvironmentKey, PointInTime: r.PointInTime,
	}
}

func (r StartPostgresAppRehearsalRequest) Valid() bool {
	return r.Approved && r.Target().Valid() && ValidPostgresAppRehearsalProbe(r.ProbePath, r.ExpectedSHA256) &&
		(r.RuntimeConfigFingerprint == "" || ValidRestoreIdentityDigest(r.RuntimeConfigFingerprint))
}

func (t PostgresAppRehearsalTarget) Valid() bool {
	return ValidPostgresAppRehearsalEnvironment(t.Scope, t.ProjectID, t.EnvironmentID) &&
		ValidDeploymentResponseCheckID(t.AppID) && ValidDeploymentResponseCheckID(t.DeploymentID) &&
		ValidDeploymentResponseCheckID(t.SourceDatabaseID) && ValidDeploymentResponseCheckID(t.SourceBindingID) &&
		ValidRestoreIdentityDigest(t.ConfigurationHash) && !t.PointInTime.IsZero() && t.EnvironmentKey != ""
}

// ValidPostgresAppRehearsalEnvironment requires exact project and environment
// identities together for a named scope. Old default-scope plans omit them.
func ValidPostgresAppRehearsalEnvironment(scope, projectID, environmentID string) bool {
	if scope == "" || scope == DefaultEnvScope {
		return projectID == "" && environmentID == ""
	}
	return ValidProjectEnvironmentSlug(scope) && ValidDeploymentResponseCheckID(projectID) &&
		ValidDeploymentResponseCheckID(environmentID)
}

func (r StartPostgresAppRehearsalRequest) SourceScope() string {
	return r.Target().SourceScope()
}

func (r StartPostgresAppRehearsalRequest) MatchesSourceEnvironment(review AppReleaseReview) bool {
	return r.Target().MatchesSourceEnvironment(review)
}

func (t PostgresAppRehearsalTarget) SourceScope() string {
	if t.Scope == "" {
		return DefaultEnvScope
	}
	return t.Scope
}

func (t PostgresAppRehearsalTarget) MatchesSourceEnvironment(review AppReleaseReview) bool {
	return review.Scope == t.SourceScope() && review.ProjectID == t.ProjectID && review.EnvironmentID == t.EnvironmentID
}

const (
	PostgresRehearsalApprovalRequired = "requires_approval"
	PostgresRehearsalAdmissionBlocked = "blocked"
	PostgresRehearsalAdmissionUnknown = "unknown"
)

type PostgresAppRehearsalAppCapacity struct {
	Limit     int `json:"limit"`
	Used      int `json:"used"`
	Available int `json:"available"`
}

type PostgresAppRehearsalAdmission struct {
	Status                   string                           `json:"status"`
	Code                     string                           `json:"code"`
	Detail                   string                           `json:"detail"`
	NextAction               string                           `json:"next_action"`
	CheckedAt                time.Time                        `json:"checked_at"`
	RuntimeConfigFingerprint string                           `json:"runtime_config_fingerprint,omitempty"`
	AppCapacity              *PostgresAppRehearsalAppCapacity `json:"app_capacity,omitempty"`
}

func (c *Client) CheckPostgresAppRehearsalAdmission(ctx context.Context, app string, target PostgresAppRehearsalTarget) (PostgresAppRehearsalAdmission, error) {
	var out PostgresAppRehearsalAdmission
	if !ValidAppSlug(app) || IsPreviewAppSlug(app) || !target.Valid() {
		return out, ErrValidation("select the reviewed app, release, binding and restore point")
	}
	q := url.Values{
		"app_id": {target.AppID}, "deployment_id": {target.DeploymentID}, "configuration_hash": {target.ConfigurationHash},
		"source_database_id": {target.SourceDatabaseID}, "source_binding_id": {target.SourceBindingID},
		"environment_key": {target.EnvironmentKey}, "point_in_time": {target.PointInTime.Format(time.RFC3339Nano)},
	}
	if target.EnvironmentID != "" {
		q.Set("scope", target.Scope)
		q.Set("project_id", target.ProjectID)
		q.Set("environment_id", target.EnvironmentID)
	}
	if err := c.do(ctx, http.MethodGet, postgresAppRehearsalPath(app, "preflight")+"?"+q.Encode(), nil, &out); err != nil {
		return out, err
	}
	switch out.Status {
	case PostgresRehearsalApprovalRequired, PostgresRehearsalAdmissionBlocked, PostgresRehearsalAdmissionUnknown:
	default:
		return out, ErrValidation("invalid rehearsal admission status")
	}
	if out.Code == "" || out.Detail == "" || out.NextAction == "" || out.CheckedAt.IsZero() {
		return out, ErrValidation("incomplete rehearsal admission receipt")
	}
	if capacity := out.AppCapacity; capacity != nil {
		if capacity.Limit < 0 || capacity.Used < 0 || capacity.Available != max(0, capacity.Limit-capacity.Used) {
			return out, ErrValidation("invalid observed rehearsal app capacity")
		}
	} else if out.Status == PostgresRehearsalApprovalRequired {
		return out, ErrValidation("rehearsal admission receipt is missing observed app capacity")
	}
	if out.Status == PostgresRehearsalApprovalRequired && out.AppCapacity.Available == 0 {
		return out, ErrValidation("rehearsal admission did not observe an available app slot")
	}
	if out.Status == PostgresRehearsalApprovalRequired && !ValidRestoreIdentityDigest(out.RuntimeConfigFingerprint) {
		return out, ErrValidation("rehearsal admission did not confirm the serving runtime configuration")
	}
	return out, nil
}

type PostgresAppRehearsal struct {
	ID               string     `json:"id"`
	App              string     `json:"app"`
	Scope            string     `json:"scope,omitempty"`
	ProjectID        string     `json:"project_id,omitempty"`
	EnvironmentID    string     `json:"environment_id,omitempty"`
	SourceStatus     string     `json:"source_status,omitempty"`
	SourceCode       string     `json:"source_code,omitempty"`
	SourceDatabaseID string     `json:"source_database_id"`
	DeploymentID     string     `json:"deployment_id"`
	PointInTime      time.Time  `json:"point_in_time"`
	Status           string     `json:"status"`
	Phase            string     `json:"phase"`
	FailurePhase     string     `json:"failure_phase,omitempty"`
	NextAction       string     `json:"next_action,omitempty"`
	FailureCode      string     `json:"failure_code,omitempty"`
	HTTPStatus       int        `json:"http_status,omitempty"`
	BodyMatched      *bool      `json:"body_matched,omitempty"`
	Cleanup          string     `json:"cleanup"`
	CreatedAt        time.Time  `json:"created_at"`
	FinishedAt       *time.Time `json:"finished_at,omitempty"`
	ElapsedMS        *int64     `json:"elapsed_ms,omitempty"`
}

// ValidPostgresAppRehearsalID accepts the canonical UUID used to address a
// rehearsal across the CLI, API and reviewed switch.
func ValidPostgresAppRehearsalID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed != uuid.Nil && parsed.String() == id
}

func (r PostgresAppRehearsal) HTTPCheckPassed() bool {
	return r.Status == APISandboxRunPassed && r.HTTPStatus >= 200 && r.HTTPStatus < 300 && r.BodyMatched != nil && *r.BodyMatched
}

func postgresAppRehearsalPath(app, run string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/postgres/app-recovery-rehearsals/" + url.PathEscape(run)
}

func (c *Client) StartPostgresAppRehearsal(ctx context.Context, app, run string, request StartPostgresAppRehearsalRequest) (PostgresAppRehearsal, error) {
	var result PostgresAppRehearsal
	err := c.do(ctx, http.MethodPut, postgresAppRehearsalPath(app, run), request, &result)
	return result, err
}

func (c *Client) GetPostgresAppRehearsal(ctx context.Context, app, run string) (PostgresAppRehearsal, error) {
	var result PostgresAppRehearsal
	err := c.do(ctx, http.MethodGet, postgresAppRehearsalPath(app, run), nil, &result)
	return result, err
}
