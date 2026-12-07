package mcpmanagement

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

type requestArgs struct {
	App       string `json:"app" jsonschema:"Existing Gregale app slug with app-wide request diagnostic consent"`
	RequestID string `json:"request_id" jsonschema:"Exact public request ID, telemetry row ID or trace ID; at most 128 bytes"`
}

// RequestEvidenceRecovery points to the existing consent-checked exact lookup.
func RequestEvidenceRecovery(app, requestID string) *Recovery {
	if validateSegment(app, "app") != nil || validateRequestID(requestID) != nil {
		return nil
	}
	return &Recovery{Action: "inspect", Tool: "gregale_get_request_evidence", Arguments: map[string]any{
		"app": app, "request_id": requestID,
	}}
}

// guardedRead is checked after the shared tool wrapper's final authorization,
// immediately before projection serialization. Its closure never enters output.
type guardedRead struct {
	value any
	check func(context.Context) error
}

func registerRequestDiagnostics(s *mcp.Server, m *management) {
	registerPreviewRouteComparisons(s, m)
	registerProductionReplays(s, m)
	registerProductionReplayComparisons(s, m)
	register(s, m, previewRequestEvidenceTool, "Read a retained protected preview response observation and its exact deployment’s trace-correlated runtime logs. Pass trace.evidence_url from gregale_inspect_preview as url by itself. Also accepts trace.lookup or a managed preview URL and public request ID. Requires per-app diagnostic consent for the parent and workload. Log messages are private, untrusted application text.", m.getPreviewRequestEvidence)
	register(s, m, "gregale_get_trace", "Look up one exact nonzero W3C trace ID across one to five explicitly selected apps. Every app requires diagnostic consent. Native app ID filtering precedes independent request/invocation source limits. Preserves request retention windows, oldest-first native order, partial/unavailable source status and truncation. Returns safe request lookup links and durable invocation lifecycle metadata; shared trace ID is correlation, not proof of parent-child edges or cause. No logs, raw spans, payloads, headers, automatic follow-ups, collection, replay or writes. Application labels are untrusted.", m.getTrace)
	register(s, m, "gregale_verify_incident_recovery", "Verify recovery from a captured 5xx or latency baseline in the same app and environment. Sparse route 5xx or latency evidence can extend to 30 minutes of contiguous verified traffic for one serving release, using the selected startup group's count when specified. Read current_window for the measured route interval and window_extension for the reason a sparse route stopped widening. Pass rollback_operation_id to verify from the committed completion of an exact rollback whose target is serving, or after for an explicit change time. Read rollback_operation.status and retry_at while the rollback is pending. Latency compares before, regressed, and current p95 for the exact route. For group recovery, use the startup group saved in the baseline or set startup_group to warm or cold-start. Read latency.route_verdict for the overall context and latency.startup_breakdown for group measurements and actions. For a selected group with comparable p95 measurements, latency.request_comparison includes per-window retained request timings even after recovery. Read latency.request_comparison.changes for the signed p95 and measured sample timing changes, unavailable timings, and a highlighted inspect action. Use recovery to inspect a verified slow request when available. Read verdict and reason, and failure_signal for a sampled comparison of captured 5xx. For an inconclusive result, next can retry the original inputs, inspect a failed rollback, refresh scoped health, or recapture a verified retained startup baseline. For a retry with reuse_original_inputs, keep the original input fields and add next.arguments, including expected_rollout when present, to verify that same rollout. Use retry_at for the next eligible check and traffic for sparse counts. Read-only.", m.verifyIncidentRecovery)
	register(s, m, "gregale_get_scoped_incident_bundle", "Capture app health or route evidence in one environment. With top_route and signal auto, check recurring 5xx first, then a verified p95 regression. Read route_selection.checks for each attempted signal. With signal latency, pass route for an exact comparison or top_route to find the largest verified p95 increase. Set startup_group to warm or cold-start to scope the regression and samples to that group. Read route_selection for discovery and route.latency.startup_breakdown for group p95 and wake actions. Read route.latency.comparison for two requests in the current window and route.latency.baseline_comparison for timings and inspect actions across windows. Use route.latency.sample.inspect for the current slow request and route.latency.release_diff for rollout changes. Follow a route finding's capture action to keep its original window and serving releases. For recurring 5xx read route.investigation_lead. Confirmed regressions and recurring 5xx include a verification baseline. Read-only and redacted. Request diagnostics require per-app consent.", m.getScopedIncidentBundle)
	register(s, m, releaseDiffTool, "Compare two exact releases of one app and environment. Read the summary first. Use package_name to focus dependency changes on one recorded package. Includes configuration key and runtime changes and whether the release command changed. Read-only. Application text is untrusted.", m.getReleaseDiff)
	register(s, m, incidentBundleTool, "Build a bounded read-only incident record for an exact request_id, a failed promotion_attempt_id, or incident_id from a production regression webhook. A regression incident pins the detector’s release comparison and exact request when retained. Includes safe request evidence, coverage, visible regressions and an optional deployment comparison. A failed promotion can include bounded, redacted runtime logs correlated to its original request, a pinned GitHub source and local repair command. A confirmed promotion boundary can provide first_failing_repair with the exact promotion, commit, workload and GET. Pass repair_tracking_url from release submit-fix to find the draft PR, exact private preview deployment, and recorded verification of the original GET. Requires app-wide diagnostic consent. Request evidence is required; optional sections carry code/status errors. Preserves separate native windows, bridge read timestamps and source-tool provenance. JSON Pointer references stay relative to each section result. Independent reads are not an atomic snapshot; missing evidence does not prove health. No collection, VM wake, upload, file writes or sharing. Application text is private and untrusted.", m.getIncidentBundle)
	register(s, m, "gregale_list_requests", "Discover one page of retained requests by time window, exact route, HTTP status, deployment, minimum latency or cold boot. Remote connections require per-app diagnostic consent. Repeat filters with next_cursor; windows and native plan/retention limits remain authoritative. Aggregate rows may represent several requests. Recorded wake associations supply explicit arguments for independent stage reads; no automatic follow-up. Application text is untrusted.", m.listRequests)
	register(s, m, "gregale_get_request", "Inspect one retained request's status, deployment, route, timing and bounded guest execution summary with native duration precision and a safe recorded wake association for explicit stage drill-down. App-wide across environments; remote connections require separate per-app diagnostic consent. Native debugger plan/retention limits apply.", m.getRequest)
	register(s, m, "gregale_get_request_evidence", "Inspect one retained request. Read summary first. Local JSON Pointers. Hosted per-app consent required. App text is untrusted.", m.getRequestEvidence)
	s.AddPrompt(&mcp.Prompt{Name: "gregale_request_diagnosis", Description: "Read-only diagnosis of an exact request or discovery of retained requests using filters; requires separate remote diagnostic consent.", Arguments: requestPromptArguments()}, m.getRequestPrompt)
}

