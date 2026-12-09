package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/debugger"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

const previewRequestEvidenceRoute = "GET /v1/apps/{slug}/debug/preview-requests/{request_id}"
const previewRequestEventPrefix = "preview-request:"

type previewRequestEventIdentity struct {
	ParentAppID   string `json:"preview_parent_app_id"`
	WorkloadAppID string `json:"preview_workload_app_id"`
	RouteDigest   string `json:"route_digest,omitempty"`
}

func (i previewRequestEventIdentity) matches(parentID, workloadID string) bool {
	return i.ParentAppID == parentID && i.WorkloadAppID == workloadID
}

// deploymentHostingReceipt keeps native-check correlation behind diagnostic
// access even when a caller can read the deployment. Preserve all other
// receipt fields, including fields unknown to this version of the API.
func deploymentHostingReceipt(dep state.Deployment) json.RawMessage {
	raw := dep.APIHostingReceipt
	if dep.Kind != state.DeploymentKindPreview || dep.Status != state.DeployFailed {
		return raw
	}
	var receipt, smoke, check map[string]json.RawMessage
	if json.Unmarshal(raw, &receipt) != nil || json.Unmarshal(receipt["smoke"], &smoke) != nil ||
		json.Unmarshal(smoke["preview_response_check"], &check) != nil || check["failure"] == nil {
		return raw
	}
	delete(check, "failure")
	smoke["preview_response_check"], _ = json.Marshal(check)
	receipt["smoke"], _ = json.Marshal(smoke)
	safe, _ := json.Marshal(receipt)
	return safe
}

func (s *server) capturePreviewRequest(ctx context.Context, acct state.Account, parent state.App, target previewInspectionTarget, method, path string, response api.DeploymentResponseCheckResult) *api.PreviewRequestTrace {
	t := response.Trace
	if t == nil {
		return nil
	}
	trace := &api.PreviewRequestTrace{RequestID: t.RequestID, TraceID: t.TraceID, Status: "unavailable"}
	if !api.MustLimitsFor(acct.Plan).DebugTelemetryEnabled {
		return trace
	}
	// Capture only platform metadata. The path and guest response may contain
	// private data and are only returned to the caller of the live inspection.
	identity := previewRequestEventIdentity{ParentAppID: parent.ID, WorkloadAppID: target.production.ID}
	if method == http.MethodGet {
		identity.RouteDigest = s.previewRouteDigest(parent.ID, target.production.ID, path)
	}
	fields, _ := json.Marshal(identity)
	_, err := s.store.InsertLogEvent(ctx, state.LogEvent{
		OccurredAt: t.FinishedAt, AccountID: target.preview.AccountID, AppID: target.preview.ID, DeploymentID: target.deployment.ID,
		Source: state.LogEventSourceHTTP, SourceEventID: previewRequestEventPrefix + t.RequestID, RequestID: t.RequestID, TraceID: t.TraceID,
		Method: method, Status: response.HTTPStatus, LatencyMS: &t.LatencyMS, Stream: "access", Message: "Protected preview request", Fields: fields,
	})
	if err != nil {
		if s.log != nil {
			s.log.Warn("preview request evidence unavailable", "request_id", t.RequestID, "err", err)
		}
		return trace
	}
	trace.Status = "captured"
	trace.Lookup = &api.PreviewRequestLookup{App: parent.Slug, WorkloadApp: target.production.Slug, DeploymentID: target.deployment.ID, RequestID: t.RequestID}
	trace.EvidenceURL = api.PreviewRequestEvidenceURL(s.platformHost(), *trace.Lookup)
	return trace
}

func (s *server) getPreviewRequestEvidence(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	query := r.URL.Query()
	lookup := api.PreviewRequestLookup{App: r.PathValue("slug"), WorkloadApp: query.Get("workload_app"), DeploymentID: query.Get("deployment_id"), RequestID: r.PathValue("request_id")}
	if err := lookup.Validate(); err != nil || len(query["workload_app"]) != 1 || len(query["deployment_id"]) != 1 || len(query) != 2 {
		api.WriteProblem(w, api.ErrValidation("an exact preview request ID, deployment ID and workload app are required"))
		return
	}
	parent, ok := s.loadApp(w, r, acct, lookup.App)
	if !ok {
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("debugger", acct.Plan))
		return
	}
	result, problem := s.previewRequestEvidence(r, acct, parent, lookup, time.Duration(limits.DebugTelemetryRetentionDays)*24*time.Hour, nil)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *server) previewRequestEvidence(r *http.Request, acct state.Account, parent state.App, lookup api.PreviewRequestLookup, retention time.Duration, allowedAppIDs []string) (api.PreviewRequestEvidence, *api.Problem) {
	record, problem := s.readPreviewRequestRecord(r, acct, parent, lookup, retention, allowedAppIDs)
	if problem != nil {
		return api.PreviewRequestEvidence{}, problem
	}
	return s.projectPreviewRequestEvidence(r.Context(), record.lookup, record.parent, record.production, record.child, record.deployment, record.event, record.cutoff), nil
}

