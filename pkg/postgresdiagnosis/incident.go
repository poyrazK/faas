package postgresdiagnosis

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const DefaultIncidentLookback = 30 * time.Minute

type IncidentTarget struct {
	App, AppID, Scope, ProjectID, EnvironmentID string
	Organization, DatabaseID                    string
}

type IncidentReport struct {
	App              string                   `json:"app"`
	AppID            string                   `json:"app_id"`
	Scope            string                   `json:"scope"`
	Organization     string                   `json:"organization,omitempty"`
	DatabaseID       string                   `json:"database_id"`
	Database         string                   `json:"database"`
	Since            time.Time                `json:"since"`
	CheckedAt        time.Time                `json:"checked_at"`
	Status           string                   `json:"status"`
	Code             string                   `json:"code"`
	Detail           string                   `json:"detail"`
	NextAction       string                   `json:"next_action"`
	Release          IncidentRelease          `json:"release"`
	Health           IncidentHealth           `json:"health"`
	Activity         IncidentActivity         `json:"activity"`
	Dependencies     IncidentDependencies     `json:"dependencies"`
	ConnectionBudget IncidentConnectionBudget `json:"connection_budget"`
	LivePressure     *IncidentLivePressure    `json:"live_pressure,omitempty"`
	PromotionQueries *PromotionQueryImpact    `json:"promotion_queries,omitempty"`
}

type IncidentReadOptions struct {
	AllowDependencies bool
	LivePressure      bool
	LockDetails       bool
}

type IncidentEvidence struct {
	Status string `json:"status"`
	Code   string `json:"code"`
	Path   string `json:"path,omitempty"` // Relative to the selected API origin.
}

type IncidentRelease struct {
	IncidentEvidence
	ObservedAt           *time.Time `json:"observed_at,omitempty"`
	ServingDeploymentIDs []string   `json:"serving_deployment_ids"`
}

type IncidentHealth struct {
	IncidentEvidence
	databaseName   string
	DatabaseState  string     `json:"database_state,omitempty"`
	Hold           string     `json:"hold,omitempty"`
	ProviderHealth string     `json:"provider_health,omitempty"`
	ComputeState   string     `json:"compute_state,omitempty"`
	ObservedAt     *time.Time `json:"observed_at,omitempty"`
}

type IncidentWindow = api.PostgresObservationWindow

type IncidentActivity struct {
	IncidentEvidence
	Scope        string          `json:"scope"`
	Window       *IncidentWindow `json:"window,omitempty"`
	Starts       *int            `json:"starts,omitempty"`
	RecentStarts []time.Time     `json:"recent_starts,omitempty"`
	Truncated    bool            `json:"truncated,omitempty"`
}

type IncidentDependencies struct {
	IncidentEvidence
	Scope            string                    `json:"scope"`
	Window           *IncidentWindow           `json:"window,omitempty"`
	SpanSamples      int64                     `json:"span_samples,omitempty"`
	RetentionClamped bool                      `json:"retention_clamped,omitempty"`
	Truncated        bool                      `json:"truncated,omitempty"`
	Groups           []IncidentDependencyGroup `json:"groups,omitempty"`
}

type IncidentDependencyGroup struct {
	Calls             int64 `json:"calls"`
	ErrorCalls        int64 `json:"error_calls"`
	P95MS             int64 `json:"p95_ms"`
	BaselineP95MS     int64 `json:"baseline_p95_ms"`
	CurrentP95MS      int64 `json:"current_p95_ms"`
	LatencyRegression bool  `json:"latency_regression"`
	FailureRegression bool  `json:"failure_regression"`
}

func IncidentLookback(raw string) (time.Duration, error) {
	if raw == "" {
		return DefaultIncidentLookback, nil
	}
	if len(raw) <= 64 {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 && d <= api.ManagedPostgresActivityRetention {
			return d, nil
		}
		if days, ok := strings.CutSuffix(raw, "d"); ok {
			if n, err := strconv.Atoi(days); err == nil && n >= 1 && n <= int(api.ManagedPostgresActivityRetention/(24*time.Hour)) {
				return time.Duration(n) * 24 * time.Hour, nil
			}
		}
	}
	return 0, api.ErrValidation("since must be a positive duration up to 30 days, such as 30m or 7d")
}

