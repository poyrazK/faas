package mcpmanagement

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// ScopedIncidentBundleSchema identifies a scoped debugger capture.
const ScopedIncidentBundleSchema = "gregale.debug.scoped-incident/v1"

// RecoveryVerificationSchema is the shared CLI and MCP verification format.
const RecoveryVerificationSchema = "gregale.debug.recovery/v1"

const recoveryRolloutPollInterval = 30 * time.Second
const recoveryRolloutReadTemporarilyUnavailable = "serving_deployment_temporarily_unavailable"

type recoveryObservation struct {
	ServingDeploymentIDs []string  `json:"serving_deployment_ids"`
	EvaluatedAt          time.Time `json:"evaluated_at"`
	MetricsAsOf          time.Time `json:"metrics_as_of"`
	WindowSeconds        int       `json:"window_seconds"`
	RequestCount         int64     `json:"request_count"`
	ServerErrors         int64     `json:"server_errors"`
	ErrorRatePct         *float64  `json:"error_rate_pct,omitempty"`
}

type recoveryBaseline struct {
	App           string                   `json:"app"`
	AppID         string                   `json:"app_id"`
	Scope         string                   `json:"scope"`
	ProjectID     string                   `json:"project_id,omitempty"`
	EnvironmentID string                   `json:"environment_id,omitempty"`
	Observation   *recoveryObservation     `json:"observation,omitempty"`
	Route         *recoveryRouteBaseline   `json:"route,omitempty"`
	Latency       *recoveryLatencyBaseline `json:"latency,omitempty"`
}

type verifyRecoveryArgs struct {
	appArgs
	Baseline            recoveryBaseline          `json:"baseline" jsonschema:"Copy verification_baseline unchanged from the scoped incident bundle."`
	CheckRecurrence     bool                      `json:"check_recurrence,omitempty" jsonschema:"Check a failing route against the preceding post-change window."`
	After               string                    `json:"after,omitempty" jsonschema:"Change completion in RFC3339. Omit for rollback or rollout completion."`
	RollbackOperationID string                    `json:"rollback_operation_id,omitempty" jsonschema:"Rollback UUID instead of after or rollback_plan_id."`
	RollbackPlanID      string                    `json:"rollback_plan_id,omitempty" jsonschema:"Attempted default request rollback on this connection. Omit other change sources."`
	StartupGroup        string                    `json:"startup_group,omitempty" jsonschema:"Latency group, warm or cold-start. Defaults to captured group."`
	ExpectedRollout     *RecoveryRolloutReference `json:"expected_rollout,omitempty" jsonschema:"Retry with next.arguments. Omit after and rollback_operation_id."`
}

type recoveryChange struct {
	At           time.Time `json:"at"`
	Basis        string    `json:"basis"`
	DeploymentID string    `json:"deployment_id,omitempty"`
	servingSince *time.Time
}

func (c *recoveryChange) appObservationAfter() time.Time {
	if c.servingSince != nil && c.servingSince.After(c.At) {
		return c.servingSince.UTC()
	}
	return c.At
}

// RecoveryChangeDetection records why the serving rollout could not establish a change time.
type RecoveryChangeDetection struct {
	Reason               string   `json:"reason"`
	Summary              string   `json:"summary"`
	ServingDeploymentIDs []string `json:"serving_deployment_ids,omitempty"`
	DeploymentID         string   `json:"deployment_id,omitempty"`
	AwaitingCompletion   bool     `json:"awaiting_completion,omitempty"`
}

// RecoveryRolloutReplacement records scoped serving candidates after a tracked rollout stops.
type RecoveryRolloutReplacement struct {
	PreviousDeploymentID   string   `json:"previous_deployment_id"`
	CandidateDeploymentIDs []string `json:"candidate_deployment_ids,omitempty"`
}

// DeploymentToInspect returns a confirmed deployment whose rollout needs inspection.
func (d *RecoveryChangeDetection) DeploymentToInspect() string {
	if d != nil {
		switch d.Reason {
		case "rollout_in_progress", "service_handoff_unconfirmed", "rollout_aborted", "rollout_failed":
			return d.DeploymentID
		}
	}
	return ""
}

type recoveryTraffic struct {
	ObservedRequests *int64 `json:"observed_requests,omitempty"`
	MinimumRequests  int64  `json:"minimum_requests"`
}

// RecoveryVerification compares the captured symptom with scoped request evidence.
type RecoveryVerification struct {
	SchemaVersion        string                       `json:"schema_version"`
	App                  string                       `json:"app"`
	AppID                string                       `json:"app_id"`
	Scope                string                       `json:"scope"`
	ProjectID            string                       `json:"project_id,omitempty"`
	EnvironmentID        string                       `json:"environment_id,omitempty"`
	Verdict              string                       `json:"verdict"`
	Reason               string                       `json:"reason"`
	Summary              string                       `json:"summary"`
	CheckedAt            time.Time                    `json:"checked_at"`
	RetryAt              *time.Time                   `json:"retry_at,omitempty"`
	Traffic              *recoveryTraffic             `json:"traffic,omitempty"`
	Baseline             recoveryObservation          `json:"baseline,omitzero"`
	Current              *recoveryObservation         `json:"current,omitempty"`
	CurrentWindow        *scopedIncidentWindow        `json:"current_window,omitempty"`
	WindowExtension      *RecoveryWindowExtension     `json:"window_extension,omitempty"`
	Route                *api.DebugRouteSelector      `json:"route,omitempty"`
	Coverage             string                       `json:"coverage,omitempty"`
	ServingDeploymentIDs []string                     `json:"serving_deployment_ids,omitempty"`
	Change               *recoveryChange              `json:"change,omitempty"`
	ChangeDetection      *RecoveryChangeDetection     `json:"change_detection,omitempty"`
	RolloutReplacement   *RecoveryRolloutReplacement  `json:"rollout_replacement,omitempty"`
	RollbackOperation    *RecoveryRollbackOperation   `json:"rollback_operation,omitempty"`
	RollbackPlanID       string                       `json:"rollback_plan_id,omitempty"`
	Recovery             *Recovery                    `json:"recovery,omitempty"`
	Next                 *Recovery                    `json:"next,omitempty"`
	FailureSignal        *RecoveryFailureSignal       `json:"failure_signal,omitempty"`
	Latency              *RecoveryLatencyVerification `json:"latency,omitempty"`
	StartupGroup         string                       `json:"startup_group,omitempty"`
	Effectiveness        *RecoveryEffectiveness       `json:"effectiveness,omitempty"`
	runtimeComparison    *RecoveryRuntimeComparison
	recurrence           *RecoveryRecurrence
	resumeRollout        *RecoveryRolloutReference
}

