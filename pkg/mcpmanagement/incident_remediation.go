package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

// The actions are ranked alternatives. Verification
// is shared so the original baseline never needs copying into the tool result.
type incidentRemediation struct {
	RankedActions     []incidentAction            `json:"ranked_actions"`
	VerifyAfterChange *incidentActionVerification `json:"verify_after_change,omitempty"`
}

type incidentAction struct {
	Rank                int            `json:"rank"`
	Code                string         `json:"code"`
	Risk                string         `json:"risk"`
	Impact              string         `json:"expected_impact"`
	Cost                string         `json:"cost"`
	Evidence            []string       `json:"evidence"`
	Counterevidence     []string       `json:"counterevidence,omitempty"`
	Prerequisites       string         `json:"prerequisites,omitempty"`
	Status              string         `json:"status"`
	Tool                string         `json:"tool"`
	Arguments           map[string]any `json:"arguments"`
	RequiredInputs      []string       `json:"required_inputs,omitempty"`
	ApprovalBeforeApply bool           `json:"approval_required_before_apply,omitempty"`
}

type incidentActionVerification struct {
	reviewToolInputs
	BaselineFrom string `json:"baseline_from"`
	Success      string `json:"success"`
}

func incidentScopeArguments(a appArgs) map[string]any {
	args := map[string]any{"app": a.App}
	if a.Environment != "" {
		args["project"], args["environment"] = a.Project, a.Environment
	}
	return args
}

