package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const regressionIncidentPrefix = "regression-"

func RegressionIncidentKey(id string) (string, bool) {
	key, ok := strings.CutPrefix(id, regressionIncidentPrefix)
	return key, ok && len(key) == 36 && ValidDeploymentResponseCheckID(key)
}

// RegressionIncident records the release comparison at the detection
// transition. A sample always refers to one specific telemetry row.
type RegressionIncident struct {
	AppID                string                    `json:"app_id"`
	DeploymentID         string                    `json:"deployment_id"`
	BaselineDeploymentID string                    `json:"baseline_deployment_id"`
	Route                string                    `json:"route"`
	Kind                 string                    `json:"kind"`
	WindowStart          time.Time                 `json:"window_start"`
	WindowEnd            time.Time                 `json:"window_end"`
	RequestCount         int64                     `json:"request_count"`
	BaselineRequestCount int64                     `json:"baseline_request_count"`
	ErrorCount           int64                     `json:"error_count"`
	BaselineErrorCount   int64                     `json:"baseline_error_count"`
	ErrorRatePct         float64                   `json:"error_rate_pct"`
	BaselineErrorRatePct float64                   `json:"baseline_error_rate_pct"`
	Sample               *RegressionIncidentSample `json:"sample,omitempty"`
	Repair               *RegressionIncidentRepair `json:"repair,omitempty"`
}

type RegressionRepairRegistration struct {
	PRNumber         int    `json:"pr_number"`
	FixCommit        string `json:"fix_commit"`
	BaseCommit       string `json:"base_commit"`
	TestedSourceTree string `json:"tested_source_tree"`
}

type RegressionIncidentRepair struct {
	RegressionRepairRegistration
	Repository string `json:"repository"`
}

func (c *Client) RegisterRegressionIncidentRepair(ctx context.Context, app, incidentID string, input RegressionRepairRegistration) (RegressionIncidentRepair, error) {
	var repair RegressionIncidentRepair
	path := "/v1/apps/" + url.PathEscape(app) + "/regression-incidents/" + url.PathEscape(incidentID) + "/repair"
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPut, path, input, &repair)
	return repair, err
}

type RegressionIncidentSample struct {
	TelemetryID string    `json:"telemetry_id"`
	ReceivedAt  time.Time `json:"received_at"`
	HTTPStatus  int       `json:"http_status"`
	Retained    bool      `json:"retained"`
}

// RollbackPath returns the query-free literal GET path from the recorded
// route. Templates and non-GET requests cannot be replayed as a serving check.
func (r RegressionIncident) RollbackPath() string {
	path, ok := strings.CutPrefix(r.Route, "GET ")
	if !ok || !ValidPreviewReviewPath(path) || strings.ContainsAny(path, "{}:*%") || (&url.URL{Path: path}).EscapedPath() != path {
		return ""
	}
	return path
}

func (r RegressionIncident) MatchesRollbackPair(current, target string) bool {
	return current != target && ValidDeploymentResponseCheckID(current) && ValidDeploymentResponseCheckID(target) &&
		r.DeploymentID == current && r.BaselineDeploymentID == target
}

// RegressionRollbackAttemptID ties the durable checked rollback to the
// original incident and the exact request reviewed by the operator.
func RegressionRollbackAttemptID(incidentID, appID string, request RollbackRequest) string {
	hash := sha256.Sum256([]byte("gregale/rollback-from-regression/v1/" + strings.ToLower(incidentID) + "/" + RollbackRequestHash(appID, request)))
	return hex.EncodeToString(hash[:16])
}

type RegressionRollbackVerificationRequest struct {
	IncidentID string `json:"incident_id"`
}

func (c *Client) VerifyRegressionRollback(ctx context.Context, app, operationID, incidentID string) (PromotionServingVerification, error) {
	var proof PromotionServingVerification
	path := "/v1/apps/" + url.PathEscape(app) + "/rollbacks/" + url.PathEscape(operationID) + "/verify"
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, path, RegressionRollbackVerificationRequest{IncidentID: incidentID}, &proof)
	return proof, err
}

func (s RegressionIncidentSample) Matches(deployment, route string, request DebugTelemetryRequestItem) bool {
	received, err := time.Parse(time.RFC3339Nano, request.ReceivedAt)
	return err == nil && received.Equal(s.ReceivedAt) && request.ID == s.TelemetryID && request.Count == 1 &&
		request.DeploymentID == deployment && request.Route == route && request.Status == s.HTTPStatus &&
		s.HTTPStatus >= 500 && s.HTTPStatus < 600
}
