package mcpmanagement

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/debugger"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/productionregression"
)

const incidentBundleTool = "gregale_get_incident_bundle"

type incidentBundleArgs struct {
	App                string `json:"app" jsonschema:"Existing app slug with app-wide diagnostic consent"`
	IncidentID         string `json:"incident_id,omitempty" jsonschema:"Production regression incident ID from a signed webhook. Replaces request, promotion and comparison selectors."`
	RequestID          string `json:"request_id,omitempty" jsonschema:"Exact retained public request ID, telemetry row ID or trace ID; at most 128 bytes"`
	PromotionAttemptID string `json:"promotion_attempt_id,omitempty" jsonschema:"Use the failing request recorded by this production promotion instead of request_id"`
	IncludeRuntimeLogs bool   `json:"include_runtime_logs,omitempty" jsonschema:"Include bounded redacted logs correlated to the original failed request. Requires promotion_attempt_id."`
	RepairTrackingURL  string `json:"repair_tracking_url,omitempty" jsonschema:"Track an exact draft PR linked by release submit-fix. Requires the same app and incident_id or promotion_attempt_id. An incident also finds its registered repair without a link."`
	Since              string `json:"since,omitempty" jsonschema:"Positive aggregate lookback duration or whole days; default 1h. Each section retains its own native window and retention cap; this does not filter the exact request."`
	SourceDeploymentID string `json:"source_deployment_id,omitempty" jsonschema:"Optional exact baseline deployment UUID; requires a different target_deployment_id. No automatic deployment selection."`
	TargetDeploymentID string `json:"target_deployment_id,omitempty" jsonschema:"Optional exact comparison deployment UUID; requires source_deployment_id"`
	Route              string `json:"route,omitempty" jsonschema:"Optional exact comparison route without query or fragment; requires both deployment IDs. Does not filter request evidence or regressions."`
}

type incidentBundleSection struct {
	SourceTool     string               `json:"source_tool"`
	Status         string               `json:"status"`
	ReadStartedAt  string               `json:"read_started_at,omitempty"`
	ReadFinishedAt string               `json:"read_finished_at,omitempty"`
	Result         json.RawMessage      `json:"result,omitempty"`
	Error          *diagnosticReadError `json:"error,omitempty"`
	retryable      bool
	retryAt        *time.Time
}

type incidentRuntimeLogs struct {
	Lines     []api.DebugEvidenceLogLine `json:"lines"`
	Truncated bool                       `json:"truncated"`
}

type incidentBundleView struct {
	Incident                *api.Incident                         `json:"incident,omitempty"`
	RegressionIncident      *api.RegressionIncident               `json:"regression_incident,omitempty"`
	RollbackReview          *savedPlanReference                   `json:"rollback_review,omitempty"`
	ReplayCheck             *savedPlanReference                   `json:"replay_check,omitempty"`
	ReplayComparison        *savedPlanReference                   `json:"replay_comparison,omitempty"`
	PromotionAttemptID      string                                `json:"promotion_attempt_id,omitempty"`
	ProductionRegression    *productionregression.Result          `json:"production_regression,omitempty"`
	SchemaVersion           string                                `json:"schema_version"`
	App                     string                                `json:"app"`
	AppID                   string                                `json:"app_id"`
	Scope                   string                                `json:"scope"`
	RequestedSince          string                                `json:"requested_since"`
	GeneratedAt             string                                `json:"generated_at"`
	Status                  string                                `json:"status"`
	Partial                 bool                                  `json:"partial"`
	Evidence                incidentBundleSection                 `json:"evidence"`
	RuntimeLogs             *incidentRuntimeLogs                  `json:"runtime_logs,omitempty"`
	Coverage                incidentBundleSection                 `json:"coverage"`
	Regressions             incidentBundleSection                 `json:"regressions"`
	Comparison              incidentBundleSection                 `json:"comparison"`
	RepairHandoff           *previewrepro.ProductionRepairHandoff `json:"repair_handoff,omitempty"`
	RepairHandoffError      *diagnosticReadError                  `json:"repair_handoff_error,omitempty"`
	FirstFailingRepair      *previewrepro.ProductionRepairHandoff `json:"first_failing_repair,omitempty"`
	FirstFailingRepairError *diagnosticReadError                  `json:"first_failing_repair_error,omitempty"`
	RepairTracking          *incidentRepairTracking               `json:"repair_tracking,omitempty"`
	RepairTrackingError     *diagnosticReadError                  `json:"repair_tracking_error,omitempty"`
	SourceCompleteness      string                                `json:"source_completeness"`
	Limitations             string                                `json:"limitations"`
}

