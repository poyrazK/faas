package mcpmanagement

import (
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// Derive hypotheses only from the verified, projected evidence in this
// bundle. No additional diagnostics or application-controlled instructions.
type incidentDiagnosis struct {
	Status             string             `json:"status"`
	Symptom            string             `json:"symptom"`
	ReleaseRelation    string             `json:"release_relation"`
	Hypothesis         string             `json:"hypothesis,omitempty"`
	Confidence         string             `json:"confidence,omitempty"`
	Counterevidence    []string           `json:"counterevidence,omitempty"`
	RollbackAssessment rollbackAssessment `json:"rollback_assessment"`
	Summary            string             `json:"summary"`
	Evidence           []string           `json:"evidence"`
	Limitations        []string           `json:"limitations,omitempty"`
	Next               *Recovery          `json:"next,omitempty"`
}

// A comparison can justify reviewing a prior release. Only the separate
// checked plan can establish target eligibility and accept an approved apply.
type rollbackAssessment struct {
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

func diagnoseIncident(bundle *scopedIncidentBundle) *incidentDiagnosis {
	d := incidentFindings(bundle)
	if d != nil {
		d.RollbackAssessment = assessIncidentRollback(bundle, d.ReleaseRelation)
		if d.Hypothesis != "" {
			d.Confidence = "limited"
		}
		if bundle.Route != nil && bundle.Route.Postgres != nil {
			d.assessPostgres(bundle.Route.Postgres)
		}
		if bundle.Route != nil && bundle.Route.Runtime != nil && d.Symptom == "route_5xx" {
			d.assessRuntime(bundle.Route)
		}
	}
	return d
}

func assessIncidentRollback(bundle *scopedIncidentBundle, relation string) rollbackAssessment {
	unknown := rollbackAssessment{"insufficient_evidence", "There is no comparable release baseline. Inspect the failing workload before proposing a rollback."}
	switch relation {
	case "failed_candidate":
		return rollbackAssessment{"inspect_failed_candidate", "Check which release is serving. A failed candidate may never have received traffic."}
	case "same_release":
		return rollbackAssessment{"investigate_same_release", "Latency rose on the same deployment. Inspect the request timings and traffic mix first."}
	case "across_releases":
		l := bundle.VerificationBaseline.Latency
		route := bundle.Route.Latency
		if l.Before.DeploymentID == "" || l.Regressed.DeploymentID == "" || l.Before.DeploymentID == l.Regressed.DeploymentID ||
			l.Before.DeploymentID != route.Baseline.DeploymentID || l.Regressed.DeploymentID != route.Current.DeploymentID {
			return unknown
		}
		return rollbackAssessment{"review_previous_release", "The slowdown spans two releases. Compare like request groups and check the previous release before proposing a rollback."}
	}
	if bundle.Route == nil || bundle.Route.RolloutComparison == nil {
		return unknown
	}
	c := bundle.Route.RolloutComparison
	if relation == "unknown" || c.Before == nil || c.After == nil {
		// Only include the server's fixed explanation of an inconclusive result.
		if c.Reason == "insufficient_traffic" || c.Reason == "insufficient_error_samples" {
			unknown.Summary = "The rollout windows have too little evidence to assess a rollback. Inspect more traffic first."
		}
		return unknown
	}
	// Compare the two verified rollout windows, not the later detection window.
	before, after := c.Before, c.After
	counts := fmt.Sprintf("Route 5xx affected %d of %d requests before rollout and %d of %d just after. ",
		before.ServerErrors, before.RequestCount, after.ServerErrors, after.RequestCount)
	switch relation {
	case "crossed_threshold_after_rollout":
		return rollbackAssessment{"review_previous_release", counts + "Review the diff and prior release safety. Timing cannot prove cause."}
	case "already_failing":
		return rollbackAssessment{"previous_release_also_failing", counts + "The previous release also met the threshold. Restoring it may leave the failure in place."}
	case "initially_below_threshold":
		return rollbackAssessment{"investigate_later_change", counts + "The first post-rollout window was below threshold. Investigate what changed before the later failure."}
	default:
		return unknown
	}
}

func incidentFindings(bundle *scopedIncidentBundle) *incidentDiagnosis {
	d := &incidentDiagnosis{Status: "symptom_only", ReleaseRelation: "unknown", Next: bundle.Recovery}
	if bundle.Triage.Code == api.AppHealthTriageFailedRelease {
		d.Symptom, d.ReleaseRelation, d.Evidence = "failed_release", "failed_candidate", []string{"/triage"}
		d.Summary = "Health reported a failed candidate. Check the exact deployment before attributing a serving failure to it."
		var release scopedIncidentRelease
		if (bundle.Evidence.Status == "ok" || bundle.Evidence.Status == "partial") &&
			json.Unmarshal(bundle.Evidence.Result, &release) == nil && release.Status == "failed" && release.StageKnown {
			d.Status = "stage_identified"
			d.Summary = "The failed candidate has a recorded failure stage. Inspect its build output for the underlying error."
			d.Evidence = append(d.Evidence, "/evidence/result/failure_stage")
		}
		return d
	}
	baseline := bundle.VerificationBaseline
	if baseline == nil {
		return nil
	}
	if baseline.Latency != nil {
		if bundle.Route == nil || bundle.Route.Latency == nil {
			return nil
		}
		d.diagnoseLatency(bundle.Route.Latency)
		return d
	}
	o := baseline.Observation
	if o == nil {
		return nil
	}
	d.Symptom, d.Evidence = "app_5xx", []string{"/verification_baseline/observation"}
	d.Summary = fmt.Sprintf("Observed %d server errors in %d requests. The counts alone cannot explain the failures.", o.ServerErrors, o.RequestCount)
	if route := bundle.Route; route != nil {
		d.Symptom = "route_5xx"
		d.diagnoseFailures(route, o.ServingDeploymentIDs)
	}
	return d
}

// A stale comparison must not promote either a driver change or a rollback.
func (c *RouteRolloutComparison) matchesServingRelease(serving []string) bool {
	return c != nil && c.Reason == "" && len(serving) == 1 && serving[0] != "" && serving[0] == c.DeploymentID &&
		c.Before != nil && c.After != nil && c.Before.DeploymentID != "" && c.Before.DeploymentID != c.DeploymentID &&
		c.After.DeploymentID == c.DeploymentID
}

func (d *incidentDiagnosis) diagnoseFailures(route *RouteIncident, serving []string) {
	comparison := route.RolloutComparison
	if comparison != nil {
		d.Evidence = append(d.Evidence, "/route/rollout_comparison")
	}
	if comparison.matchesServingRelease(serving) {
		switch comparison.Status {
		case "worsened":
			d.ReleaseRelation = "crossed_threshold_after_rollout"
			d.Limitations = append(d.Limitations, "Timing cannot prove the release caused this.")
			if diff := comparison.ReleaseDiff; diff != nil && diff.Compare != nil {
				d.Next = diff.Compare
			}
		case "already_failing":
			d.ReleaseRelation = "already_failing"
			d.Limitations = append(d.Limitations, "The previous release also crossed the error threshold. Restoring it may leave the failure in place.")
		case "post_rollout_below_threshold":
			d.ReleaseRelation = "initially_below_threshold"
			d.Limitations = append(d.Limitations, "The first full window after rollout was below threshold. Investigate what changed later.")
		}
	}
	if d.ReleaseRelation == "unknown" {
		d.Limitations = append(d.Limitations, "Comparable rollout windows are unavailable.")
	}
	lead := route.InvestigationLead
	if lead == nil {
		return
	}
	d.Evidence = append(d.Evidence, "/route/investigation_lead")
	if lead.Inspect != nil {
		d.Next = lead.Inspect
	}
	if lead.Signal == nil {
		d.Summary = lead.Summary
		return
	}
	signal := lead.Signal
	if lead.Incomplete || lead.Mixed {
		d.Limitations = append(d.Limitations, "The retained sample has gaps or multiple failure signals.")
	}
	if signal.RequestCount < 2 || signal.RequestCount <= lead.SampleCount/2 || signal.RequestCount > lead.ExaminedCount || lead.ExaminedCount > lead.SampleCount {
		d.Summary = "The sampled failures do not establish a repeated majority signal. Inspect individual requests before attributing a cause."
		return
	}
	support, shared := pairedRouteSignalSummary(*signal, route.RequestComparison)
	if support != "" {
		d.Evidence = append(d.Evidence, "/route/request_comparison")
		if shared {
			d.Counterevidence = append(d.Counterevidence, "A matched successful request recorded the same failure signal.")
			d.Summary = fmt.Sprintf("%s appeared in %d of %d sampled failures.", signal.Label, signal.RequestCount, lead.SampleCount) + support
			d.Limitations = append(d.Limitations, "This signal alone does not distinguish the failure from a successful request.")
			return
		}
	}
	d.Status, d.Hypothesis = "hypothesis", signal.Code
	d.Summary = fmt.Sprintf("%s appeared in %d of %d sampled failures. Inspect the representative request.", signal.Label, signal.RequestCount, lead.SampleCount)
	if lead.Code == "postgresql_driver_change" && d.ReleaseRelation == "crossed_threshold_after_rollout" &&
		lead.DriverChange != nil && lead.Compare != nil && (signal.Code == "postgresql_error" || signal.Code == "postgresql_timeout") {
		d.Hypothesis, d.Next = lead.Code, lead.Compare
		d.Summary = fmt.Sprintf("%s appeared in %d of %d sampled failures alongside a driver change and a new 5xx regression. Compare the driver versions and inspect the failed request.", signal.Label, signal.RequestCount, lead.SampleCount)
		d.Evidence = append(d.Evidence, "/route/investigation_lead/driver_change")
	}
	d.Summary += support
}

func (d *incidentDiagnosis) diagnoseLatency(latency *RouteLatencyIncident) {
	d.Symptom, d.Evidence = "route_latency", []string{"/route/latency/baseline", "/route/latency/current"}
	d.Summary = fmt.Sprintf("Route p95 rose from %d ms to %d ms. The aggregate alone cannot identify a slow component.", latency.Baseline.P95MS, latency.Current.P95MS)
	if latency.BaselineBasis == "before_rollout" {
		d.ReleaseRelation = "across_releases"
		d.Limitations = append(d.Limitations, "The comparison spans releases. Workload changes can also affect p95.")
		if diff := latency.ReleaseDiff; diff != nil {
			d.Next = diff.Compare
		}
	} else {
		d.ReleaseRelation = "same_release"
		d.Limitations = append(d.Limitations, "Both windows measured the same deployment.")
	}
	if sample := latency.Sample; sample != nil && sample.Inspect != nil {
		d.Next = sample.Inspect
	}
	if group := latency.StartupBreakdown; group != nil {
		// Compare like populations. An aggregate increase alone cannot
		// distinguish a slower cold start from a change in traffic mix.
		warm, cold := group.Warm, group.ColdStart
		regressed := func(c RouteLatencyStartupCohort) bool {
			return assessRecoveryLatencyCohort(c.Baseline, c.Current).Verdict == "still_failing"
		}
		warmSlow, coldSlow := regressed(warm), regressed(cold)
		if latency.StartupGroup != "" || warmSlow != coldSlow {
			selected, name := warm, "warm"
			if latency.StartupGroup == "cold-start" || latency.StartupGroup == "" && coldSlow {
				selected, name = cold, "cold-start"
				if group.Wake != nil && group.Wake.Timeline != nil {
					d.Next = group.Wake.Timeline
				}
			}
			if regressed(selected) {
				d.Status, d.Hypothesis = "hypothesis", "warm_latency"
				if name == "cold-start" {
					d.Hypothesis = "cold_start_latency"
				}
				d.Summary = fmt.Sprintf("For %s requests, p95 rose from %d ms to %d ms. Compare request timings within this group.", name, *selected.Baseline.P95MS, *selected.Current.P95MS)
				d.Evidence = append(d.Evidence, "/route/latency/startup_breakdown")
				if pair := latency.BaselineComparison; pair != nil && pair.Status == "available" && pair.Dependency != nil &&
					pair.BaselineDeploymentID == latency.Baseline.DeploymentID && pair.RegressedDeploymentID == latency.Current.DeploymentID &&
					pair.Dependency.RegressedMS > pair.Dependency.BaselineMS {
					d.Evidence = append(d.Evidence, "/route/latency/baseline_comparison/dependency")
					d.Summary += fmt.Sprintf(" A matched dependency group took %.1f ms in the baseline request and %.1f ms in the slower request.", pair.Dependency.BaselineMS, pair.Dependency.RegressedMS)
					d.Limitations = append(d.Limitations, "One request pair cannot explain the entire group's regression.")
				}
				return
			}
		}
	}
	if pair := latency.Comparison; pair != nil && pair.Status == "available" && pair.Dependency != nil &&
		pair.Dependency.SlowMS > pair.Dependency.FasterMS {
		d.Status, d.Hypothesis = "hypothesis", "dependency_latency"
		d.Summary = fmt.Sprintf("The same dependency group took %.1f ms on the slow request and %.1f ms on a faster peer. Inspect the slow request.", pair.Dependency.SlowMS, pair.Dependency.FasterMS)
		d.Evidence = append(d.Evidence, "/route/latency/comparison/dependency")
		d.Limitations = append(d.Limitations, "One pair cannot establish the cause of a route-wide regression.")
	}
}