// Run inside the final identity guard. All inputs come from the just-checked
// bundle and the selected catalog. Do not execute a tool or save a plan here.
func (m *management) rankIncidentActions(ctx context.Context, b *scopedIncidentBundle, a appArgs, protected, compact bool) *incidentRemediation {
	d, r := b.Diagnosis, b.Route
	if d == nil || a.App != b.App || normalizedScope(a.Environment) != b.Scope || (a.Project == "") != (a.Environment == "") {
		return nil
	}
	out := &incidentRemediation{}
	allowed := func(tool string) bool {
		return m.toolNames[tool] && !m.toolWrites[tool] && m.toolListedForContext(ctx, tool)
	}
	add := func(action incidentAction) {
		if !allowed(action.Tool) || len(out.RankedActions) >= 3 {
			return
		}
		for _, prev := range out.RankedActions {
			if prev.Tool == action.Tool {
				return
			}
		}
		action.Rank = len(out.RankedActions) + 1
		action.Status = "available"
		if m.visibleTool(ctx, action.Tool) == nil {
			action.Status = "find_tool"
		}
		if action.Risk == "" {
			action.Risk, action.Cost = "low", "Read only"
		}
		if len(action.Evidence) == 0 {
			action.Evidence = d.Evidence
		}
		if len(d.Counterevidence) > 0 {
			action.Counterevidence = []string{"/diagnosis/counterevidence"}
		}
		out.RankedActions = append(out.RankedActions, action)
	}
	inspect := func(next *Recovery) {
		if x := incidentInspection(d, r, next); x.Tool != "" {
			if x.Code == "inspect_memory" && a.Environment == "production" {
				x.Impact += " Production RAM changes require a separate review of unscoped app settings."
			}
			add(x)
		}
	}
	canRead := m.requestReadAllowed(a.App, b.AppID)
	refresh := func() {
		if canRead && b.Freshness != nil && b.Freshness.Status == "expired" {
			if next := b.currentRouteCapture(a, compact); next != nil && allowed(next.Tool) {
				add(incidentAction{Code: "refresh_incident", Tool: next.Tool, Arguments: next.Arguments,
					Impact: "Recheck this route on the same releases before considering a change. Keep the original verification baseline."})
				return
			}
		}
		if canRead && allowed(scanIncidentSignalsTool) && d.Symptom != "failed_release" {
			add(incidentAction{Code: "refresh_incident", Tool: scanIncidentSignalsTool, Arguments: incidentScopeArguments(a),
				Impact: "Check the next closed window for a current finding before proposing a change."})
		} else {
			add(incidentAction{Code: "inspect_health", Tool: "gregale_get_health", Arguments: incidentScopeArguments(a),
				Impact: "Recheck the current serving workload and deployment status."})
		}
	}
	baseline := b.VerificationBaseline
	stale := b.RequestWindow != nil && (b.Freshness == nil || b.Freshness.Status != "current")
	if !stale && canRead && baseline != nil && allowed("gregale_verify_incident_recovery") {
		out.VerifyAfterChange = m.incidentActionVerification(ctx, a, b)
	}
	eligible := out.VerifyAfterChange != nil && !protected && m.incidentChangeScope(a, b) &&
		len(d.Counterevidence) == 0 && (r == nil || r.InvestigationLead == nil || !r.InvestigationLead.Mixed)
	switch {
	case d.Symptom == "failed_release":
		inspect(d.Next)
	case !canRead || stale:
		refresh()
	case r == nil:
		inspect(d.Next)
	case r.Postgres != nil && r.Postgres.Status == "correlated":
		inspect(d.Next)
		if r.Runtime != nil && r.Runtime.Status == "correlated" {
			inspect(r.Runtime.next)
		}
	case r.Runtime != nil && r.Runtime.Status == "correlated":
		// The native settings API rejects a named production write. Never
		// silently switch a scoped incident to unscoped write authority.
		if eligible && a.Environment != "production" && baseline.Observation != nil &&
			len(baseline.Observation.ServingDeploymentIDs) == 1 && validServingDeploymentIDs(baseline.Observation.ServingDeploymentIDs) &&
			d.Hypothesis == "workload_oom" && d.Confidence == "moderate" &&
			r.Postgres == nil && r.Runtime.OOMInstances >= 2 && r.Runtime.OOMRequests > r.Runtime.SampleCount/2 {
			args := incidentScopeArguments(a)
			args["expected_app_id"] = b.AppID
			args["expected_current_deployment_id"] = baseline.Observation.ServingDeploymentIDs[0]
			if a.Environment != "" {
				args["expected_environment_id"] = b.EnvironmentID
			}
			add(incidentAction{Code: "review_memory", Tool: "gregale_plan_scale", Arguments: args,
				RequiredInputs: []string{"ram_mb", "reason"}, ApprovalBeforeApply: true, Risk: "medium",
				Impact: "Review raising the RAM limit to prevent OOM kills.",
				Cost:   "More RAM may cost more.", Evidence: []string{"/route/runtime", "/request_window"},
				Prerequisites: "Size RAM from usage, growth, current limits and budget."})
		}
		inspect(d.Next)
	default:
		review := b.RollbackReview
		var diff *RouteReleaseDiff
		if r.Latency != nil {
			diff = r.Latency.ReleaseDiff
		} else if r.RolloutComparison != nil {
			diff = r.RolloutComparison.ReleaseDiff
		}
		changed := d.RollbackAssessment.Status == "review_previous_release"
		config := changed && r.VariablesChanged
		if config {
			add(incidentAction{Code: "inspect_configuration", Tool: "gregale_list_config_history", Arguments: incidentScopeArguments(a),
				Impact:   "Check which variable revision changed. A release rollback may leave current variables in place.",
				Evidence: []string{"/route/variables_changed", "/diagnosis/rollback_assessment"}})
		}
		// A separate comparison is needed before attributing a driver or
		// configuration change. A weak or shared signal cannot justify a plan.
		if eligible && changed && review != nil && !config && d.Hypothesis != "postgresql_driver_change" &&
			r.Postgres == nil && r.Runtime == nil &&
			b.executionMode == api.ExecutionModeRequest && baseline.failingDeployment() != "" && allowed("gregale_plan_rollback") {
			args := map[string]any{}
			for k, v := range review.PinnedArguments {
				args[k] = v
			}
			add(incidentAction{Code: "review_rollback", Tool: "gregale_plan_rollback", Arguments: args, RequiredInputs: review.RequiredInputs,
				ApprovalBeforeApply: true, Risk: "medium", Cost: "May interrupt traffic or revert unrelated fixes.",
				Impact:        "Review restoring a previous release to reverse a possible rollout regression.",
				Prerequisites: "Confirm target health and compatibility with current data and configuration.",
				Evidence:      []string{"/diagnosis/rollback_assessment", "/rollback_review"}})
			out.VerifyAfterChange.RequiredInputs = []string{"baseline", "rollback_plan_id"}
		}
		inspect(d.Next)
		if changed && diff != nil {
			inspect(diff.Compare)
		}
	}
	if len(out.RankedActions) == 0 {
		refresh()
	}
	if len(out.RankedActions) == 0 {
		return nil
	}
	return out
}