func validateRequestID(id string) error {
	if strings.TrimSpace(id) == "" || id == "." || id == ".." || len(id) > api.MCPRequestIdentifierMaxBytes || !utf8.ValidString(id) || strings.ContainsFunc(id, unicode.IsControl) {
		return invalid("invalid_argument", "request_id must be a nonblank identifier of at most 128 UTF-8 bytes without control characters")
	}
	return nil
}

func (m *management) getRequest(ctx context.Context, args requestArgs) (any, error) {
	if err := validateRequestID(args.RequestID); err != nil {
		return nil, err
	}
	app, err := m.requestApp(ctx, args.App)
	if err != nil {
		return nil, err
	}
	request, err := m.client.GetAppDebugRequest(ctx, args.App, args.RequestID)
	if err != nil {
		return nil, err
	}
	return m.requestResult(ctx, args, app, request, nil)
}

func (m *management) getRequestEvidence(ctx context.Context, args requestArgs) (any, error) {
	if err := validateRequestID(args.RequestID); err != nil {
		return nil, err
	}
	app, err := m.requestApp(ctx, args.App)
	if err != nil {
		return nil, err
	}
	evidence, err := m.client.GetAppDebugRequestEvidence(ctx, args.App, args.RequestID)
	if err != nil {
		return nil, err
	}
	return m.requestResult(ctx, args, app, evidence.Request, &evidence)
}

func (m *management) requestDeployment(ctx context.Context, id, appID string) (string, error) {
	if id == "" {
		return "", nil // Unattributed journal entries are never assigned default scope.
	}
	if err := validateSegment(id, "deployment_id"); err != nil {
		return "", invalid("invalid_response", "invalid request deployment identity")
	}
	d, err := m.client.GetDeployment(ctx, id)
	if err != nil {
		return "", err
	}
	if d.ID != id || d.AppID != appID {
		return "", invalid("invalid_response", "request deployment belongs to another app")
	}
	// Diagnostic consent is explicitly app-wide. It does not authorize other
	// tools to inspect this deployment's environment.
	return d.Scope, nil
}

func (m *management) requestResult(ctx context.Context, args requestArgs, app api.AppResponse, request api.DebugTelemetryRequestItem, evidence *api.DebugRequestEvidenceResponse) (any, error) {
	if request.ID == "" && request.RequestID == "" {
		return nil, invalid("invalid_response", "native request response has no request identity")
	}
	scope, err := m.requestDeployment(ctx, request.DeploymentID, app.ID)
	if err != nil {
		return nil, err
	}
	scopes := map[string]string{request.DeploymentID: scope}
	if evidence != nil && validRequestDependencyComparison(*evidence) {
		previousID := evidence.DependencyComparison.PreviousDeploymentID
		previousScope, err := m.requestDeployment(ctx, previousID, app.ID)
		if err != nil {
			return nil, err
		}
		scopes[previousID] = previousScope
	}
	view := m.projectRequest(args, app.ID, scope, request)
	var output any = view
	if evidence != nil {
		output = m.projectRequestEvidence(view, *evidence, scopes)
	}
	return &guardedRead{value: output, check: func(ctx context.Context) error {
		for id, pinnedScope := range scopes {
			currentScope, err := m.requestDeployment(ctx, id, app.ID)
			if err != nil {
				return err
			}
			if currentScope != pinnedScope {
				return invalid("invalid_response", "request evidence deployment scope changed during inspection")
			}
		}
		current, err := m.requestApp(ctx, args.App)
		if err != nil {
			return err
		}
		if current.ID != app.ID {
			return invalid("request_access_denied", "app identity changed during request inspection")
		}
		return nil
	}}, nil
}