// RecoveryVerificationOptions selects the change boundary and optional startup group.
type RecoveryVerificationOptions struct {
	After               string
	RollbackOperationID string
	StartupGroup        string
	ExpectedRollout     *RecoveryRolloutReference
}

// RecoveryRolloutReference pins an exact deployment. A zero completion time
// means its rollout completion still needs to be verified.
type RecoveryRolloutReference struct {
	DeploymentID string    `json:"deployment_id"`
	CompletedAt  time.Time `json:"completed_at,omitzero"`
}

// RolloutForResume returns the rollout identified by this verification check.
func (o RecoveryVerification) RolloutForResume() *RecoveryRolloutReference {
	if change := o.Change; change != nil && change.Basis == "serving_rollout_completed" {
		return &RecoveryRolloutReference{DeploymentID: change.DeploymentID, CompletedAt: change.At}
	}
	if o.awaitingRollout() {
		return &RecoveryRolloutReference{DeploymentID: o.ChangeDetection.DeploymentID}
	}
	return o.resumeRollout
}

func (o *RecoveryVerification) awaitingRollout() bool {
	return o.Verdict == "inconclusive" &&
		(o.Reason == "change_time_unavailable" || o.Reason == "rollout_pending") &&
		o.ChangeDetection != nil && o.ChangeDetection.AwaitingCompletion
}

// VerifyIncidentRecovery reads an existing bundle locally and runs the same
// verification as the management tool, using the native client's read access.
func VerifyIncidentRecovery(ctx context.Context, client *api.Client, data []byte, after string) (RecoveryVerification, error) {
	return VerifyIncidentRecoveryWithOptions(ctx, client, data, RecoveryVerificationOptions{After: after})
}

// VerifyIncidentRecoveryWithOptions verifies a saved bundle against the selected change and symptom.
// A transient read error may return the saved baseline and retry guidance.
func VerifyIncidentRecoveryWithOptions(ctx context.Context, client *api.Client, data []byte, opts RecoveryVerificationOptions) (RecoveryVerification, error) {
	baseline, err := decodeScopedRecoveryBaseline(data)
	if err != nil {
		return RecoveryVerification{}, err
	}
	m := &management{client: client, opts: Options{APIBase: client.BaseURL(), Token: client.Token()}}
	result, err := m.verifyRecovery(ctx, verifyRecoveryArgs{
		appArgs: baseline.appArgs(), Baseline: *baseline, After: opts.After, RollbackOperationID: opts.RollbackOperationID,
		StartupGroup: opts.StartupGroup, ExpectedRollout: opts.ExpectedRollout,
	})
	var retryAt *time.Time
	var resumeRollout *RecoveryRolloutReference
	summary := "A read needed for verification could not be completed. Try verification again."
	if err == nil {
		verification := result.value.(*RecoveryVerification)
		if err = result.check(ctx); err == nil {
			return *verification, nil
		}
		retryAt = verification.RetryAt
		resumeRollout = verification.RolloutForResume()
		summary = "The final scope check could not be completed. Try verification again."
	}
	if !api.TransientReadError(err) {
		return RecoveryVerification{}, err
	}
	now := time.Now().UTC()
	retry, baselineErr := m.prepareRecoveryBaseline(baseline.appArgs(), *baseline, now)
	if baselineErr != nil {
		return RecoveryVerification{RetryAt: retryAt}, err
	}
	retry.CheckedAt, retry.RetryAt, retry.StartupGroup = now, retryAt, opts.StartupGroup
	retry.resumeRollout = resumeRollout
	if baseline.Latency != nil {
		retry.StartupGroup = cmp.Or(retry.StartupGroup, baseline.Latency.StartupGroup)
	}
	retry.inconclusive("health_unavailable", summary)
	retry.keepLaterRetry(api.RetryAfterAt(err, now))
	return *retry, err
}

// ValidateScopedIncidentRecoveryBaseline checks the saved evidence locally.
// Live verification also checks current access, scope, and serving evidence.
func ValidateScopedIncidentRecoveryBaseline(data []byte) error {
	_, err := ScopedIncidentRecoveryBaseline(data)
	return err
}

// ScopedIncidentRecoveryBaseline returns the locally validated incident scope and baseline.
func ScopedIncidentRecoveryBaseline(data []byte) (*RecoveryVerification, error) {
	baseline, err := decodeScopedRecoveryBaseline(data)
	if err != nil {
		return nil, err
	}
	return (&management{}).prepareRecoveryBaseline(baseline.appArgs(), *baseline, time.Now().UTC())
}

func decodeScopedRecoveryBaseline(data []byte) (*recoveryBaseline, error) {
	var bundle scopedIncidentBundle
	if json.Unmarshal(data, &bundle) != nil || bundle.SchemaVersion != ScopedIncidentBundleSchema {
		return nil, invalid("invalid_baseline", "use a scoped incident bundle from gregale debug bundle")
	}
	baseline := incidentRecoveryBaseline(bundle)
	if baseline == nil {
		return nil, invalid("invalid_baseline", "the incident bundle must contain a confirmed 5xx or latency observation")
	}
	if saved := bundle.VerificationBaseline; bundle.Route == nil && saved != nil && saved.Route != nil {
		var evidence requestEvidenceView
		if bundle.Evidence.Status != "ok" || json.Unmarshal(bundle.Evidence.Result, &evidence) != nil ||
			evidence.Request.AppID != bundle.AppID || evidence.Request.Scope != bundle.Scope ||
			evidence.Request.Status < 500 || evidence.Request.Status >= 600 ||
			!slices.Contains(baseline.Observation.ServingDeploymentIDs, evidence.Request.DeploymentID) ||
			incidentRouteSelector(evidence.Request.Method, evidence.Request.Route) != saved.Route.Selector {
			return nil, invalid("invalid_baseline", "the route baseline does not match the captured request evidence")
		}
		baseline.Route = saved.Route
	}
	return baseline, nil
}

func (b recoveryBaseline) appArgs() appArgs {
	args := appArgs{App: b.App}
	if b.Scope != api.DefaultEnvScope {
		args.Environment = b.Scope
	}
	return args
}

