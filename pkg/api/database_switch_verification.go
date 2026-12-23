package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// DatabaseSwitchHealthPolicy is fixed when the rollback is accepted. Retries
// must meet the same criteria as the original verification.
type DatabaseSwitchHealthPolicy struct {
	TimeoutSeconds       int `json:"timeout_seconds"`
	StabilizeSeconds     int `json:"stabilize_seconds"`
	ConsecutiveSuccesses int `json:"consecutive_successes"`
}

func DefaultDatabaseSwitchHealthPolicy() DatabaseSwitchHealthPolicy {
	return DatabaseSwitchHealthPolicy{TimeoutSeconds: 120, StabilizeSeconds: 30, ConsecutiveSuccesses: 3}
}

func (p DatabaseSwitchHealthPolicy) Validate() error {
	if p.TimeoutSeconds < 30 || p.TimeoutSeconds > 600 || p.StabilizeSeconds < 5 || p.StabilizeSeconds > 300 || p.ConsecutiveSuccesses < 2 || p.ConsecutiveSuccesses > 12 {
		return fmt.Errorf("health verification requires a 30–600s timeout, 5–300s stabilization and 2–12 consecutive successful rounds")
	}
	interval := int(DatabaseSwitchCheckInterval / time.Second)
	if p.TimeoutSeconds <= interval+max(p.StabilizeSeconds, (p.ConsecutiveSuccesses-1)*interval) {
		return fmt.Errorf("health timeout must allow the initial check, stabilization and all required successes")
	}
	return nil
}

type DatabaseSwitchProbe struct {
	Path                 string    `json:"path"`
	Status               string    `json:"status"`
	HTTPStatus           int       `json:"http_status,omitempty"`
	ObservedDeploymentID string    `json:"observed_deployment_id,omitempty"`
	DurationMS           int64     `json:"duration_ms"`
	CheckedAt            time.Time `json:"checked_at"`
}

// DatabaseSwitchVerificationRun contains only bounded gateway metadata.
// No response headers, challenge tokens or response bodies are recorded.
type DatabaseSwitchVerificationRun struct {
	ID          string                `json:"id"`
	Status      string                `json:"status"`
	StartedAt   time.Time             `json:"started_at"`
	FinishedAt  *time.Time            `json:"finished_at,omitempty"`
	StableSince *time.Time            `json:"stable_since,omitempty"`
	Rounds      int                   `json:"rounds"`
	Successes   int                   `json:"successes"`
	Code        string                `json:"code,omitempty"`
	Probes      []DatabaseSwitchProbe `json:"probes,omitempty"`
	LastFailure *DatabaseSwitchProbe  `json:"last_failure,omitempty"`
}

type DatabaseSwitchVerification struct {
	Policy  DatabaseSwitchHealthPolicy      `json:"policy"`
	Current *DatabaseSwitchVerificationRun  `json:"current,omitempty"`
	History []DatabaseSwitchVerificationRun `json:"history,omitempty"`
}

// VerifyDatabaseSwitch requests a new health observation only. The original
// switch result and its activation time remain immutable.
func (c *Client) VerifyDatabaseSwitch(ctx context.Context, slug, id string) (DatabaseSwitch, error) {
	var out DatabaseSwitch
	return out, c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/database-switches/"+url.PathEscape(id)+"/verify", nil, &out)
}