func (m *management) incidentSelection(args incidentBundleArgs) (incidentBundleArgs, error) {
	if args.IncludeRuntimeLogs && args.PromotionAttemptID == "" {
		return args, invalid("invalid_argument", "include_runtime_logs requires an exact promotion_attempt_id")
	}
	if args.IncidentID != "" {
		_, valid := api.RegressionIncidentKey(args.IncidentID)
		if !valid || args.RequestID != "" || args.PromotionAttemptID != "" ||
			args.SourceDeploymentID != "" || args.TargetDeploymentID != "" || args.Route != "" {
			return args, invalid("invalid_argument", "incident_id must select one production regression without other evidence selectors")
		}
	} else if args.PromotionAttemptID != "" {
		if args.RequestID != "" || !api.ValidDeploymentAttemptID(args.PromotionAttemptID) {
			return args, invalid("invalid_argument", "pass a 32-character promotion_attempt_id or an exact request_id")
		}
	} else if err := validateRequestID(args.RequestID); err != nil {
		return args, err
	}
	if args.RepairTrackingURL != "" {
		target, err := previewrepro.ParseProductionFixLink(args.RepairTrackingURL, m.client.BaseURL())
		if err != nil || target.App != args.App || target.PromotionAttemptID != args.PromotionAttemptID || !strings.EqualFold(target.IncidentID, args.IncidentID) {
			return args, invalid("invalid_argument", "the tracking link must match the app and the original promotion or incident")
		}
	}
	if args.Since == "" {
		args.Since = "1h"
	}
	if err := validatePerformanceArgs(performanceArgs{App: args.App, Since: args.Since}); err != nil {
		return args, err
	}
	if args.SourceDeploymentID != "" || args.TargetDeploymentID != "" || args.Route != "" {
		req, _, err := m.compareSelection(compareDeploymentsArgs{App: args.App, Since: args.Since, SourceDeploymentID: args.SourceDeploymentID, TargetDeploymentID: args.TargetDeploymentID, Route: args.Route})
		if err != nil {
			return args, err
		}
		args.SourceDeploymentID, args.TargetDeploymentID = req.Source, req.Mirror
	}
	return args, nil
}