func incidentRecoveryBaseline(bundle scopedIncidentBundle) *recoveryBaseline {
	baseline := &recoveryBaseline{App: bundle.App, AppID: bundle.AppID, Scope: bundle.Scope, ProjectID: bundle.ProjectID,
		EnvironmentID: bundle.EnvironmentID}
	if r := bundle.Route; r != nil {
		if r.Latency != nil {
			baseline.Latency = captureLatencyRecoveryBaseline(bundle)
			if baseline.Latency == nil {
				return nil
			}
			return baseline
		}
		if r.Verdict != "failing" || r.Coverage != "observed_only" || r.Observation == nil || bundle.RequestWindow == nil {
			return nil
		}
		o := *r.Observation
		if !o.MetricsAsOf.Equal(bundle.RequestWindow.End) || !o.MetricsAsOf.Add(-api.AppHealthMetricsWindow).Equal(bundle.RequestWindow.Start) ||
			bundle.GeneratedAt.Before(o.MetricsAsOf) {
			return nil
		}
		if finding := r.FindingWindow; finding != nil {
			// An explicitly selected finding was reread within retention. Its
			// historical window can be older than the live health freshness limit.
			if finding.WindowEnd != o.MetricsAsOf.UTC().Format(time.RFC3339) ||
				finding.EnvironmentID != "" && finding.EnvironmentID != bundle.EnvironmentID ||
				!slices.Equal(sortedDeploymentIDs(finding.ServingDeploymentIDs), sortedDeploymentIDs(o.ServingDeploymentIDs)) {
				return nil
			}
		} else if bundle.GeneratedAt.Sub(o.MetricsAsOf) > api.AppHealthEvidenceMaxAge {
			return nil
		}
		route := &recoveryRouteBaseline{Selector: r.Selector, Observation: o, FailureSignal: capturedRouteFailureSignal(r, o),
			Runtime: runtimeRecoverySample(r.Runtime, o)}
		if !route.valid(o) {
			return nil
		}
		// The primary observation is the route window for a route-first bundle.
		// The selector and its observation use the same verification contract
		// as a route discovered from an app-health incident.
		baseline.Observation, baseline.Route = &o, route
		return baseline
	}
	if bundle.Triage.Code != api.AppHealthTriageRequestErrors || bundle.Health.Status != "ok" {
		return nil
	}
	var health api.AppHealthResponse
	if json.Unmarshal(bundle.Health.Result, &health) != nil || health.AppID != bundle.AppID || health.Scope != bundle.Scope ||
		health.EnvironmentID != bundle.EnvironmentID || bundle.EnvironmentID != "" && health.ProjectID != bundle.ProjectID {
		return nil
	}
	readAt, err := time.Parse(time.RFC3339Nano, bundle.Health.ReadFinishedAt)
	if err != nil || !health.Current(readAt) {
		return nil
	}
	observed := observeRecoveryRequests(health, readAt)
	if observed == nil || !observed.failing() {
		return nil
	}
	baseline.Observation = observed
	return baseline
}

func (m *management) verifyIncidentRecovery(ctx context.Context, args verifyRecoveryArgs) (any, error) {
	if (args.Project == "") != (args.Environment == "") {
		return nil, invalid("invalid_argument", "provide project and environment together for a named scope")
	}
	if rollout := args.ExpectedRollout; rollout != nil && rollout.CompletedAt.IsZero() {
		return nil, invalid("invalid_argument", "expected_rollout requires its recorded completion time")
	}
	return m.verifyRecovery(ctx, args)
}