func ReadIncident(ctx context.Context, client *api.Client, target IncidentTarget, lookback time.Duration, allowDependencies bool) IncidentReport {
	return ReadIncidentWithOptions(ctx, client, target, lookback, IncidentReadOptions{AllowDependencies: allowDependencies})
}

func incidentDatabasePath(target IncidentTarget) string {
	if target.Organization != "" {
		return "/v1/orgs/" + url.PathEscape(target.Organization) + "/postgres/databases/" + url.PathEscape(target.DatabaseID)
	}
	return "/v1/postgres/databases/" + url.PathEscape(target.DatabaseID)
}

// ReadIncidentWithOptions reads evidence for a previously authorized app and
// bound database. Sources keep their own scopes and clocks.
func ReadIncidentWithOptions(ctx context.Context, client *api.Client, target IncidentTarget, lookback time.Duration, options IncidentReadOptions) IncidentReport {
	now := time.Now().UTC()
	out := IncidentReport{App: target.App, AppID: target.AppID, Scope: target.Scope, Organization: target.Organization,
		DatabaseID: target.DatabaseID, Database: target.DatabaseID, Since: now.Add(-lookback)}
	appPath := "/v1/apps/" + url.PathEscape(target.App)
	dbPath := incidentDatabasePath(target)

	var databaseCheck Check
	var budget api.ManagedPostgresConnectionBudget
	budgetScopeVerified := target.Organization == ""
	var reads sync.WaitGroup
	reads.Go(func() { out.Release = readIncidentRelease(ctx, client, target, appPath) })
	reads.Go(func() {
		out.Health, databaseCheck = readIncidentHealth(ctx, client, target, dbPath)
		if target.Organization != "" {
			// The shared budget route authorizes by database ID. Pin the
			// database to the selected organization before using that route.
			budgetScopeVerified = out.Health.databaseName != ""
			if budgetScopeVerified {
				budget = readIncidentConnectionBudget(ctx, client, target.DatabaseID)
			}
		}
	})
	if target.Organization == "" {
		reads.Go(func() { budget = readIncidentConnectionBudget(ctx, client, target.DatabaseID) })
	}
	reads.Go(func() { out.Activity = readIncidentActivity(ctx, client, target, dbPath, out.Since) })
	reads.Go(func() {
		out.Dependencies = readIncidentDependencies(ctx, client, target, appPath, lookback, options.AllowDependencies)
	})
	if options.LivePressure || options.LockDetails {
		reads.Go(func() {
			out.LivePressure = ReadIncidentLivePressure(ctx, client, target, options.LockDetails)
		})
	}
	reads.Wait()
	out.CheckedAt = time.Now().UTC()
	out.ConnectionBudget = projectIncidentConnectionBudget(target.DatabaseID, budget, budgetScopeVerified, out.CheckedAt)
	if out.Health.databaseName != "" {
		out.Database = out.Health.databaseName
	}
	out.summarize(databaseCheck)
	return out
}

func readIncidentRelease(ctx context.Context, client *api.Client, target IncidentTarget, appPath string) IncidentRelease {
	path := appPath + "/release-review"
	if target.Scope != api.DefaultEnvScope {
		if !api.ValidProjectEnvironmentSlug(target.Scope) {
			return IncidentRelease{IncidentEvidence: IncidentEvidence{"unavailable", "release_scope_unavailable", ""}}
		}
		path += "?environment=" + url.QueryEscape(target.Scope)
	}
	view := IncidentRelease{IncidentEvidence: IncidentEvidence{"unavailable", "release_metadata_unavailable", path}}
	review, err := ReadReleaseReview(ctx, client, target.App, target.Scope)
	if err != nil || review.AppID != target.AppID || Scope(review.Scope) != target.Scope ||
		target.Scope != api.DefaultEnvScope && target.ProjectID != "" && review.ProjectID != target.ProjectID ||
		target.EnvironmentID != "" && review.EnvironmentID != target.EnvironmentID || review.ServingDeploymentIDs == nil {
		return view
	}
	observed := time.Now().UTC()
	view.ObservedAt, view.ServingDeploymentIDs = &observed, review.ServingDeploymentIDs
	view.Status, view.Code = "observed", "serving_release_observed"
	if len(view.ServingDeploymentIDs) == 0 {
		view.Status, view.Code = "empty", "no_serving_release"
	}
	return view
}

