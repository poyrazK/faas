package state

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/lazyregexp"
	"github.com/onebox-faas/faas/pkg/routemonitor"
)

type RouteMonitorStore interface {
	GetRouteMonitor(context.Context, string, string) (api.RouteMonitorConfig, error)
	SetRouteMonitor(context.Context, string, string, api.SetRouteMonitorRequest) (api.RouteMonitorConfig, error)
	PreviewRouteMonitor(context.Context, string, string, api.PreviewRouteMonitorRequest) (api.RouteMonitorPreview, error)
	GetRouteMonitorReport(context.Context, string, string) (api.RouteMonitorReport, error)
	ListRouteMonitorIncidents(context.Context, string, string, int, string) (api.RouteMonitorIncidentPage, error)
	GetRouteMonitorIncident(context.Context, string, string, string) (api.RouteMonitorIncident, error)
}
type RouteMonitorTarget struct {
	AccountID, AppID string
	Revision         int64
	DueAt            time.Time
}
type RouteMonitorWorkerStore interface {
	ListDueRouteMonitors(context.Context) ([]RouteMonitorTarget, error)
	EvaluateRouteMonitor(context.Context, string, string) (bool, error)
	DeferRouteMonitor(context.Context, RouteMonitorTarget) error
}
type routeMonitorRecoveryState struct {
	Incomplete bool                        `json:"incomplete"`
	Routes     []routeMonitorRecoveryRoute `json:"routes"`
}
type routeMonitorRecoveryRoute struct {
	Method      string   `json:"method"`
	Path        string   `json:"path"`
	CustomerIDs []string `json:"customer_ids"`
}

func defaultRouteMonitor(appID string) api.RouteMonitorConfig {
	return api.RouteMonitorConfig{AppID: appID, Routes: []api.RouteMonitorRoute{}}
}
func newRouteMonitorIncident(r api.RouteMonitorReport, baseline *api.RouteMonitorDeploymentBaseline) api.RouteMonitorIncident {
	i := api.RouteMonitorIncident{Version: api.RouteMonitorVersion, ID: uuid.NewString(), AppID: r.AppID, DeploymentID: r.DeploymentID, Revision: r.Revision, Status: "open", OpenedAt: r.CheckedAt, OpeningReport: r, Evidence: []api.RouteMonitorEvidence{}, Timeline: []api.RouteMonitorIncidentTimelineEntry{routemonitor.IncidentTimelineEntry(r)}}
	if baseline != nil && baseline.DeploymentID != r.DeploymentID {
		copy := *baseline
		i.Baseline = &copy
	}
	return i
}
func closeRouteMonitorIncident(i *api.RouteMonitorIncident, status string, now time.Time, r *api.RouteMonitorReport) {
	i.Status = status
	i.ClosedAt = &now
	i.RecoveryReport = r
}
func encodeRouteMonitorIncident(i *api.RouteMonitorIncident) ([]byte, error) {
	for {
		body, err := json.Marshal(i)
		if err != nil {
			return nil, fmt.Errorf("encode production route incident: %w", err)
		}
		if len(body) <= api.RouteMonitorIncidentMaxBytes {
			return body, nil
		}
		if i != nil && len(i.Escalations) > 1 {
			i.Escalations = append(i.Escalations[:0], i.Escalations[1:]...)
			i.EscalationsTruncated = true
			continue
		}
		if i != nil && len(i.Escalations) == 1 && len(i.Escalations[0].Evidence) > 0 {
			last := &i.Escalations[0]
			last.Evidence = last.Evidence[:len(last.Evidence)-1]
			last.EvidenceTruncated = true
			continue
		}
		if i == nil || len(i.Timeline) <= 2 {
			return nil, fmt.Errorf("production route incident exceeds %d bytes", api.RouteMonitorIncidentMaxBytes)
		}
		// Preserve the opening baseline and newest state if other saved evidence
		// leaves less room than the normal timeline count cap.
		i.Timeline = append(i.Timeline[:1], i.Timeline[2:]...)
		i.TimelineTruncated = true
	}
}
func routeMonitorNotification(i api.RouteMonitorIncident, slug string) (AppWebhookEvent, []byte, error) {
	event := AppWebhookEventRouteMonitorViolated
	now := i.OpenedAt
	impactReport := i.OpeningReport
	if i.Status == "recovered" {
		event = AppWebhookEventRouteMonitorRecovered
		now = *i.ClosedAt
		if i.RecoveryReport != nil {
			impactReport = *i.RecoveryReport
		}
	}
	payload := routeMonitorWebhookPayload(i, slug, now, impactReport)
	body, err := json.Marshal(payload)
	if err != nil {
		return "", nil, fmt.Errorf("encode route monitor notification: %w", err)
	}
	return event, body, nil
}

func routeMonitorEscalationNotification(i api.RouteMonitorIncident, slug string, report api.RouteMonitorReport, escalation *api.RouteMonitorWebhookEscalation) (AppWebhookEvent, string, []byte, error) {
	if i.Status != "open" || escalation == nil || escalation.NewlyViolatedSignals < 1 || escalation.NewlyViolatedRoutes < 1 {
		return "", "", nil, fmt.Errorf("invalid route monitor escalation notification")
	}
	transitionID := routeMonitorEscalationTransitionID(i.ID, report.CheckedAt)
	payload := routeMonitorWebhookPayload(i, slug, report.CheckedAt, report)
	payload.TransitionID = transitionID
	payload.Escalation = escalation
	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode route monitor escalation notification: %w", err)
	}
	return AppWebhookEventRouteMonitorEscalated, transitionID, body, nil
}

func routeMonitorEscalationTransitionID(incidentID string, checkedAt time.Time) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale:route-monitor-escalation:"+incidentID+":"+checkedAt.UTC().Format(time.RFC3339Nano))).String()
}