func (m *management) verifyRecovery(ctx context.Context, args verifyRecoveryArgs) (*guardedRead, error) {
	baseline := args.Baseline
	if args.RollbackPlanID != "" && (args.After != "" || args.RollbackOperationID != "" || args.ExpectedRollout != nil) {
		return nil, invalid("invalid_argument", "rollback_plan_id cannot be combined with after, rollback_operation_id or expected_rollout")
	}
	if args.RollbackOperationID != "" {
		if args.After != "" {
			return nil, invalid("invalid_argument", "after and rollback_operation_id are mutually exclusive")
		}
		id, err := uuid.Parse(args.RollbackOperationID)
		if err != nil || id == uuid.Nil {
			return nil, invalid("invalid_argument", "rollback_operation_id must be a rollback operation UUID")
		}
		args.RollbackOperationID = id.String()
	}
	if args.StartupGroup == "" && baseline.Latency != nil {
		args.StartupGroup = baseline.Latency.StartupGroup
	}
	if args.StartupGroup != "" {
		if !api.ValidDebugRouteStartupGroup(args.StartupGroup) {
			return nil, invalid("invalid_argument", "startup_group must be warm or cold-start")
		}
		if baseline.Latency == nil {
			return nil, invalid("invalid_argument", "startup_group requires a latency incident bundle")
		}
	}
	now := time.Now().UTC()
	if rollout := args.ExpectedRollout; rollout != nil {
		if args.After != "" || args.RollbackOperationID != "" || validateSegment(rollout.DeploymentID, "deployment_id") != nil ||
			rollout.CompletedAt.After(now) {
			return nil, invalid("invalid_argument", "resume requires one valid recorded rollout")
		}
	}
	out, err := m.prepareRecoveryBaseline(args.appArgs, baseline, now)
	if err != nil {
		return nil, err
	}
	out.StartupGroup = args.StartupGroup
	var lookup *rollbackOutcomeLookup
	var history *guardedRead
	if args.RollbackPlanID != "" {
		lookup, history, err = m.recoveryRollbackPlan(ctx, args)
		if err != nil {
			return nil, err
		}
		args.RollbackOperationID = uuid.MustParse(lookup.AttemptID).String()
	}
	scope := out.Scope
	if args.After != "" {
		after, err := time.Parse(time.RFC3339Nano, args.After)
		if err != nil || after.IsZero() || after.After(now) {
			return nil, invalid("invalid_argument", "after must be an RFC3339 timestamp at or before now")
		}
		out.Change = &recoveryChange{At: after.UTC(), Basis: "supplied_completion_time"}
	}

	target := args.appArgs
	nativeNamed := target.Project == "" && target.Environment != "" && m.opts.Environments == nil
	if nativeNamed {
		target.Environment = ""
	}
	app, env, err := m.scopedIncidentTarget(ctx, target)
	if err != nil {
		return nil, err
	}
	if app.ID != baseline.AppID || (baseline.ProjectID != "" && app.ProjectID != baseline.ProjectID && env.ProjectID != baseline.ProjectID) ||
		(env.ID != "" && env.ID != baseline.EnvironmentID) {
		return nil, invalid("baseline_scope_changed", "the incident belongs to a different app, project, or environment")
	}
	readHealth := func(ctx context.Context) (api.AppHealthResponse, error) {
		readCtx, cancel := context.WithTimeout(ctx, api.AppHealthCollectionTimeout+2*time.Second)
		defer cancel()
		if args.Environment == "" {
			return m.client.GetAppHealth(readCtx, args.App)
		}
		return m.client.GetAppHealthInEnvironment(readCtx, args.App, args.Environment)
	}
	matchesScope := func(health api.AppHealthResponse) bool {
		return health.AppID == baseline.AppID && health.Scope == scope && health.EnvironmentID == baseline.EnvironmentID &&
			(scope == api.DefaultEnvScope || health.ProjectID == baseline.ProjectID)
	}
	health, err := readHealth(ctx)
	healthAvailable := err == nil
	now = time.Now().UTC()
	if err != nil {
		var problem *api.APIError
		if recoveryReadBlocked(err) || errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
			return nil, err
		}
		out.inconclusive("health_unavailable", "The scoped health assessment is unavailable.")
		out.keepLaterRetry(api.RetryAfterAt(err, now))
	} else {
		if !matchesScope(health) {
			return nil, invalid("baseline_scope_changed", "the health assessment belongs to a different app or environment")
		}
		if args.RollbackOperationID != "" {
			if err := m.recoveryRollbackBoundary(ctx, out, health, args.RollbackOperationID, lookup); err != nil {
				return nil, err
			}
		} else if rollout := args.ExpectedRollout; rollout != nil {
			if err := m.resumeRecoveryRollout(ctx, out, health, *rollout, now); err != nil {
				return nil, err
			}
			out.RolloutReplacement = out.ReplacementFor(rollout)
		} else if out.Change == nil && health.Current(now) {
			out.Change, err = m.recoveryRolloutBoundary(ctx, out, health.ServingDeploymentIDs)
			if err != nil {
				return nil, err
			}
			if detection := out.ChangeDetection; detection != nil {
				switch {
				case detection.Reason == "rollout_aborted" || detection.Reason == "rollout_failed":
					out.ServingDeploymentIDs = health.ServingDeploymentIDs
					out.inconclusive(detection.Reason, detection.Summary)
				case detection.AwaitingCompletion:
					out.ServingDeploymentIDs = health.ServingDeploymentIDs
					out.inconclusive("change_time_unavailable", detection.Summary)
				}
			}
		}
		switch {
		case out.Verdict != "":
			// The change source already supplies the verification result.
		case out.Latency != nil:
			if err := m.assessLatencyRecovery(ctx, out, baseline.Latency, health, args.Environment, time.Now().UTC()); err != nil {
				return nil, err
			}
		case out.Route != nil:
			if err := m.assessRouteRecovery(ctx, out, health, args.Environment, app.Manifest.EffectiveExecutionMode(), time.Now().UTC()); err != nil {
				return nil, err
			}
		default:
			if args.After != "" || args.RollbackOperationID != "" {
				if err := m.confirmAppRecoveryServingPeriod(ctx, out, health, now); err != nil {
					return nil, err
				}
				if out.Verdict != "" {
					break
				}
			}
			out.assess(health, now)
			if out.Verdict == "still_failing" && m.requestReadAllowed(args.App, baseline.AppID) {
				if action := health.CurrentTriage(now).Next; action != nil && action.Kind == api.AppHealthInspectRequest &&
					slices.Contains(out.ServingDeploymentIDs, action.DeploymentID) {
					out.Recovery = RequestEvidenceRecovery(args.App, action.RequestID)
				}
			}
		}
	}
	out.CheckedAt = time.Now().UTC()
	if out.StartupGroup != "" && (out.Change != nil || (args.RollbackOperationID == "" && args.ExpectedRollout == nil &&
		!out.awaitingRollout() && out.Reason != "rollout_aborted" && out.Reason != "rollout_failed")) {
		out.applyStartupGroup()
	}
	if args.CheckRecurrence && out.Verdict == "still_failing" {
		out.recurrence, err = m.checkRecoveryRecurrence(ctx, out, args.Environment)
		if err != nil {
			return nil, err
		}
		out.CheckedAt = time.Now().UTC()
	}
	var recapture *Recovery
	if out.Reason == "startup_baseline_unavailable" || out.Reason == "insufficient_startup_baseline_traffic" {
		recapture = m.recoveryRecaptureAction(ctx, out, args.appArgs, health)
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		// Native named verification gets its environment identity from health.
		// All conclusive checks also need to confirm that the measured releases still serve.
		recheckHealth := healthAvailable && (out.Verdict != "inconclusive" || (nativeNamed && out.RetryAt == nil))
		if !nativeNamed || !recheckHealth {
			current, currentEnv, err := m.scopedIncidentTarget(ctx, target)
			if err != nil {
				return err
			}
			if current.ID != app.ID || current.ProjectID != app.ProjectID || currentEnv.ID != env.ID || currentEnv.ProjectID != env.ProjectID ||
				out.runtimeComparison != nil && current.Manifest.EffectiveExecutionMode() != app.Manifest.EffectiveExecutionMode() {
				return invalid("baseline_scope_changed", "the app or environment changed during verification")
			}
		}
		if recheckHealth {
			current, err := readHealth(ctx)
			if err != nil {
				return err
			}
			if !matchesScope(current) {
				return invalid("baseline_scope_changed", "the app or environment changed during verification")
			}
			if out.Verdict != "inconclusive" {
				reason, summary, err := m.recoveryServingIssue(ctx, out, health, current)
				if err != nil {
					return err
				}
				if reason != "" {
					fresh, err := m.prepareRecoveryBaseline(args.appArgs, baseline, out.CheckedAt)
					if err != nil {
						return err
					}
					fresh.CheckedAt, fresh.StartupGroup, fresh.RetryAt = time.Now().UTC(), out.StartupGroup, out.RetryAt
					fresh.ServingDeploymentIDs = current.ServingDeploymentIDs
					fresh.resumeRollout = out.RolloutForResume()
					fresh.inconclusive(reason, summary)
					*out = *fresh
				}
			}
		}
		if !m.requestReadAllowed(args.App, baseline.AppID) {
			out.Recovery = nil
			out.FailureSignal = nil
			if out.Route != nil {
				out.Current, out.CurrentWindow, out.WindowExtension, out.Coverage = nil, nil, nil, ""
				if out.Latency != nil {
					out.Latency.Current, out.Traffic = nil, nil
					out.Latency.Sample, out.Latency.SampleStatus = nil, ""
					out.Latency.RouteVerdict = ""
					out.Latency.RequestComparison = nil
					if startup := out.Latency.StartupBreakdown; startup != nil {
						startup.Current = nil
						startup.assess()
					}
				}
				out.inconclusive("route_access_denied", "Route verification requires per-app request diagnostic access.")
				out.RolloutReplacement = nil
				out.RetryAt = nil
			}
		}
		if history != nil {
			if err := history.check(ctx); err != nil {
				return err
			}
			out.RollbackPlanID = args.RollbackPlanID
			if out.Reason == "health_unavailable" || out.Reason == "stale_health" {
				out.keepLaterRetry(out.CheckedAt.Add(recoveryRollbackPollInterval))
			}
		}
		out.setRetryGuidance()
		if rollout := args.ExpectedRollout; rollout != nil && rollout.CompletedAt.IsZero() &&
			(out.Reason == "health_unavailable" || out.Reason == "stale_health") {
			out.keepLaterRetry(out.CheckedAt.Add(recoveryRolloutPollInterval))
		}
		out.Next = out.inconclusiveNextAction(args.appArgs, recapture)
		out.Effectiveness = m.recoveryEffectiveness(ctx, args.appArgs, out)
		return nil
	}}, nil
}