type previewRequestRecord struct {
	lookup                    api.PreviewRequestLookup
	parent, production, child state.App
	deployment                state.Deployment
	event                     state.LogEvent
	cutoff                    time.Time
	routeDigest               string
}

func (s *server) readPreviewRequestRecord(r *http.Request, acct state.Account, parent state.App, lookup api.PreviewRequestLookup, retention time.Duration, allowedAppIDs []string) (previewRequestRecord, *api.Problem) {
	var out previewRequestRecord
	ctx := r.Context()
	missing := api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Preview request evidence not found", "use the exact lookup from a retained preview response or failed check")
	now := time.Now().UTC()
	minted, ok := wire.RequestIDMintedAt(lookup.RequestID)
	// The gateway mints the ID immediately before running a bounded probe.
	// Allow clock skew while honoring the debugger's retention window.
	const skew = time.Minute
	since := maxTime(now.Add(-retention), minted.Add(-skew))
	until := minted.Add(api.DeploymentResponseCheckTimeout + skew)
	if !ok || !until.After(since) || minted.After(now.Add(skew)) {
		return out, missing
	}
	lookupProblem := func(err error) *api.Problem {
		if errors.Is(err, state.ErrNotFound) {
			return missing
		}
		return api.ErrCapacity("get preview request evidence")
	}
	production := parent
	if lookup.WorkloadApp != parent.Slug {
		var err error
		production, err = s.store.AppBySlug(ctx, lookup.WorkloadApp)
		if err != nil {
			return out, lookupProblem(err)
		}
		if production.AccountID != parent.AccountID || production.OrgID != parent.OrgID || production.ProjectID != parent.ProjectID ||
			production.PreviewOfSlug != "" || production.Status == state.AppDeleted {
			return out, missing
		}
		if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actorAccount(r, acct), production, previewRequestEvidenceRoute); problem != nil {
			return out, problem
		}
	}
	if problem := previewEvidenceConsentProblem(allowedAppIDs, parent.ID, production.ID); problem != nil {
		return out, problem
	}
	dep, err := s.store.DeploymentByID(ctx, lookup.DeploymentID)
	if err != nil {
		return out, lookupProblem(err)
	}
	if dep.ID != lookup.DeploymentID || dep.Kind != state.DeploymentKindPreview || dep.PRNumber <= 0 {
		return out, missing
	}
	child, err := s.store.AppByID(ctx, dep.AppID)
	if err != nil {
		return out, lookupProblem(err)
	}
	slug, slugErr := api.PRPreviewSlug(production.Slug, dep.PRNumber)
	if slugErr != nil || child.Slug != slug || child.PreviewPrNumber != dep.PRNumber || child.PreviewOfSlug != production.Slug ||
		child.AccountID != production.AccountID || child.OrgID != production.OrgID || child.ProjectID != production.ProjectID {
		return out, missing
	}
	cutoff := now.Add(-retention)
	out = previewRequestRecord{lookup: lookup, parent: parent, production: production, child: child, deployment: dep, cutoff: cutoff}
	// The candidate's native verifier has its own durable observation in
	// the hosting receipt. It can fail before the release ever serves.
	if parent.ID == production.ID {
		if event, ok := s.previewVerificationEvent(parent, child, dep, lookup, cutoff, now); ok {
			out.event = event
			return out, nil
		}
	}
	filter := state.LogEventFilter{
		AccountID: child.AccountID, AppID: child.ID, DeploymentID: dep.ID, Source: state.LogEventSourceHTTP,
		RequestID: lookup.RequestID, Since: since, Until: until, Limit: 2, Timeout: 2 * time.Second,
	}
	events, _, err := s.store.ListLogEvents(ctx, filter)
	if err != nil {
		return out, lookupProblem(err)
	}
	for _, event := range events {
		var identity previewRequestEventIdentity
		if event.RequestID != lookup.RequestID || event.SourceEventID != previewRequestEventPrefix+lookup.RequestID ||
			event.TraceID == "" || event.LatencyMS == nil || json.Unmarshal(event.Fields, &identity) != nil ||
			!identity.matches(parent.ID, production.ID) {
			continue
		}
		out.event, out.routeDigest = event, identity.RouteDigest
		return out, nil
	}
	return out, missing
}

func previewEvidenceConsentProblem(allowedAppIDs []string, parentID, workloadID string) *api.Problem {
	if len(allowedAppIDs) != 0 && (!slices.Contains(allowedAppIDs, parentID) || !slices.Contains(allowedAppIDs, workloadID)) {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Diagnostic access required", "the preview parent and workload must be within this connection's app consent")
	}
	return nil
}