func routeMonitorWebhookPayload(i api.RouteMonitorIncident, slug string, checkedAt time.Time, report api.RouteMonitorReport) api.RouteMonitorWebhookPayload {
	payload := api.RouteMonitorWebhookPayload{
		Version: api.RouteMonitorVersion, AppID: i.AppID, DeploymentID: i.DeploymentID,
		IncidentID: i.ID, Revision: i.Revision, Status: i.Status, CheckedAt: checkedAt,
		IncidentPath:  "/v1/apps/" + url.PathEscape(slug) + "/route-monitor/incidents/" + i.ID,
		DashboardPath: api.RouteMonitorDashboardPath(slug, i.ID),
	}
	if customers := report.Customers; customers != nil {
		payload.CustomerImpact = &api.RouteMonitorCustomerImpact{GroupBy: customers.GroupBy, Coverage: customers.Coverage, ObservedCustomers: customers.ObservedCustomers, ViolatedCustomers: customers.ViolatedCustomers, UnknownCustomers: customers.UnknownCustomers}
	}
	return payload
}

// Optional identity projection keeps the ordinary monitor store usable by
// memory/test stores that cannot resolve production customer cohorts.
type RouteMonitorCustomerDetailsStore interface {
	GetRouteMonitorReportWithCustomerDetails(context.Context, string, string, bool) (api.RouteMonitorReport, error)
	GetRouteMonitorIncidentWithCustomerDetails(context.Context, string, string, string, bool) (api.RouteMonitorIncident, error)
}

type RouteMonitorPreviewDetailsStore interface {
	PreviewRouteMonitorWithCustomerDetails(context.Context, string, string, api.PreviewRouteMonitorRequest, bool) (api.RouteMonitorPreview, error)
}

// RouteMonitorRollbackClaim is one incident apid must roll back (ADR-845).
type RouteMonitorRollbackClaim struct {
	IncidentID, DeploymentID, TargetDeploymentID, Route string
}

// RouteMonitorRollbackStore claims at most one automatic rollback decision per
// incident. Claims without an operation are resumable. APID binds checked
// intent creation to the claim with WithRouteMonitorRollbackClaim so the
// operation and incident link commit together.
type RouteMonitorRollbackStore interface {
	ClaimRouteMonitorRollback(ctx context.Context, accountID, appID string) (RouteMonitorRollbackClaim, bool, error)
	RecordRouteMonitorRollback(ctx context.Context, accountID, appID, incidentID string, outcome api.RouteMonitorIncidentRollback) error
}

// decideRouteMonitorRollback marks the incident claimed or skipped. It
// reports what to roll back when claimed and whether the incident changed.
// A deployment that no longer serves all traffic leaves the incident
// undecided: a rollout or rollback already owns it.
// promotedAt is when a traffic change last took d to 100%
// (deployments.promoted_at, ADR-20261028110044 amendment 4).
func decideRouteMonitorRollback(c api.RouteMonitorConfig, i *api.RouteMonitorIncident, d Deployment, promotedAt *time.Time, now time.Time) (RouteMonitorRollbackClaim, bool, bool) {
	if d.ID != i.DeploymentID || d.Status != DeployLive || d.TrafficPercent != 100 || d.CanaryTotalSteps > 0 && d.CanaryStep < d.CanaryTotalSteps {
		return RouteMonitorRollbackClaim{}, false, false
	}
	if resumableRouteMonitorClaim(c, *i) && d.Scope != "production" {
		return RouteMonitorRollbackClaim{IncidentID: i.ID, DeploymentID: i.DeploymentID,
			TargetDeploymentID: i.Rollback.TargetDeploymentID, Route: i.Rollback.Route}, true, false
	}
	decision := routemonitor.DecideRollback(c, *i, routemonitor.ReleasedAt(d.CreatedAt, d.CanaryStepStartedAt, d.RolloutCompletedAt, promotedAt))
	if decision.Eligible && d.Scope == "production" {
		decision = routemonitor.RollbackDecision{Skip: routemonitor.RollbackSkipProjectRelease, Route: decision.Route}
	}
	switch {
	case decision.Eligible:
		i.Rollback = &api.RouteMonitorIncidentRollback{Status: "claimed", Route: decision.Route, TargetDeploymentID: decision.Target, DecidedAt: now}
		return RouteMonitorRollbackClaim{IncidentID: i.ID, DeploymentID: i.DeploymentID, TargetDeploymentID: decision.Target, Route: decision.Route}, true, true
	case decision.Skip != "":
		i.Rollback = &api.RouteMonitorIncidentRollback{Status: "skipped", Reason: decision.Skip, Route: decision.Route, DecidedAt: now}
		return RouteMonitorRollbackClaim{}, false, true
	}
	return RouteMonitorRollbackClaim{}, false, false
}

// routeMonitorRefusalCode is the shape of an API problem code.
var routeMonitorRefusalCode = lazyregexp.New(`^[a-z0-9_]{1,64}$`)

// recordRouteMonitorRollback replaces a claim with its final outcome.
func recordRouteMonitorRollback(i *api.RouteMonitorIncident, outcome api.RouteMonitorIncidentRollback) error {
	if i.Rollback == nil || i.Rollback.Status != "claimed" || outcome.Status != "requested" && outcome.Status != "skipped" {
		return ErrConflict
	}
	if outcome.RefusalCode != "" && (outcome.Status != "skipped" || !routeMonitorRefusalCode.MatchString(outcome.RefusalCode)) {
		return ErrInvalidArgument
	}
	outcome.Route, outcome.TargetDeploymentID = i.Rollback.Route, i.Rollback.TargetDeploymentID
	i.Rollback = &outcome
	return nil
}