func (m *management) recoveryServingIssue(ctx context.Context, out *RecoveryVerification, before, current api.AppHealthResponse) (reason, summary string, err error) {
	if !slices.Equal(sortedDeploymentIDs(before.ServingDeploymentIDs), sortedDeploymentIDs(current.ServingDeploymentIDs)) {
		return "serving_releases_changed", "The serving releases changed during verification. Check recovery again.", nil
	}
	for _, check := range current.Checks {
		if check.Code == "requests" && check.Reason == "serving_period_unconfirmed" {
			return check.Reason, cmp.Or(check.Detail, "Wait for a full request window after the service routing handoff."), nil
		}
	}
	window := out.CurrentWindow
	if (window == nil && out.Current == nil) || out.Change == nil || len(current.ServingDeploymentIDs) != 1 {
		return "", "", nil
	}
	// A rollback or canary fallback can restore the same deployment ID with a new serving timestamp.
	change := *out.Change
	period := RecoveryVerification{AppID: out.AppID, Scope: out.Scope, Change: &change, CheckedAt: time.Now().UTC()}
	if err := m.confirmAppRecoveryServingDeployment(ctx, &period, current.ServingDeploymentIDs[0]); err != nil {
		return "", "", err
	}
	if period.Reason != "" {
		if period.RetryAt != nil {
			out.keepLaterRetry(*period.RetryAt)
		}
		return period.Reason, period.Summary, nil
	}
	after := change.appObservationAfter()
	out.recurrence.checkServingPeriod(after)
	switch {
	case window != nil && window.Start.Before(after):
		out.keepLaterRetry(routeRecoveryWindowEligibleAt(after, api.AppHealthMetricsWindow))
	case window == nil && beforeChangeWindow(out.Current, after):
		out.keepLaterRetry(appRecoveryWindowEnd(after, time.Duration(out.Current.WindowSeconds)*time.Second))
	default:
		return "", "", nil
	}
	return "serving_period_unconfirmed", "Wait for a full request window after the serving period changed.", nil
}

func (m *management) prepareRecoveryBaseline(args appArgs, baseline recoveryBaseline, now time.Time) (*RecoveryVerification, error) {
	scope := normalizedScope(args.Environment)
	if err := validateSegment(args.App, "app"); err != nil {
		return nil, err
	}
	if args.Environment != "" && !api.ValidProjectEnvironmentSlug(args.Environment) {
		return nil, invalid("invalid_argument", "environment must be a registered environment slug")
	}
	if args.App != baseline.App || scope != baseline.Scope || validateSegment(baseline.AppID, "app_id") != nil ||
		(scope == api.DefaultEnvScope && baseline.EnvironmentID != "") ||
		(scope != api.DefaultEnvScope && (validateSegment(baseline.ProjectID, "project_id") != nil || validateSegment(baseline.EnvironmentID, "environment_id") != nil)) {
		return nil, invalid("invalid_baseline", "baseline identity or request measurements do not match this verification")
	}
	out := &RecoveryVerification{SchemaVersion: RecoveryVerificationSchema, App: args.App, AppID: baseline.AppID,
		Scope: scope, ProjectID: baseline.ProjectID, EnvironmentID: baseline.EnvironmentID}
	if err := m.setRecoveryBaseline(out, baseline, now); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *management) setRecoveryBaseline(out *RecoveryVerification, baseline recoveryBaseline, now time.Time) error {
	if latency := baseline.Latency; latency != nil {
		if baseline.Observation != nil || baseline.Route != nil || !latency.valid(now) || m.clean(latency.Selector.Path) != latency.Selector.Path {
			return invalid("invalid_baseline", "the route latency baseline does not contain a verified regression")
		}
		out.Route = &latency.Selector
		out.Latency = &RecoveryLatencyVerification{Before: latency.Before, Regressed: latency.Regressed,
			TargetP95MS: routeLatencyTarget(latency.Before.P95MS), StartupBreakdown: latency.startupRecoveryBreakdown()}
		return nil
	}
	if baseline.Observation == nil {
		return invalid("invalid_baseline", "request measurements are required to verify recovery")
	}
	base := *baseline.Observation
	latest := now.Add(api.AppHealthClockSkewAllowance)
	if !base.valid() || base.EvaluatedAt.After(latest) || base.MetricsAsOf.After(latest) {
		return invalid("invalid_baseline", "baseline request measurements do not match this verification")
	}
	base.setRate()
	if !base.failing() {
		return invalid("invalid_baseline", "the baseline did not meet a recurring-5xx threshold")
	}
	out.Baseline = base
	if route := baseline.Route; route != nil {
		if !route.valid(base) || m.clean(route.Selector.Path) != route.Selector.Path {
			return invalid("invalid_baseline", "the route baseline does not match the scoped observation")
		}
		out.Route, out.Baseline = &route.Selector, route.Observation
		if route.Runtime != nil {
			out.runtimeComparison = &RecoveryRuntimeComparison{Before: *route.Runtime}
		}
		if signal := route.FailureSignal; signal != nil {
			out.FailureSignal = &RecoveryFailureSignal{Code: signal.Code, Label: routeFailureLabels[signal.Code], Before: signal.Sample,
				Status: "unavailable", Summary: "Post-change signal evidence is unavailable."}
		}
	}
	return nil
}

func recoveryReadBlocked(err error) bool {
	var native *api.APIError
	if !errors.As(err, &native) {
		return false
	}
	switch native.Problem.Status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired, http.StatusConflict:
		return true
	default:
		return false
	}
}

func (o *RecoveryVerification) baselineDeployment(id string) bool {
	return slices.Contains(o.Baseline.ServingDeploymentIDs, id) ||
		o.Latency != nil && id == o.Latency.Regressed.DeploymentID
}

