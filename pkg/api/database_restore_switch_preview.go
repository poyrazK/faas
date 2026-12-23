package api

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// DatabaseRestoreSwitchPreview describes a proposed restore and app switch
// using current control-plane metadata. It never reserves a copy or fences traffic.
type DatabaseRestoreSwitchPreview struct {
	App                 string                           `json:"app"`
	AppID               string                           `json:"app_id"`
	Scope               string                           `json:"scope"`
	ServingDeploymentID string                           `json:"serving_deployment_id,omitempty"`
	SourceDatabase      ReleaseDatabaseRef               `json:"source_database"`
	TargetName          string                           `json:"target_name"`
	PointInTime         string                           `json:"point_in_time"`
	Status              string                           `json:"status"`
	Code                string                           `json:"code"`
	Detail              string                           `json:"detail"`
	RestoreReadiness    *ManagedPostgresRestoreReadiness `json:"restore_readiness,omitempty"`
	Bindings            []DatabaseRestoreSwitchBinding   `json:"bindings"`
	OtherAppCount       int                              `json:"other_app_count"`
	OtherAppNames       []string                         `json:"other_app_names,omitempty"`
	OtherScopeCount     int                              `json:"other_scope_binding_count"`
	Downtime            string                           `json:"downtime"`
	PostRestoreWrites   string                           `json:"post_restore_writes"`
	DatabaseCapacity    *DatabaseRestoreSwitchCapacity   `json:"database_capacity,omitempty"`
	PlanHash            string                           `json:"plan_hash,omitempty"`
	PlanExpiresAt       *time.Time                       `json:"plan_expires_at,omitempty"`
	Rehearsal           *DatabaseRestoreSwitchRehearsal  `json:"rehearsal,omitempty"`
	NextAction          string                           `json:"next_action,omitempty"`
}

// DatabaseRestoreSwitchRehearsal describes whether the selected run can
// support this review. Its HTTP evidence contains no response content.
type DatabaseRestoreSwitchRehearsal struct {
	RunID       string     `json:"run_id"`
	Status      string     `json:"status"`
	Code        string     `json:"code"`
	Detail      string     `json:"detail"`
	NextAction  string     `json:"next_action,omitempty"`
	RunStatus   string     `json:"run_status,omitempty"`
	HTTPStatus  int        `json:"http_status,omitempty"`
	BodyMatched *bool      `json:"body_matched,omitempty"`
	Cleanup     string     `json:"cleanup,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

type DatabaseRestoreSwitchBinding struct {
	ID             string `json:"id"`
	EnvironmentKey string `json:"environment_key"`
	Access         string `json:"access"`
	State          string `json:"state"`
}

type DatabaseRestoreSwitchCapacity struct {
	Used  int64 `json:"used"`
	Limit int   `json:"limit"`
}

// ParseDatabaseRestoreSwitchPlanHash reads the expiration from the versioned
// review token. Only the server can compare the digest with current state.
func ParseDatabaseRestoreSwitchPlanHash(hash string) (time.Time, bool) {
	version, rest, _ := strings.Cut(hash, ".")
	expires, digest, _ := strings.Cut(rest, ".")
	seconds, err := strconv.ParseInt(expires, 10, 64)
	if version != "v1" || err != nil || seconds <= 0 || strconv.FormatInt(seconds, 10) != expires || len(digest) != 64 {
		return time.Time{}, false
	}
	_, err = hex.DecodeString(digest)
	return time.Unix(seconds, 0).UTC(), err == nil
}

// PreviewDatabaseRestoreSwitch reads the preflight for one bound database.
func (c *Client) PreviewDatabaseRestoreSwitch(ctx context.Context, app string, req CreateDatabaseSwitchRequest) (DatabaseRestoreSwitchPreview, error) {
	params := url.Values{"database_id": {req.DatabaseID}, "name": {req.Name}, "point_in_time": {req.PointInTime}}
	if req.Scope != "" {
		params.Set("scope", req.Scope)
	}
	if req.RehearsalRunID != "" {
		if !ValidPostgresAppRehearsalID(req.RehearsalRunID) {
			return DatabaseRestoreSwitchPreview{}, ErrValidation("rehearsal_run_id must be a lowercase UUID")
		}
		params.Set("rehearsal_run_id", req.RehearsalRunID)
	}
	var out DatabaseRestoreSwitchPreview
	path := "/v1/apps/" + url.PathEscape(app) + "/database-switches/restore-preview?" + params.Encode()
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return DatabaseRestoreSwitchPreview{}, err
	}
	point, pointErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(req.PointInTime))
	reported, reportedErr := time.Parse(time.RFC3339Nano, out.PointInTime)
	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = DefaultEnvScope
	}
	if out.App != app || uuid.Validate(out.AppID) != nil || !strings.EqualFold(out.SourceDatabase.ID, strings.TrimSpace(req.DatabaseID)) ||
		out.Scope != scope || out.TargetName != strings.TrimSpace(req.Name) || pointErr != nil || reportedErr != nil ||
		!reported.Equal(point.Truncate(time.Microsecond)) || out.Code == "" || out.Detail == "" ||
		out.Status != "ready" && out.Status != "unknown" && out.Status != "blocked" {
		return DatabaseRestoreSwitchPreview{}, ErrValidation("database switch preview did not match the requested app or inputs")
	}
	if req.RehearsalRunID != "" {
		evidence := out.Rehearsal
		if evidence == nil || evidence.RunID != req.RehearsalRunID || evidence.Code == "" || evidence.Detail == "" ||
			evidence.Status != "matched" && evidence.Status != "blocked" ||
			out.PlanHash != "" && (evidence.Status != "matched" || evidence.RunStatus != APISandboxRunPassed ||
				evidence.Cleanup != "complete" || evidence.BodyMatched == nil || !*evidence.BodyMatched ||
				evidence.HTTPStatus < 200 || evidence.HTTPStatus >= 300 || evidence.FinishedAt == nil) {
			return DatabaseRestoreSwitchPreview{}, ErrValidation("invalid restore switch rehearsal evidence")
		}
	} else if out.Rehearsal != nil {
		return DatabaseRestoreSwitchPreview{}, ErrValidation("restore switch preview returned an unexpected rehearsal")
	}
	if out.PlanHash != "" {
		expires, ok := ParseDatabaseRestoreSwitchPlanHash(out.PlanHash)
		if !ok || out.Status == "blocked" || out.PlanExpiresAt == nil || !out.PlanExpiresAt.Equal(expires) ||
			uuid.Validate(out.ServingDeploymentID) != nil || len(out.Bindings) == 0 {
			return DatabaseRestoreSwitchPreview{}, ErrValidation("invalid reviewed database switch preview")
		}
	}
	return out, nil
}
