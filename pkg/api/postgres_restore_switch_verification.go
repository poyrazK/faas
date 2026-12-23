package api

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
)

const (
	RestoreSwitchVerificationPassed      = "passed"
	RestoreSwitchVerificationFailed      = "failed"
	RestoreSwitchVerificationPending     = "pending"
	RestoreSwitchVerificationStale       = "stale"
	RestoreSwitchVerificationUnavailable = "unavailable"
)

// PostgresRestoreSwitchVerification reports switch progress and the live probe
// outcome independently.
type PostgresRestoreSwitchVerification struct {
	SwitchID         string                     `json:"switch_id"`
	SwitchPhase      string                     `json:"switch_phase"`
	App              string                     `json:"app"`
	AppID            string                     `json:"app_id"`
	Scope            string                     `json:"scope"`
	DeploymentID     string                     `json:"deployment_id"`
	TargetDatabaseID string                     `json:"target_database_id,omitempty"`
	RehearsalRunID   string                     `json:"rehearsal_run_id,omitempty"`
	AttemptID        string                     `json:"attempt_id,omitempty"`
	AttemptedAt      *time.Time                 `json:"attempted_at,omitempty"`
	Verification     PostgresRestoreSwitchProbe `json:"verification"`
}

// PostgresRestoreSwitchStatus pairs the current cutover with previously
// recorded application verification receipts.
type PostgresRestoreSwitchStatus struct {
	App           string                             `json:"app"`
	Switch        DatabaseSwitch                     `json:"switch"`
	LatestAttempt *PostgresRestoreSwitchVerification `json:"latest_attempt,omitempty"`
	LastPass      *PostgresRestoreSwitchVerification `json:"last_pass,omitempty"`
	Check         *PostgresRestoreSwitchCheck        `json:"check,omitempty"`
}

// PostgresRestoreSwitchProbe describes the authorized GET and digest verdict.
type PostgresRestoreSwitchProbe struct {
	Status            string     `json:"status"`
	Code              string     `json:"code"`
	Detail            string     `json:"detail"`
	NextAction        string     `json:"next_action,omitempty"`
	EnvironmentKey    string     `json:"environment_key,omitempty"`
	CheckedAt         *time.Time `json:"checked_at,omitempty"`
	HTTPStatus        int        `json:"http_status,omitempty"`
	ContentCheck      string     `json:"content_check,omitempty"`
	TargetFingerprint string     `json:"target_fingerprint,omitempty"`
}

// VerifyPostgresRestoreSwitch runs the saved probe after a rehearsal-backed
// switch completes.
func (c *Client) VerifyPostgresRestoreSwitch(ctx context.Context, app, switchID string) (PostgresRestoreSwitchVerification, error) {
	var out PostgresRestoreSwitchVerification
	path, selected, err := postgresRestoreSwitchVerificationPath(app, switchID)
	if err != nil {
		return out, err
	}
	// Verification can execute app code. A lost reply is recovered by reading
	// the saved receipt, so prevent transport replay and redirect resubmission.
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if err := c.doWithClientAndHeadersAndIdempotencyKeyPolicy(ctx, &client, http.MethodPost, path, nil, &out, "", nil, false); err != nil {
		return out, err
	}
	if out.App != app {
		return PostgresRestoreSwitchVerification{}, ErrValidation("the verification receipt did not identify the selected switch")
	}
	if err := validatePostgresRestoreSwitchVerification(out, selected); err != nil {
		return PostgresRestoreSwitchVerification{}, err
	}
	return out, nil
}

// GetPostgresRestoreSwitchStatus reads the switch and its recorded verification
// receipts from the control plane.
func (c *Client) GetPostgresRestoreSwitchStatus(ctx context.Context, app, switchID string) (PostgresRestoreSwitchStatus, error) {
	return c.getPostgresRestoreSwitchStatus(ctx, app, switchID, 0, false)
}

// CheckPostgresRestoreSwitch reads a server-evaluated gate for recorded evidence.
func (c *Client) CheckPostgresRestoreSwitch(ctx context.Context, app, switchID string, maxAge time.Duration) (PostgresRestoreSwitchStatus, error) {
	if maxAge <= 0 {
		return PostgresRestoreSwitchStatus{}, ErrValidation("a positive max_age is required")
	}
	return c.getPostgresRestoreSwitchStatus(ctx, app, switchID, maxAge, false)
}

// CheckCurrentPostgresRestoreSwitch also requires the verified release and
// restored database binding to match current control-plane metadata.
func (c *Client) CheckCurrentPostgresRestoreSwitch(ctx context.Context, app, switchID string, maxAge time.Duration) (PostgresRestoreSwitchStatus, error) {
	if maxAge <= 0 {
		return PostgresRestoreSwitchStatus{}, ErrValidation("a positive max_age is required")
	}
	return c.getPostgresRestoreSwitchStatus(ctx, app, switchID, maxAge, true)
}