// ReplacementFor derives replacement evidence from a check of the saved rollout.
// It also works with reports saved before rollout_replacement was recorded.
func (o *RecoveryVerification) ReplacementFor(saved *RecoveryRolloutReference) *RecoveryRolloutReplacement {
	if saved == nil || validateSegment(saved.DeploymentID, "deployment_id") != nil || o.Verdict != "inconclusive" {
		return nil
	}
	switch o.Reason {
	case "saved_rollout_not_serving", "rollout_aborted", "rollout_failed":
	default:
		return nil
	}
	result := &RecoveryRolloutReplacement{PreviousDeploymentID: saved.DeploymentID}
	serving := o.ServingDeploymentIDs
	if validServingDeploymentIDs(serving) && !slices.Contains(serving, saved.DeploymentID) {
		for _, id := range sortedDeploymentIDs(serving) {
			if !o.baselineDeployment(id) {
				result.CandidateDeploymentIDs = append(result.CandidateDeploymentIDs, id)
			}
		}
	}
	return result
}

func (o *RecoveryVerification) detectRollout(serving []string, id, reason, summary string) *RecoveryChangeDetection {
	o.ChangeDetection = &RecoveryChangeDetection{
		ServingDeploymentIDs: sortedDeploymentIDs(serving), DeploymentID: id, Reason: reason, Summary: summary,
	}
	return o.ChangeDetection
}

func (m *management) recoveryRolloutBoundary(ctx context.Context, out *RecoveryVerification, serving []string) (*recoveryChange, error) {
	if len(serving) == 0 {
		out.detectRollout(serving, "", "no_serving_deployment", "No serving deployment was observed.")
		return nil, nil
	}
	if !validServingDeploymentIDs(serving) {
		out.detectRollout(serving, "", "invalid_serving_deployment", "The serving deployment IDs are invalid.")
		return nil, nil
	}
	var candidate string
	for _, id := range serving {
		if out.baselineDeployment(id) {
			continue
		}
		if candidate != "" {
			candidate = ""
			break
		}
		candidate = id
	}
	if candidate != "" {
		change, err := m.inspectRecoveryRollout(ctx, out, serving, candidate)
		if err != nil || len(serving) == 1 {
			return change, err
		}
		if detection := out.ChangeDetection; detection != nil && detection.AwaitingCompletion {
			return nil, nil
		}
	}
	if len(serving) > 1 {
		out.detectRollout(serving, "", "multiple_serving_deployments", "Traffic is split across multiple serving deployments.")
	} else {
		out.detectRollout(serving, "", "baseline_deployment_still_serving", "The deployment from the incident baseline is still serving.")
	}
	return nil, nil
}

func (m *management) inspectRecoveryRollout(ctx context.Context, out *RecoveryVerification, serving []string, id string) (*recoveryChange, error) {
	ctx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	d, err := m.client.GetDeployment(ctx, id)
	if recoveryReadBlocked(err) {
		return nil, err
	}
	if api.TransientReadError(err) {
		out.detectRollout(serving, id, recoveryRolloutReadTemporarilyUnavailable, "Details for the rollout are temporarily unavailable.").AwaitingCompletion = true
		out.keepLaterRetry(api.RetryAfterAt(err, time.Now()))
		return nil, nil
	}
	if err != nil {
		out.detectRollout(serving, "", "serving_deployment_unavailable", "Details for the rollout are temporarily unavailable.")
		return nil, nil
	}
	if d.ID != id || d.AppID != out.AppID || normalizedScope(d.Scope) != out.Scope {
		out.detectRollout(serving, "", "serving_deployment_scope_unconfirmed", "The deployment could not be matched to the incident's app and environment.")
		return nil, nil
	}
	handoff := d.ServiceRolloutHandoff
	switch {
	case d.RolloutState == "aborted" || d.Status == "cancelled":
		out.detectRollout(serving, id, "rollout_aborted", "The deployment's rollout was aborted.")
	case handoff != nil && handoff.Action == "abort":
		out.detectRollout(serving, id, "rollout_aborted", "An abort was requested for the deployment's rollout.")
	case d.Status == "failed":
		out.detectRollout(serving, id, "rollout_failed", "The deployment failed during rollout.")
	case d.Status == "superseded":
		out.detectRollout(serving, id, "rollout_superseded", "Another release superseded the rollout.")
	case d.Status == "live" && (d.RolloutState == api.DebugRolloutRollingOut || d.RolloutState == "pending"):
		out.detectRollout(serving, id, "rollout_in_progress", "The serving deployment's rollout is still in progress.").AwaitingCompletion = true
	case d.Status != "live" || d.TrafficPercent != 100 || d.RolloutState != "complete":
		out.detectRollout(serving, id, "rollout_unconfirmed", "A completed rollout at full traffic could not be confirmed.")
	case d.RolloutCompletedAt == nil || d.RolloutCompletedAt.IsZero():
		out.detectRollout(serving, id, "rollout_completion_missing", "The serving deployment has no recorded rollout completion time.")
	default:
		completed := d.RolloutCompletedAt.UTC()
		if handoff != nil {
			if handoff.Action != "promote" || handoff.CompletedAt == nil || handoff.CompletedAt.IsZero() || len(handoff.MissingGateways) != 0 {
				detection := out.detectRollout(serving, id, "service_handoff_unconfirmed", "The serving deployment's gateway handoff is unconfirmed.")
				detection.AwaitingCompletion = handoff.Action == "promote" &&
					(handoff.Phase == "pending" || handoff.Phase == "routing" || handoff.Phase == "draining")
				return nil, nil
			}
			if handoff.CompletedAt.After(completed) {
				completed = handoff.CompletedAt.UTC()
			}
		}
		return &recoveryChange{At: completed, Basis: "serving_rollout_completed", DeploymentID: id, servingSince: d.PromotedAt}, nil
	}
	return nil, nil
}