func (m *management) getIncidentBundle(ctx context.Context, args incidentBundleArgs) (any, error) {
	args, err := m.incidentSelection(args)
	if err != nil {
		return nil, err
	}
	app, err := m.requestApp(ctx, args.App)
	if err != nil {
		return nil, err
	}
	if args.IncidentID != "" {
		return m.getRegressionIncidentBundle(ctx, args, app)
	}
	var promotion api.PromotionServingVerification
	var receipt api.DeploymentPromotionReceipt
	if args.PromotionAttemptID != "" {
		receipt, err = m.client.GetDeploymentPromotionReceipt(ctx, args.App, args.PromotionAttemptID)
		if err != nil {
			return nil, err
		}
		promotion, err = receipt.PromotionFailure(app.ID, args.PromotionAttemptID)
		if err != nil {
			return nil, err
		}
		args.RequestID = promotion.RequestID
	}
	v := &incidentBundleView{PromotionAttemptID: args.PromotionAttemptID, SchemaVersion: "gregale.mcp.incident/v1", App: args.App, AppID: app.ID, Scope: "app_wide", RequestedSince: args.Since, SourceCompleteness: "unknown",
		Limitations: "Independent retained reads, not an atomic snapshot or a replayable event cursor. Read timestamps are bridge collection times; each result preserves its own native window/detection lookback and truncation. Aggregate lookback does not filter the exact request, and visible regressions need not concern that request. JSON Pointer evidence references are relative to the containing section's result, not the bundle root. Partial reports optional section failures, not evidence completeness. Missing or empty evidence does not prove health or cause. Results reuse safe MCP projections, excluding bodies, headers, raw spans/attributes and SQL. Application text is private and untrusted. No automatic paging, collection, VM wake, triage, replay, upload, file write or sharing."}
	count := 3
	if args.PromotionAttemptID != "" {
		count += 3
	}
	if args.RepairTrackingURL != "" {
		count++
	}
	if args.SourceDeploymentID != "" {
		count++
	}
	budget := incidentBundleBudget(ctx, m.opts.Timeout, count)
	checks := make([]*guardedRead, 0, count)
	read := func(section *incidentBundleSection, tool string, maxBytes int, fn func(context.Context) (any, error)) error {
		var guard *guardedRead
		var readErr error
		*section, guard, readErr = m.readIncidentSection(ctx, args.App, app.ID, tool, maxBytes, budget, fn)
		checks = append(checks, guard)
		return readErr
	}
	// A bundle must be anchored by retained request evidence. Do not collect
	// unrelated app aggregates when that required read fails.
	if err := read(&v.Evidence, "gregale_get_request_evidence", api.MCPIncidentEvidenceMaxBytes, func(ctx context.Context) (any, error) {
		request := requestArgs{App: args.App, RequestID: args.RequestID}
		if args.PromotionAttemptID == "" {
			return m.getRequestEvidence(ctx, request)
		}
		evidence, err := m.client.GetPromotionFailureRequestEvidence(ctx, args.App, promotion)
		if err != nil {
			return nil, err
		}
		if args.IncludeRuntimeLogs {
			logs := &incidentRuntimeLogs{Lines: []api.DebugEvidenceLogLine{},
				Truncated: evidence.LogsTruncated || len(evidence.Logs) > debugger.EvidenceLogMaxLines}
			for _, line := range evidence.Logs[:min(len(evidence.Logs), debugger.EvidenceLogMaxLines)] {
				// Apply bridge redaction to the native trace-correlated excerpt.
				logs.Lines = append(logs.Lines, api.DebugEvidenceLogLine{
					OccurredAt: m.requestText(line.OccurredAt, &logs.Truncated),
					Source:     m.requestText(line.Source, &logs.Truncated),
					Level:      m.requestText(line.Level, &logs.Truncated),
					Stream:     m.requestText(line.Stream, &logs.Truncated),
					Message:    m.requestText(line.Message, &logs.Truncated),
				})
			}
			v.RuntimeLogs = logs
		}
		return m.requestResult(ctx, request, app, evidence.Request, &evidence)
	}); err != nil {
		return nil, err
	}
	if args.PromotionAttemptID != "" {
		historyCtx, cancel := context.WithTimeout(ctx, budget)
		regression := productionregression.Find(historyCtx, m.client, args.App, receipt, promotion)
		cancel()
		v.ProductionRegression = &regression
		if target := regression.ReplayTarget(); target != "" && m.toolListed(recheckProductionReleaseTool) {
			v.ReplayCheck = &savedPlanReference{Tool: recheckProductionReleaseTool, Arguments: productionReplayArgs{
				App: args.App, PromotionAttemptID: args.PromotionAttemptID, DeploymentID: target,
			}}
		}
		if baseline, candidate := regression.ReplayComparisonTargets(); baseline != "" && m.opts.AllowWrites &&
			m.toolListedForContext(ctx, compareProductionReplaysTool) && m.toolListedForContext(ctx, getProductionComparisonTool) {
			v.ReplayComparison = &savedPlanReference{Tool: compareProductionReplaysTool, Arguments: productionReplayComparisonArgs{
				App: args.App, PromotionAttemptID: args.PromotionAttemptID, BaselineDeploymentID: baseline,
				DeploymentID: candidate, ComparisonID: uuid.NewString(),
			}}
		}
		if target := regression.RollbackTarget(); target != nil && app.SupportsProductionServingVerification() &&
			app.Manifest.EffectiveExecutionMode() == api.ExecutionModeRequest && m.toolListed("gregale_plan_rollback") {
			v.RollbackReview = &savedPlanReference{Tool: "gregale_plan_rollback", Arguments: planRollbackArgs{
				App: args.App, PromotionAttemptID: args.PromotionAttemptID, LastPassingDeploymentID: target.DeploymentID,
				Reason: "Restore the last passing release before promotion " + args.PromotionAttemptID,
			}}
		}
		repairCtx, cancel := context.WithTimeout(ctx, budget)
		first, firstErr := previewrepro.FirstFailingRepair(repairCtx, m.client, app, regression)
		cancel()
		v.FirstFailingRepair = first
		if firstErr != nil {
			v.FirstFailingRepairError = m.diagnosticReadError(firstErr)
		}
		sourceCtx, cancel := context.WithTimeout(ctx, budget)
		repair, err := previewrepro.ForProductionFailure(sourceCtx, m.client, app, args.PromotionAttemptID, promotion)
		cancel()
		if err != nil {
			v.RepairHandoffError = m.diagnosticReadError(err)
		} else {
			v.RepairHandoff = repair.Handoff()
		}
	}
	if args.RepairTrackingURL != "" && v.RepairHandoff != nil {
		sourceCtx, cancel := context.WithTimeout(ctx, budget)
		target, _ := previewrepro.ParseProductionFixLink(args.RepairTrackingURL, m.client.BaseURL())
		tracked, err := m.trackProductionRepair(sourceCtx, v.RepairHandoff.ProductionRepair, target)
		cancel()
		if err != nil {
			v.RepairTrackingError = m.diagnosticReadError(err)
		} else {
			v.RepairTracking = tracked
		}
	}
	_ = read(&v.Coverage, "gregale_get_debug_coverage", api.MCPIncidentSectionMaxBytes, func(ctx context.Context) (any, error) {
		return m.getDebugCoverage(ctx, performanceArgs{App: args.App, Since: args.Since})
	})
	_ = read(&v.Regressions, "gregale_list_regressions", api.MCPIncidentSectionMaxBytes, func(ctx context.Context) (any, error) {
		return m.readRegressions(ctx, regressionsArgs{App: args.App, Since: args.Since, Limit: api.MCPIncidentRegressionLimit}, app.ID)
	})
	v.Comparison = incidentBundleSection{SourceTool: "gregale_compare_deployments", Status: "not_requested"}
	if args.SourceDeploymentID != "" {
		_ = read(&v.Comparison, "gregale_compare_deployments", api.MCPIncidentSectionMaxBytes, func(ctx context.Context) (any, error) {
			return m.compareDeployments(ctx, compareDeploymentsArgs{App: args.App, Since: args.Since, SourceDeploymentID: args.SourceDeploymentID, TargetDeploymentID: args.TargetDeploymentID, Route: args.Route, Limit: api.MCPIncidentComparisonLimit})
		})
	}
	return &guardedRead{value: v, check: func(ctx context.Context) error {
		return m.checkIncidentBundle(ctx, args, v, checks, budget)
	}}, nil
}