func (c *Client) getPostgresRestoreSwitchStatus(ctx context.Context, app, switchID string, maxAge time.Duration, requireCurrent bool) (PostgresRestoreSwitchStatus, error) {
	var out PostgresRestoreSwitchStatus
	path, selected, err := postgresRestoreSwitchVerificationPath(app, switchID)
	if err != nil {
		return out, err
	}
	if maxAge > 0 {
		q := url.Values{"max_age": {maxAge.String()}}
		if requireCurrent {
			q.Set("require_current", "true")
		}
		path += "?" + q.Encode()
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return out, err
	}
	observed, err := uuid.Parse(out.Switch.ID)
	if err != nil || observed != selected || out.App != app || !ValidDeploymentResponseCheckID(out.Switch.AppID) ||
		out.Switch.Scope == "" || out.Switch.Phase == "" {
		return PostgresRestoreSwitchStatus{}, ErrValidation("the status did not identify the selected switch")
	}
	for _, attempt := range []*PostgresRestoreSwitchVerification{out.LatestAttempt, out.LastPass} {
		if attempt == nil {
			continue
		}
		// An app can be renamed after a receipt is recorded. Match history
		// to the immutable switch and app IDs.
		if err := validatePostgresRestoreSwitchVerification(*attempt, selected); err != nil {
			return PostgresRestoreSwitchStatus{}, err
		}
		if attempt.AttemptID == "" || attempt.AppID != out.Switch.AppID || attempt.Scope != out.Switch.Scope {
			return PostgresRestoreSwitchStatus{}, ErrValidation("a recorded verification attempt did not match the switch")
		}
	}
	if out.LastPass != nil && (out.LatestAttempt == nil ||
		out.LastPass.Verification.Status != RestoreSwitchVerificationPassed ||
		out.LastPass.AttemptedAt.After(*out.LatestAttempt.AttemptedAt)) {
		return PostgresRestoreSwitchStatus{}, ErrValidation("the last passing verification did not match the switch history")
	}
	if maxAge > 0 {
		if err := out.validateVerificationCheck(maxAge, requireCurrent); err != nil {
			return PostgresRestoreSwitchStatus{}, err
		}
	}
	return out, nil
}

func postgresRestoreSwitchVerificationPath(app, switchID string) (string, uuid.UUID, error) {
	if !ValidDeploymentResponseCheckID(switchID) || !ValidAppSlug(app) || IsPreviewAppSlug(app) {
		return "", uuid.Nil, ErrValidation("select an app slug and restore switch UUID")
	}
	selected, _ := uuid.Parse(switchID)
	return "/v1/apps/" + url.PathEscape(app) + "/database-switches/" + selected.String() + "/restore/verification", selected, nil
}

func validatePostgresRestoreSwitchVerification(out PostgresRestoreSwitchVerification, selected uuid.UUID) error {
	observed, err := uuid.Parse(out.SwitchID)
	if err != nil || observed != selected || !ValidAppSlug(out.App) || !ValidDeploymentResponseCheckID(out.AppID) ||
		out.SwitchPhase == "" || out.Scope == "" || out.Verification.Code == "" || out.Verification.Detail == "" {
		return ErrValidation("the verification receipt did not identify the selected switch")
	}
	if (out.AttemptID != "" || out.AttemptedAt != nil) &&
		(!ValidDeploymentResponseCheckID(out.AttemptID) || out.AttemptedAt == nil || out.AttemptedAt.IsZero()) {
		return ErrValidation("the verification receipt did not identify its recorded attempt")
	}
	switch out.Verification.Status {
	case RestoreSwitchVerificationPassed:
		probe := out.Verification
		if out.SwitchPhase != "completed" || !ValidDeploymentResponseCheckID(out.TargetDatabaseID) ||
			!ValidPostgresAppRehearsalID(out.RehearsalRunID) || !ValidDeploymentResponseCheckID(out.DeploymentID) ||
			probe.CheckedAt == nil || probe.CheckedAt.IsZero() || probe.EnvironmentKey == "" ||
			probe.HTTPStatus < 200 || probe.HTTPStatus >= 300 || probe.ContentCheck != "passed" {
			return ErrValidation("the verification receipt did not contain a successful probe")
		}
	case RestoreSwitchVerificationFailed, RestoreSwitchVerificationPending, RestoreSwitchVerificationStale, RestoreSwitchVerificationUnavailable:
		if out.Verification.NextAction == "" {
			return ErrValidation("the verification receipt did not contain a follow-up action")
		}
	default:
		return ErrValidation("unknown restore switch verification status")
	}
	return nil
}