func (m *management) resumeRecoveryRollout(ctx context.Context, out *RecoveryVerification, health api.AppHealthResponse, saved RecoveryRolloutReference, now time.Time) error {
	if !health.Current(now) {
		out.inconclusive("stale_health", "Wait for a fresh scoped health assessment to confirm the saved rollout.")
		return nil
	}
	serving := health.ServingDeploymentIDs
	out.ServingDeploymentIDs = serving
	soleServing := len(serving) == 1 && serving[0] == saved.DeploymentID
	if !saved.CompletedAt.IsZero() && !soleServing {
		out.inconclusive("saved_rollout_not_serving", "The saved rollout is no longer the sole serving release in this environment.")
		return nil
	}
	if out.baselineDeployment(saved.DeploymentID) {
		out.inconclusive("saved_rollout_unconfirmed", "The saved rollout is part of the incident baseline.")
		return nil
	}
	change, err := m.inspectRecoveryRollout(ctx, out, serving, saved.DeploymentID)
	if err != nil {
		return err
	}
	detection := out.ChangeDetection
	if !saved.CompletedAt.IsZero() {
		if change != nil && change.At.Equal(saved.CompletedAt) {
			out.Change = change
			return nil
		}
		if detection != nil && detection.Reason == recoveryRolloutReadTemporarilyUnavailable {
			// A temporary read failure leaves the recorded completion pinned.
			detection.AwaitingCompletion = false
			out.inconclusive("rollout_pending", detection.Summary)
			return nil
		}
		out.inconclusive("saved_rollout_unconfirmed", "The rollout completion recorded in the report could not be confirmed.")
		return nil
	}
	switch {
	case detection != nil && (detection.Reason == "rollout_aborted" || detection.Reason == "rollout_failed"):
		out.inconclusive(detection.Reason, detection.Summary)
	case detection != nil && detection.Reason == "rollout_superseded":
		out.inconclusive("saved_rollout_not_serving", detection.Summary)
	case !slices.Contains(serving, saved.DeploymentID):
		out.inconclusive("saved_rollout_not_serving", "The tracked rollout left the serving deployment set before recovery could be verified.")
	case change != nil && soleServing:
		out.Change = change
	case change != nil:
		out.detectRollout(serving, saved.DeploymentID, "rollout_in_progress", "Waiting for the tracked rollout to become the sole serving deployment.").AwaitingCompletion = true
		out.inconclusive("rollout_pending", out.ChangeDetection.Summary)
	case detection.AwaitingCompletion || detection.Reason == "serving_deployment_unavailable":
		out.inconclusive("rollout_pending", detection.Summary)
	default:
		out.inconclusive("saved_rollout_unconfirmed", detection.Summary)
	}
	return nil
}

func observeRecoveryRequests(health api.AppHealthResponse, now time.Time) *recoveryObservation {
	requests := health.Requests
	if requests == nil || !requests.Known || requests.Coverage != "serving_deployments" ||
		!slices.Equal(sortedDeploymentIDs(health.ServingDeploymentIDs), sortedDeploymentIDs(requests.DeploymentIDs)) {
		return nil
	}
	evaluated, _ := time.Parse(time.RFC3339Nano, health.EvaluatedAt)
	sampled, _ := time.Parse(time.RFC3339Nano, health.MetricsAsOf)
	o := &recoveryObservation{ServingDeploymentIDs: health.ServingDeploymentIDs, EvaluatedAt: evaluated, MetricsAsOf: sampled,
		WindowSeconds: requests.WindowSeconds, RequestCount: requests.RequestCount, ServerErrors: requests.ServerErrors}
	if !o.valid() || sampled.After(now.Add(api.AppHealthClockSkewAllowance)) || now.Sub(sampled) > api.AppHealthEvidenceMaxAge {
		return nil
	}
	o.setRate()
	return o
}

func sortedDeploymentIDs(ids []string) []string {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	return sorted
}

func (o recoveryObservation) valid() bool {
	return o.validForWindow(api.AppHealthMetricsWindow)
}

func (o recoveryObservation) validForWindow(span time.Duration) bool {
	return o.WindowSeconds == int(span/time.Second) && !o.EvaluatedAt.IsZero() && !o.MetricsAsOf.IsZero() &&
		o.EvaluatedAt.Sub(o.MetricsAsOf) <= api.AppHealthEvidenceMaxAge && o.MetricsAsOf.Sub(o.EvaluatedAt) <= api.AppHealthCollectionTimeout &&
		o.RequestCount >= 0 && o.ServerErrors >= 0 && o.ServerErrors <= o.RequestCount &&
		validServingDeploymentIDs(o.ServingDeploymentIDs)
}

func validServingDeploymentIDs(ids []string) bool {
	if len(ids) == 0 || len(ids) > api.AppHealthMetricsDeploymentLimit {
		return false
	}
	for _, id := range ids {
		if validateSegment(id, "deployment_id") != nil {
			return false
		}
	}
	return len(slices.Compact(sortedDeploymentIDs(ids))) == len(ids)
}

func (o *recoveryObservation) setRate() {
	o.ErrorRatePct = nil
	if o.RequestCount > 0 {
		rate := 100 * float64(o.ServerErrors) / float64(o.RequestCount)
		o.ErrorRatePct = &rate
	}
}

func (o recoveryObservation) failing() bool {
	return o.ServerErrors >= api.AppHealthMinServerErrors &&
		(o.ServerErrors == o.RequestCount || o.RequestCount >= api.AppHealthMinRequests && o.ErrorRatePct != nil && *o.ErrorRatePct >= api.AppHealthWarningErrorRatePct)
}

func (o *RecoveryVerification) inconclusive(reason, summary string) {
	o.Verdict, o.Reason, o.Summary = "inconclusive", reason, summary
}

// A supplied change establishes what to verify. The current deployment still
// establishes when its uninterrupted full-traffic observation can start.
func (m *management) confirmAppRecoveryServingPeriod(ctx context.Context, out *RecoveryVerification, health api.AppHealthResponse, now time.Time) error {
	serving := health.ServingDeploymentIDs
	if out.Change == nil || !health.Current(now) || health.Requests == nil || !health.Requests.Known ||
		len(serving) != 1 || !validServingDeploymentIDs(serving) {
		return nil
	}
	return m.confirmAppRecoveryServingDeployment(ctx, out, serving[0])
}

func (m *management) confirmAppRecoveryServingDeployment(ctx context.Context, out *RecoveryVerification, id string) error {
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	d, err := m.client.GetDeployment(readCtx, id)
	if recoveryReadBlocked(err) {
		return err
	}
	if err != nil || d.ID != id || d.AppID != out.AppID || normalizedScope(d.Scope) != out.Scope ||
		d.Status != "live" || d.TrafficPercent != 100 {
		out.ServingDeploymentIDs = []string{id}
		out.inconclusive("serving_period_unconfirmed", "The current serving period could not be verified. Refresh the scoped health assessment.")
		out.keepLaterRetry(api.RetryAfterAt(err, time.Now()))
		return nil
	}
	servingSince := d.RolloutCompletedAt
	if d.PromotedAt != nil && (servingSince == nil || d.PromotedAt.After(*servingSince)) {
		servingSince = d.PromotedAt
	}
	if handoff := d.ServiceRolloutHandoff; handoff != nil && handoff.Action == "promote" {
		if handoff.Phase != "complete" || handoff.CompletedAt == nil || handoff.CompletedAt.IsZero() || len(handoff.MissingGateways) != 0 {
			out.ServingDeploymentIDs = []string{id}
			out.inconclusive("serving_period_unconfirmed", "Wait for the serving release's gateway handoff to complete.")
			return nil
		}
		if servingSince == nil || handoff.CompletedAt.After(*servingSince) {
			servingSince = handoff.CompletedAt
		}
	}
	out.Change.servingSince = servingSince
	return nil
}