func readIncidentHealth(ctx context.Context, client *api.Client, target IncidentTarget, path string) (IncidentHealth, Check) {
	view := IncidentHealth{IncidentEvidence: IncidentEvidence{"unavailable", "database_metadata_unavailable", path}}
	var db api.ManagedPostgresDatabase
	var err error
	if target.Organization == "" {
		db, err = client.GetManagedPostgresDatabase(ctx, target.DatabaseID)
	} else {
		db, err = client.GetOrgManagedPostgresDatabase(ctx, target.Organization, target.DatabaseID)
	}
	if err != nil || db.ID != target.DatabaseID || db.Name == "" {
		return view, Check{}
	}
	view.databaseName, view.DatabaseState, view.Hold = db.Name, db.State, db.Hold
	view.Code = "provider_health_unavailable"
	if h := db.Health; h != nil && h.Enabled {
		view.ProviderHealth, view.ComputeState = h.Status, h.ComputeState
		if observed, err := time.Parse(time.RFC3339Nano, h.CheckedAt); err == nil {
			view.ObservedAt = &observed
		}
		switch {
		case view.ObservedAt == nil:
			db.Health = nil
		case !h.Fresh:
			view.Status, view.Code = "stale", "provider_health_stale"
		case h.Status == "healthy" || h.Status == "degraded":
			view.Status, view.Code = "observed", "provider_health_observed"
		}
	}
	return view, CheckDatabase(db)
}

func readIncidentActivity(ctx context.Context, client *api.Client, target IncidentTarget, dbPath string, since time.Time) IncidentActivity {
	start := since.Format(time.RFC3339Nano)
	path := dbPath + "/activity?since=" + url.QueryEscape(start)
	view := IncidentActivity{IncidentEvidence: IncidentEvidence{"unavailable", "wake_history_unavailable", path}, Scope: "database_wide"}
	var result api.ManagedPostgresActivity
	var err error
	if target.Organization == "" {
		result, err = client.GetManagedPostgresActivity(ctx, target.DatabaseID, start)
	} else {
		result, err = client.GetOrgManagedPostgresActivity(ctx, target.Organization, target.DatabaseID, start)
	}
	if err != nil || result.DatabaseID != target.DatabaseID ||
		result.Since.Before(since) || !result.Since.Before(result.Until) || result.Starts < 0 {
		return view
	}
	view.Window = &IncidentWindow{Start: result.Since, End: result.Until}
	view.Starts, view.Truncated = &result.Starts, result.Truncated
	if result.Starts == 0 {
		view.Status, view.Code = "empty", "no_recorded_wakes"
		return view
	}
	view.Status, view.Code = "observed", "database_wakes_recorded"
	for _, start := range result.ComputeStarts {
		if !start.StartedAt.Before(result.Since) && !start.StartedAt.After(result.Until) {
			view.RecentStarts = append(view.RecentStarts, start.StartedAt)
			if len(view.RecentStarts) == 5 {
				break
			}
		}
	}
	return view
}