// Access to a read-only diagnosis does not imply permission to change its
// target. Named grants bind both the app and its registered environment.
func (m *management) incidentChangeScope(a appArgs, b *scopedIncidentBundle) bool {
	if a.Environment == "" {
		return b.EnvironmentID == "" && m.defaultAccess(true) == nil
	}
	if b.EnvironmentID == "" || b.ProjectID == "" {
		return false
	}
	if m.opts.Environments == nil {
		return true
	}
	g, ok := m.opts.Environments.Named[a.Project+"/"+a.Environment]
	return ok && g.Write && g.EnvironmentID == b.EnvironmentID && g.ProjectID == b.ProjectID && g.Apps[a.App] == b.AppID
}

func incidentInspection(d *incidentDiagnosis, r *RouteIncident, next *Recovery) incidentAction {
	if next == nil || next.Action != "inspect" {
		return incidentAction{}
	}
	// Only these bridge-built diagnostic reads can be forwarded. A request,
	// release summary or application log can never name an action.
	x := incidentAction{Tool: next.Tool, Arguments: next.Arguments}
	switch next.Tool {
	case postgresIncidentTool:
		x.Code, x.Impact = "inspect_database", "Check connection usage and lock waits before changing pool or replica settings."
		if d.Hypothesis == "postgresql_lock_contention" {
			x.Impact = "Check blocked transactions and lock waits before changing capacity."
		}
	case "gregale_get_request_evidence":
		x.Code, x.Impact = "inspect_request", "Inspect the retained failure and compare its timings with successful requests."
		switch {
		case r != nil && r.Runtime != nil && r.Runtime.Status == "correlated" && r.Runtime.Reason == "workload_oom":
			x.Code, x.Impact = "inspect_memory", "Check instance concurrency and RAM growth."
		case r != nil && r.Runtime != nil && r.Runtime.Status == "correlated" && r.Runtime.Reason == "liveness_teardown":
			x.Code, x.Impact = "inspect_liveness", "Compare the failure timeline with probe behavior before considering a restart."
		case d.Symptom == "route_latency":
			x.Code, x.Impact = "inspect_latency", "Compare slow and faster requests in the same startup group."
		}
	case releaseDiffTool:
		x.Code, x.Impact = "compare_releases", "Check the exact release pair for changes that explain the regression."
	case "gregale_get_wake_timeline":
		x.Code, x.Impact = "inspect_wake", "Check which startup phase contributed to the delay."
	case "gregale_get_deployment":
		x.Code, x.Impact = "inspect_build", "Inspect the failed candidate before changing the serving release."
	default:
		return incidentAction{}
	}
	return x
}

func (m *management) incidentActionVerification(ctx context.Context, a appArgs, b *scopedIncidentBundle) *incidentActionVerification {
	baseline := b.VerificationBaseline
	if _, err := m.prepareRecoveryBaseline(a, *baseline, b.GeneratedAt); err != nil {
		return nil
	}
	pinned := map[string]string{"app": a.App}
	if a.Environment != "" {
		pinned["project"], pinned["environment"] = a.Project, a.Environment
	}
	success := "Require recovery over a full window with enough traffic."
	if baseline.Latency != nil {
		success = "Confirm p95 recovery for the same route and captured startup group."
	}
	return &incidentActionVerification{reviewToolInputs: m.reviewInputs(ctx, "gregale_verify_incident_recovery", pinned, "baseline", "after"),
		BaselineFrom: "/verification_baseline", Success: success}
}