func (o *RecoveryVerification) assess(health api.AppHealthResponse, now time.Time) {
	o.ServingDeploymentIDs = health.ServingDeploymentIDs
	if !health.Current(now) {
		o.inconclusive("stale_health", "The scoped health assessment has expired.")
		return
	}
	o.Current = observeRecoveryRequests(health, now)
	if o.Change != nil && now.Before(appRecoveryWindowEnd(o.Change.appObservationAfter(), api.AppHealthMetricsWindow)) {
		if o.validChange() {
			o.inconclusive("post_change_window_pending", "Wait for a full request window after the recorded change.")
		}
		return
	}
	if o.Current == nil {
		o.inconclusive("request_evidence_unavailable", "Fresh request evidence covering all serving releases is unavailable.")
		if sampled, err := time.Parse(time.RFC3339Nano, health.MetricsAsOf); err == nil && now.Sub(sampled) > api.AppHealthEvidenceMaxAge {
			o.inconclusive("stale_request_evidence", "The latest serving request samples are stale.")
			return
		}
		for _, check := range health.Checks {
			if check.Code != "requests" {
				continue
			}
			switch check.Reason {
			case "serving_period_unconfirmed":
				o.inconclusive(check.Reason, cmp.Or(check.Detail, "Wait for a full request window after the service routing handoff."))
			case "requests_unobserved", "requests_unexercised":
				o.inconclusive("insufficient_traffic", "No post-change traffic could be measured.")
			case "request_evidence_stale":
				o.inconclusive("stale_request_evidence", "The latest serving request samples are stale.")
			case "request_coverage_incomplete":
				o.inconclusive("incomplete_request_coverage", "Request evidence does not cover every serving release.")
			case "request_plan_restricted":
				o.inconclusive("request_plan_restricted", "Scoped request telemetry is unavailable on this plan.")
			}
			break
		}
		return
	}
	if !o.validChange() {
		return
	}
	if beforeChangeWindow(o.Current, o.Change.appObservationAfter()) {
		o.inconclusive("post_change_window_pending", "Wait for a full request window after the recorded change.")
		return
	}
	o.assessCounts()
}

func (o *RecoveryVerification) validChange() bool {
	if o.Change == nil {
		summary := "The serving rollout completion is unconfirmed. Supply the recorded change time."
		if o.ChangeDetection != nil {
			summary = o.ChangeDetection.Summary
		}
		o.inconclusive("change_time_unavailable", summary)
		return false
	}
	if o.Latency != nil {
		if o.Change.At.Before(o.Latency.Regressed.WindowEnd) {
			o.inconclusive("change_precedes_baseline", "The change predates the end of the regressed latency window.")
			return false
		}
		return true
	}
	if o.Change.At.Before(o.Baseline.EvaluatedAt) || o.Change.At.Before(o.Baseline.MetricsAsOf) {
		o.inconclusive("change_precedes_baseline", "The change predates the end of the baseline observation.")
		return false
	}
	return true
}

func (o *RecoveryVerification) assessCounts() {
	c := o.Current
	switch {
	case c.failing():
		o.Verdict, o.Reason, o.Summary = "still_failing", "http_5xx_threshold_met", "Post-change requests still meet the 5xx failure threshold."
	case c.RequestCount < api.AppHealthMinRequests:
		o.inconclusive("insufficient_traffic", "The post-change window contains too few requests to verify recovery.")
	case *c.ErrorRatePct >= api.AppHealthWarningErrorRatePct:
		o.inconclusive("insufficient_error_samples", "The 5xx rate is still elevated with too few failures to grade it.")
	default:
		o.Verdict, o.Reason, o.Summary = "recovered", "http_5xx_below_threshold", "Enough post-change requests were observed and the 5xx rate fell below the health threshold."
	}
}

func beforeChangeWindow(o *recoveryObservation, after time.Time) bool {
	// Reserve the collection timeout so a metrics query issued earlier in the
	// read cannot pull pre-change traffic into a successful verification.
	end := o.MetricsAsOf
	if o.EvaluatedAt.Before(end) {
		end = o.EvaluatedAt
	}
	return end.Before(appRecoveryWindowEnd(after, time.Duration(o.WindowSeconds)*time.Second))
}

func appRecoveryWindowEnd(after time.Time, window time.Duration) time.Time {
	return after.Add(window + api.AppHealthCollectionTimeout)
}

func (o *RecoveryVerification) setRetryGuidance() {
	if o.Verdict != "inconclusive" {
		return
	}
	var next time.Time
	switch o.Reason {
	case "rollout_pending", "route_evidence_temporarily_unavailable", "serving_releases_changed":
		next = o.CheckedAt.Add(recoveryRolloutPollInterval)
	case "change_time_unavailable":
		if o.awaitingRollout() {
			next = o.CheckedAt.Add(recoveryRolloutPollInterval)
		}
	case "rollback_pending", "rollback_operation_unavailable":
		next = o.CheckedAt.Add(recoveryRollbackPollInterval)
	case "post_change_window_pending":
		if o.Route == nil {
			next = appRecoveryWindowEnd(o.Change.appObservationAfter(), api.AppHealthMetricsWindow)
		} else {
			next = routeRecoveryWindowEligibleAt(o.Change.At, api.AppHealthMetricsWindow)
		}
	case "serving_period_unconfirmed":
		if o.Route == nil {
			next = o.CheckedAt.Add(recoveryRolloutPollInterval)
		} else {
			next = api.DebugRouteClientWindowEnd(o.CheckedAt).Add(time.Minute + api.DebugRouteClientWindowDelay)
		}
	case "insufficient_traffic", "insufficient_error_samples":
		if o.Latency != nil {
			end := api.DebugRouteClientWindowEnd(o.CheckedAt)
			if o.CurrentWindow != nil {
				end = o.CurrentWindow.End
			} else if o.Latency.Current != nil {
				end = o.Latency.Current.WindowEnd
			}
			next = end.Add(time.Minute + api.DebugRouteClientWindowDelay)
			break
		}
		if o.Reason == "insufficient_traffic" {
			o.Traffic = &recoveryTraffic{MinimumRequests: api.AppHealthMinRequests}
			if o.Current != nil {
				o.Traffic.ObservedRequests = &o.Current.RequestCount
			}
		}
		if o.Route != nil && o.Current != nil {
			next = o.Current.MetricsAsOf.Add(time.Minute + api.DebugRouteClientWindowDelay)
		}
	}
	o.keepLaterRetry(next)
}

func (o *RecoveryVerification) keepLaterRetry(next time.Time) {
	if next.After(o.CheckedAt) && (o.RetryAt == nil || next.After(*o.RetryAt)) {
		o.RetryAt = new(next.UTC())
	}
}