func readIncidentDependencies(ctx context.Context, client *api.Client, target IncidentTarget, appPath string, lookback time.Duration, allowed bool) IncidentDependencies {
	view := IncidentDependencies{IncidentEvidence: IncidentEvidence{"unavailable", "app_diagnostics_access_required", ""}, Scope: "app_wide"}
	if !allowed {
		return view
	}
	since := lookback.String()
	view.Code, view.Path = "postgres_spans_unavailable", appPath+"/debug/dependencies?since="+url.QueryEscape(since)
	result, err := client.GetAppDebugDependencyLatency(ctx, target.App, since)
	if err != nil || result.AppID != target.AppID || result.SpanSamples < 0 {
		return view
	}
	start, startErr := time.Parse(time.RFC3339Nano, result.WindowStart)
	end, endErr := time.Parse(time.RFC3339Nano, result.WindowEnd)
	if startErr != nil || endErr != nil || !start.Before(end) || end.Sub(start) > lookback {
		return view
	}
	view.Window = &IncidentWindow{Start: start, End: end}
	view.SpanSamples, view.RetentionClamped, view.Truncated = result.SpanSamples, result.RetentionClamped, result.Truncated || !result.Complete
	view.Status, view.Code = "empty", "no_retained_postgres_spans"
	if view.SpanSamples == 0 {
		return view
	}
	for _, d := range result.Dependencies {
		if (d.Kind != "postgresql" && d.Kind != "postgres") || d.Calls <= 0 || d.ErrorCalls < 0 || d.ErrorCalls > d.Calls ||
			d.P95MS < 0 || d.BaselineP95MS < 0 || d.CurrentP95MS < 0 {
			continue
		}
		if len(view.Groups) == 10 {
			view.Truncated = true
			break
		}
		view.Groups = append(view.Groups, IncidentDependencyGroup{d.Calls, d.ErrorCalls, d.P95MS, d.BaselineP95MS, d.CurrentP95MS, d.Regression, d.FailureRegression})
	}
	if len(view.Groups) > 0 {
		view.Status, view.Code = "observed", "postgres_spans_observed"
	}
	return view
}

func (r *IncidentReport) summarize(db Check) {
	switch {
	case db.Status == Fail:
		r.Status, r.Code, r.Detail, r.NextAction = "attention", db.Code, db.Detail, db.NextAction
	case db.Status == Pending:
		r.Status, r.Code, r.Detail, r.NextAction = "inconclusive", db.Code, "A database operation is still in progress.", db.NextAction
	case r.Release.Code == "no_serving_release":
		r.Status, r.Code, r.Detail, r.NextAction = "attention", r.Release.Code, "The selected app scope has no serving release.", "review_deployments"
	default:
		r.summarizeTelemetry()
	}
}

func (r *IncidentReport) summarizeTelemetry() {
	observedErrors := false
	for _, group := range r.Dependencies.Groups {
		if group.LatencyRegression || group.FailureRegression {
			r.Status, r.Code, r.Detail, r.NextAction = "attention", "app_postgres_regression",
				"Retained PostgreSQL spans regressed across the app during this window. Compare the release and wake timestamps with the affected requests.", "inspect_app_dependency_latency"
			return
		}
		observedErrors = observedErrors || group.ErrorCalls > 0
	}
	budgetFinding := r.ConnectionBudget.rolloutFinding()
	switch {
	case observedErrors:
		r.Status, r.Code, r.Detail, r.NextAction = "attention", "app_postgres_errors_observed",
			"Retained PostgreSQL spans include errors across the app. Inspect the affected requests and correlate them with the scoped release and wake history.", "inspect_affected_requests"
	case r.LivePressure != nil && r.LivePressure.LockFinding != nil:
		finding := r.LivePressure.LockFinding
		r.Status, r.Code, r.Detail, r.NextAction = "attention", finding.Code, finding.Detail, finding.NextAction
	case budgetFinding != "":
		r.Status, r.Code, r.Detail, r.NextAction = "attention", r.ConnectionBudget.Code, budgetFinding, r.ConnectionBudget.NextAction
	case r.Dependencies.Status != "observed":
		r.Status, r.Code, r.Detail, r.NextAction = "inconclusive", r.Dependencies.Code,
			"The report has insufficient app-side PostgreSQL evidence. Review diagnostic access or trace coverage.", "review_app_trace_coverage"
	case r.Health.Status != "observed" || r.Release.Status == "unavailable" || r.Activity.Status == "unavailable" || r.Dependencies.Truncated || r.Dependencies.RetentionClamped:
		r.Status, r.Code, r.Detail, r.NextAction = "inconclusive", "partial_incident_evidence",
			"Some evidence is stale, missing, or truncated. Follow the available sources for the affected time window.", "review_incident_evidence"
	default:
		r.Status, r.Code, r.Detail, r.NextAction = "observed", "no_regression_in_sample",
			"The retained PostgreSQL span sample shows no regression. Check request traces from the timeouts to narrow the investigation.", "inspect_affected_requests"
	}
}