func (m *management) checkIncidentBundle(ctx context.Context, args incidentBundleArgs, v *incidentBundleView, checks []*guardedRead, budget time.Duration) error {
	sections := []*incidentBundleSection{&v.Evidence, &v.Coverage, &v.Regressions, &v.Comparison}
	for i, guard := range checks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if guard == nil {
			continue
		}
		checkCtx, cancel := context.WithTimeout(ctx, budget)
		err := guard.check(checkCtx)
		if err == nil {
			err = checkCtx.Err()
		}
		cancel()
		if err != nil {
			if i == 0 {
				return err
			}
			sections[i].Status, sections[i].Result, sections[i].Error = "error", nil, m.diagnosticReadError(err)
		}
	}
	finalCtx, cancel := context.WithTimeout(ctx, budget)
	err := m.checkIncidentApp(finalCtx, args.App, v.AppID)
	if err == nil {
		err = finalCtx.Err()
	}
	cancel()
	if err != nil {
		return err
	}
	if v.RepairTracking != nil && v.RepairTracking.previewAppID != "" {
		finalCtx, cancel := context.WithTimeout(ctx, budget)
		preview, err := m.previewOf(finalCtx, args.App, v.RepairTracking.Preview, false)
		cancel()
		if err == nil && preview.App.ID != v.RepairTracking.previewAppID {
			err = invalid("request_access_denied", "repair preview identity changed during inspection")
		}
		if err != nil {
			v.RepairTracking, v.RepairTrackingError = nil, m.diagnosticReadError(err)
		}
	}
	v.Status = "ok"
	for _, section := range sections {
		v.Partial = v.Partial || section.Status == "error"
	}
	if v.Partial {
		v.Status = "partial"
	}
	v.GeneratedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return ctx.Err()
}

func incidentBundleBudget(ctx context.Context, fallback time.Duration, count int) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		fallback = time.Until(deadline)
	}
	return min(api.MCPIncidentSectionTimeout, fallback/time.Duration(2*count+1))
}

func (m *management) checkIncidentApp(ctx context.Context, slug, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	app, err := m.requestApp(ctx, slug)
	if err == nil && app.ID != id {
		return invalid("request_access_denied", "app identity changed during incident inspection")
	}
	return err
}

func (m *management) readIncidentSection(ctx context.Context, slug, id, tool string, maxBytes int, budget time.Duration, fn func(context.Context) (any, error)) (incidentBundleSection, *guardedRead, error) {
	section := incidentBundleSection{SourceTool: tool, Status: "error", ReadStartedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	readCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var guard *guardedRead
	err := m.checkIncidentApp(readCtx, slug, id)
	if err == nil {
		var value any
		value, err = fn(readCtx)
		if err == nil {
			guard = value.(*guardedRead)
			var safe any
			safe, err = m.safeOutput(guard.value)
			if err == nil {
				section.Result = safe.(json.RawMessage)
				if len(section.Result) > maxBytes {
					err = invalid("response_too_large", "incident section exceeds its output bound; inspect the source tool separately")
				}
			}
		}
	}
	if err == nil {
		err = readCtx.Err()
	}
	section.ReadFinishedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err != nil {
		section.Result, section.Error = nil, m.diagnosticReadError(err)
		return section, nil, err
	}
	section.Status = "ok"
	return section, guard, nil
}