// previewFailureDiagnosticsAccess checks the parent app's log permission
// before projecting diagnostics on the dashboard or in a preview status.
func (s *server) previewFailureDiagnosticsAccess(r *http.Request, actor state.Account, child state.App, lookup api.PreviewRequestLookup) (state.App, state.Account, bool) {
	if lookup.App != child.PreviewOfSlug || lookup.WorkloadApp != lookup.App || lookup.Validate() != nil {
		return state.App{}, state.Account{}, false
	}
	if _, key, _, _ := middleware.PrincipalFrom(r); key != nil && key.AppID != "" {
		return state.App{}, state.Account{}, false
	}
	parent, err := s.store.AppBySlug(r.Context(), lookup.App)
	if err != nil || parent.PreviewOfSlug != "" || parent.Status == state.AppDeleted ||
		parent.AccountID != child.AccountID || parent.OrgID != child.OrgID || parent.ProjectID != child.ProjectID {
		return state.App{}, state.Account{}, false
	}
	owner, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, previewRequestEvidenceRoute)
	return parent, owner, problem == nil && api.MustLimitsFor(owner.Plan).DebugTelemetryEnabled
}

func (s *server) previewVerificationEvidence(ctx context.Context, parent, child state.App, dep state.Deployment, lookup api.PreviewRequestLookup, cutoff, now time.Time) (api.PreviewRequestEvidence, bool) {
	event, ok := s.previewVerificationEvent(parent, child, dep, lookup, cutoff, now)
	if !ok {
		return api.PreviewRequestEvidence{}, false
	}
	return s.projectPreviewRequestEvidence(ctx, lookup, parent, parent, child, dep, event, cutoff), true
}

func (s *server) previewVerificationEvent(parent, child state.App, dep state.Deployment, lookup api.PreviewRequestLookup, cutoff, now time.Time) (state.LogEvent, bool) {
	proof, failure := state.NativePRPreviewDeploymentObservation(dep, child.Slug, "")
	if failure == nil || proof.Diagnostics.Lookup != lookup || failure.ParentAppID != parent.ID ||
		proof.CheckedAt.Before(cutoff) || proof.CheckedAt.After(now.Add(time.Minute)) {
		return state.LogEvent{}, false
	}
	event := state.LogEvent{OccurredAt: proof.CheckedAt, TraceID: failure.TraceID, RequestID: failure.RequestID,
		Method: http.MethodGet, Status: proof.HTTPStatus, LatencyMS: &failure.LatencyMS}
	return event, true
}

func (s *server) projectPreviewRequestEvidence(ctx context.Context, lookup api.PreviewRequestLookup, parent, production, child state.App, dep state.Deployment, event state.LogEvent, cutoff time.Time) api.PreviewRequestEvidence {
	out := api.PreviewRequestEvidence{
		PreviewRequestLookup: lookup, AppID: parent.ID, WorkloadAppID: production.ID,
		TraceID: event.TraceID, CommitSHA: dep.CommitSHA, ObservedAt: event.OccurredAt,
		Method: event.Method, HTTPStatus: event.Status, LatencyMS: *event.LatencyMS,
		Logs: []api.DebugEvidenceLogLine{}, LogsStatus: "unavailable",
	}
	// The legacy fallback copies the public request ID into trace_id when
	// the gateway has no W3C context.
	if event.TraceID == "" || event.TraceID == event.RequestID {
		out.TraceID = ""
		return out
	}
	filter := state.LogEventFilter{
		AccountID: child.AccountID, AppID: child.ID, DeploymentID: dep.ID, TraceID: event.TraceID,
		Source: state.LogEventSourceRuntime,
		Since:  maxTime(cutoff, event.OccurredAt.Add(-time.Duration(*event.LatencyMS)*time.Millisecond-debugger.EvidenceLogWindowBefore)),
		Until:  event.OccurredAt.Add(debugger.EvidenceLogWindowAfter),
		Limit:  debugger.EvidenceLogMaxLines, Timeout: 2 * time.Second,
	}
	out.Logs, out.LogsStatus, out.LogsTruncated = s.previewRequestLogs(ctx, filter)
	return out
}

func (s *server) previewRequestLogs(ctx context.Context, filter state.LogEventFilter) ([]api.DebugEvidenceLogLine, string, bool) {
	events, more, err := s.store.ListLogEvents(ctx, filter)
	if err != nil {
		return []api.DebugEvidenceLogLine{}, "unavailable", false
	}
	if len(events) == 0 {
		return []api.DebugEvidenceLogLine{}, "empty", false
	}
	return evidenceLogLines(events), "available", more
}
