package api

import "time"

const (
	AppHealthTriageRequestErrors = "request_errors"
	AppHealthTriageFailedRelease = "failed_release"
	AppHealthInspectRequest      = "request_evidence"
	AppHealthInspectBuild        = "deployment_build_logs"
)

// AppHealthTriage identifies the most useful current finding for the scope.
type AppHealthTriage struct {
	Code       string               `json:"code"`
	Summary    string               `json:"summary"`
	ObservedAt string               `json:"observed_at,omitempty"`
	Next       *AppHealthNextAction `json:"next,omitempty"`
}

// AppHealthNextAction identifies an exact, read-only evidence target.
type AppHealthNextAction struct {
	Kind         string `json:"kind"`
	DeploymentID string `json:"deployment_id,omitempty"`
	RequestID    string `json:"request_id,omitempty"`
}

func (a AppHealthResponse) Current(now time.Time) bool {
	at, err := time.Parse(time.RFC3339Nano, a.EvaluatedAt)
	age := now.Sub(at)
	return err == nil && a.ValidForSeconds > 0 &&
		age >= -AppHealthClockSkewAllowance && age.Seconds() < float64(a.ValidForSeconds)
}

// CurrentTriage also works with assessments from servers that have not yet
// added the triage projection. Only the debugger can supply a request ID.
func (a AppHealthResponse) CurrentTriage(now time.Time) AppHealthTriage {
	out := AppHealthTriage{ObservedAt: a.EvaluatedAt}
	if !a.Current(now) {
		out.Code, out.Summary = "stale", "The health assessment expired. Refresh to confirm the app's current state."
		if _, err := time.Parse(time.RFC3339Nano, a.EvaluatedAt); err != nil {
			out.Code, out.Summary, out.ObservedAt = "unavailable", "A current health assessment is unavailable.", ""
		}
		return out
	}
	if a.Triage != nil {
		return *a.Triage
	}
	var requests, failedRelease, failingCheck AppHealthCheck
	for _, check := range a.Checks {
		switch {
		case check.Code == "requests":
			requests = check
		case check.Code == "latest_deployment" && (check.Status == "warning" || check.Status == "fail"):
			failedRelease = check
		case check.Status == "fail" && failingCheck.Code == "":
			failingCheck = check
		}
	}
	switch {
	case a.Requests != nil && a.Requests.Known && a.MetricsAsOf != "" && (requests.Status == "fail" || requests.Status == "warning" && failingCheck.Code == ""):
		out.Code, out.Summary, out.ObservedAt = AppHealthTriageRequestErrors, requests.Detail, a.MetricsAsOf
	case failingCheck.Code != "":
		out.Code, out.Summary = "health_check_failed", failingCheck.Detail
	case failedRelease.DeploymentID != "" && failedRelease.DeploymentID == a.LatestDeploymentID:
		out.Code, out.Summary = AppHealthTriageFailedRelease, "The latest release failed."
		if len(a.ServingDeploymentIDs) > 0 {
			out.Summary += " An earlier release is still receiving traffic."
		}
		out.Next = &AppHealthNextAction{Kind: AppHealthInspectBuild, DeploymentID: failedRelease.DeploymentID}
	case requests.Reason == "request_evidence_stale":
		out.Code, out.Summary = "request_evidence_stale", requests.Detail
	case a.Status == "unknown":
		out.Code, out.Summary = "unconfirmed", a.Summary
	case a.Status == "healthy" && a.Phase == "idle":
		out.Code, out.Summary = "idle", "The app is idle with no warm replicas required. No action needed."
	case a.Status == "healthy":
		out.Code, out.Summary = "healthy", a.Summary
	default:
		out.Code, out.Summary = "health_check_warning", a.Summary
	}
	return out
}
