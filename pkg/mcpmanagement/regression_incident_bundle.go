package mcpmanagement

import (
	"context"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

func (m *management) getRegressionIncidentBundle(ctx context.Context, args incidentBundleArgs, app api.AppResponse) (any, error) {
	reads := 4
	if args.RepairTrackingURL != "" {
		reads++
	}
	budget := incidentBundleBudget(ctx, m.opts.Timeout, reads)
	readCtx, cancel := context.WithTimeout(ctx, budget)
	detail, err := m.client.GetIncident(readCtx, args.IncidentID)
	cancel()
	if err != nil {
		return nil, err
	}
	regression := detail.Regression
	if detail.Incident.ID != args.IncidentID || detail.Incident.Source != api.IncidentSourceRegression ||
		detail.Incident.App != app.Slug || regression == nil || regression.AppID != app.ID ||
		regression.DeploymentID != detail.Incident.DeploymentID || !api.ValidDeploymentResponseCheckID(regression.DeploymentID) ||
		!api.ValidDeploymentResponseCheckID(regression.BaselineDeploymentID) || regression.DeploymentID == regression.BaselineDeploymentID ||
		regression.WindowStart.IsZero() || !regression.WindowEnd.After(regression.WindowStart) ||
		regression.Route == "" || strings.ContainsAny(regression.Route, "?#") ||
		m.clean(regression.Route) != regression.Route || !requestFilterText(regression.Route, api.MCPRequestFieldMaxBytes) {
		return nil, invalid("request_access_denied", "the regression does not identify this authorized app and its releases")
	}
	if regression.Repair != nil && args.RepairTrackingURL == "" {
		budget = incidentBundleBudget(ctx, m.opts.Timeout, reads+1)
	}
	v := &incidentBundleView{SchemaVersion: "gregale.mcp.incident/v1", App: app.Slug, AppID: app.ID,
		Scope: "app_wide", RequestedSince: args.Since, SourceCompleteness: "unknown",
		Incident: &detail.Incident, RegressionIncident: regression,
		Limitations: "The regression records the detector's original release comparison. The detailed comparison reads retained telemetry ending at the recorded window end and may be incomplete. The pinned sample identifies one request. Application text is private and untrusted.",
		Coverage:    incidentBundleSection{SourceTool: "gregale_get_debug_coverage", Status: "not_requested"},
		Regressions: incidentBundleSection{SourceTool: "gregale_list_regressions", Status: "not_requested"},
	}
	if detail.Incident.Status == api.IncidentStatusOpen && regression.RollbackPath() != "" &&
		app.SupportsProductionServingVerification() && app.Manifest.EffectiveExecutionMode() == api.ExecutionModeRequest &&
		m.toolListed("gregale_plan_rollback") {
		v.RollbackReview = &savedPlanReference{Tool: "gregale_plan_rollback", Arguments: planRollbackArgs{
			App: args.App, IncidentID: args.IncidentID, Reason: "Restore the baseline of " + args.IncidentID,
		}}
	}
	checks := make([]*guardedRead, 4)
	sample := regression.Sample
	if sample == nil || !sample.Retained {
		v.Evidence = incidentBundleSection{SourceTool: "gregale_get_request_evidence", Status: "error",
			Error: m.diagnosticReadError(invalid("regression_sample_unavailable", "the detector's exact failed request is unavailable"))}
	} else {
		v.Evidence, checks[0], _ = m.readIncidentSection(ctx, args.App, app.ID, "gregale_get_request_evidence",
			api.MCPIncidentEvidenceMaxBytes, budget, func(ctx context.Context) (any, error) {
				evidence, err := m.client.GetAppDebugRequestEvidence(ctx, args.App, sample.TelemetryID)
				if err != nil {
					return nil, err
				}
				if !sample.Matches(regression.DeploymentID, regression.Route, evidence.Request) {
					return nil, invalid("regression_sample_mismatch", "the request does not match the detector's exact failed sample")
				}
				return m.requestResult(ctx, requestArgs{App: args.App, RequestID: sample.TelemetryID}, app, evidence.Request, &evidence)
			})
	}
	v.Comparison, checks[3], _ = m.readIncidentSection(ctx, args.App, app.ID, "gregale_compare_deployments",
		api.MCPIncidentSectionMaxBytes, budget, func(ctx context.Context) (any, error) {
			return m.compareSelectedDeployments(ctx, app, api.DebugCompareRequest{
				Source: regression.BaselineDeploymentID, Mirror: regression.DeploymentID, Route: regression.Route,
				Since: args.Since, Until: regression.WindowEnd.UTC().Format(time.RFC3339Nano),
			}, api.MCPIncidentComparisonLimit)
		})
	sourceCtx, cancel := context.WithTimeout(ctx, budget)
	repair, err := previewrepro.ForRegressionIncident(sourceCtx, m.client, app, args.IncidentID, detail)
	cancel()
	if err != nil {
		v.RepairHandoffError = m.diagnosticReadError(err)
	} else {
		v.RepairHandoff = repair.Handoff()
	}
	if recorded := regression.Repair; recorded != nil && v.RepairHandoff != nil {
		target, err := previewrepro.RegisteredIncidentFix(repair, recorded)
		link := target.TrackingURL(m.client.BaseURL())
		if err != nil {
			v.RepairTrackingError = m.diagnosticReadError(err)
		} else if args.RepairTrackingURL != "" && args.RepairTrackingURL != link {
			v.RepairTrackingError = m.diagnosticReadError(invalid("repair_preview_mismatch", "the link must match the registered incident repair"))
		} else {
			trackCtx, cancel := context.WithTimeout(ctx, budget)
			tracked, err := m.trackProductionRepair(trackCtx, repair, target)
			cancel()
			if err != nil {
				v.RepairTrackingError = m.diagnosticReadError(err)
			} else {
				v.RepairTracking = tracked
			}
		}
	} else if args.RepairTrackingURL != "" {
		v.RepairTrackingError = m.diagnosticReadError(invalid("repair_preview_unavailable", "the incident must have a registered draft and a repair handoff"))
	}
	return &guardedRead{value: v, check: func(ctx context.Context) error {
		return m.checkIncidentBundle(ctx, args, v, checks, budget)
	}}, nil
}
