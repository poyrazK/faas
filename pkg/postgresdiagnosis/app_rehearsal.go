package postgresdiagnosis

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// AppRehearsalProbeLastPassing selects the last completed passing rehearsal.
const AppRehearsalProbeLastPassing = "last-passing"

// AppRehearsalRequest selects a restore point and the expected bytes of a
// successful GET on the disposable workload.
type AppRehearsalRequest struct {
	PointInTime        time.Time `json:"point_in_time,omitzero"`
	ProbePath          string    `json:"probe_path,omitempty"`
	ExpectedBodySHA256 string    `json:"expected_body_sha256,omitempty"`
	selectLatest       bool
	probeFrom          string
}

func ParseAppRehearsalRequest(point, path, digest, probeFrom string) (AppRehearsalRequest, error) {
	request := AppRehearsalRequest{
		ProbePath: path, ExpectedBodySHA256: digest, selectLatest: point == "latest", probeFrom: probeFrom,
	}
	if !request.selectLatest {
		at, err := time.Parse(time.RFC3339Nano, point)
		if err != nil || at.IsZero() {
			return AppRehearsalRequest{}, api.ErrValidation("point_in_time must be an exact RFC3339 timestamp or latest")
		}
		request.PointInTime = at.UTC().Truncate(time.Microsecond)
	}
	return request, request.validate()
}

func (r AppRehearsalRequest) validate() error {
	switch {
	case r.PointInTime.IsZero() && !r.selectLatest:
		return api.ErrValidation("point_in_time is required")
	case r.selectLatest && !r.PointInTime.IsZero():
		return api.ErrValidation("select latest or an exact timestamp for point_in_time")
	case r.probeFrom != "" && r.probeFrom != AppRehearsalProbeLastPassing && !api.ValidPostgresAppRehearsalID(r.probeFrom):
		return api.ErrValidation("probe source must be a lowercase rehearsal UUID or last-passing")
	case r.probeFrom != "" && (r.ProbePath != "" || r.ExpectedBodySHA256 != ""):
		return api.ErrValidation("select either a previous probe or an explicit path and expected body SHA-256")
	case r.ProbePath == "" && r.ExpectedBodySHA256 == "":
		return nil
	case !api.ValidStagedProductionVerificationPath(r.ProbePath) || strings.Contains(r.ProbePath, "%"):
		return api.ErrValidation("probe_path must be a literal app-relative path without query parameters")
	case !api.ValidRestoreIdentityDigest(r.ExpectedBodySHA256):
		return api.ErrValidation("expected_body_sha256 must contain 64 lowercase hexadecimal characters")
	default:
		return nil
	}
}

// AppRehearsalProbeSetup names the inputs for a first rehearsal probe.
type AppRehearsalProbeSetup struct {
	CLIFlags  []string `json:"cli_flags"`
	MCPFields []string `json:"mcp_fields"`
}

type AppRehearsalPlan struct {
	AppRehearsalRequest
	ProbeSourceRunID    string                                         `json:"probe_source_run_id,omitempty"`
	ProbeSetup          *AppRehearsalProbeSetup                        `json:"probe_setup,omitempty"`
	Organization        string                                         `json:"organization,omitempty"`
	App                 string                                         `json:"app"`
	AppID               string                                         `json:"app_id"`
	Scope               string                                         `json:"scope"`
	ProjectID           string                                         `json:"project_id,omitempty"`
	EnvironmentID       string                                         `json:"environment_id,omitempty"`
	SourceDatabaseID    string                                         `json:"source_database_id"`
	ConfigurationHash   string                                         `json:"configuration_hash,omitempty"`
	ServingDeploymentID string                                         `json:"serving_deployment_id,omitempty"`
	SourceBinding       *api.AppResourceInventoryBinding               `json:"source_binding,omitempty"`
	RestoreReadiness    *api.ManagedPostgresRestoreReadiness           `json:"restore_readiness,omitempty"`
	BranchCapacity      *api.ManagedPostgresRestoreDrillBranchCapacity `json:"branch_capacity,omitempty"`
	CopyTTLSeconds      int64                                          `json:"copy_ttl_seconds,omitempty"`
	PlannedAccess       string                                         `json:"planned_access"`
	ExecutionStatus     string                                         `json:"execution_status"`
	Admission           *api.PostgresAppRehearsalAdmission             `json:"admission,omitempty"`
	CheckedAt           time.Time                                      `json:"checked_at"`
	Status              string                                         `json:"status"`
	Code                string                                         `json:"code"`
	Detail              string                                         `json:"detail"`
	NextAction          string                                         `json:"next_action"`
}

// ReadAppRehearsalPlan checks the selected release, scoped runtime binding,
// and restore eligibility for an isolated copy. Hosted execution is a separate
// capability.
func ReadAppRehearsalPlan(ctx context.Context, client *api.Client, target IncidentTarget, request AppRehearsalRequest) (AppRehearsalPlan, error) {
	request.PointInTime = request.PointInTime.UTC().Truncate(time.Microsecond)
	if err := request.validate(); err != nil {
		return AppRehearsalPlan{}, err
	}
	if !api.ValidAppSlug(target.App) || api.IsPreviewAppSlug(target.App) ||
		!api.ValidDeploymentResponseCheckID(target.AppID) || !api.ValidDeploymentResponseCheckID(target.DatabaseID) ||
		(target.Scope != api.DefaultEnvScope && !api.ValidProjectEnvironmentSlug(target.Scope)) {
		return AppRehearsalPlan{}, api.ErrValidation("select an HTTP app, environment and managed PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	plan := AppRehearsalPlan{
		AppRehearsalRequest: request, App: target.App, AppID: target.AppID,
		Scope: target.Scope, Organization: target.Organization, SourceDatabaseID: target.DatabaseID,
		PlannedAccess: "read_only", ExecutionStatus: "unavailable",
	}
	result := func(status, code, detail, next string) (AppRehearsalPlan, error) {
		plan.CheckedAt = time.Now().UTC()
		plan.Status, plan.Code, plan.Detail, plan.NextAction = status, code, detail, next
		if status == "blocked" && next == "configure_http_check" {
			plan.ProbeSetup = &AppRehearsalProbeSetup{
				CLIFlags:  []string{"--path", "--expect-body-file"},
				MCPFields: []string{"probe_path", "expected_body_sha256"},
			}
		}
		return plan, nil
	}
	environment := ""
	if target.Scope != api.DefaultEnvScope {
		environment = target.Scope
	}
	var app api.AppResponse
	var err error
	if environment == "" {
		app, err = client.GetApp(ctx, target.App)
	} else {
		app, err = client.GetAppInEnvironment(ctx, target.App, environment)
	}
	if err != nil {
		return AppRehearsalPlan{}, err
	}
	if app.ID != target.AppID || app.Slug != target.App ||
		target.ProjectID != "" && app.ProjectID != target.ProjectID {
		return result("unknown", "app_identity_changed", "The app identity changed while planning the rehearsal.", "refresh_rehearsal_plan")
	}
	if app.Type != "app" || app.WorkloadClass != "" && app.WorkloadClass != "http" && app.WorkloadClass != "graphql" {
		return result("blocked", "unsupported_workload", "App recovery rehearsals support one HTTP application.", "select_http_app")
	}

	review, err := ReadReleaseReview(ctx, client, target.App, target.Scope)
	if err != nil || !rehearsalReleaseMatches(review, target, app) {
		return result("unknown", "release_metadata_unavailable", "Gregale could not verify the serving release for this environment.", "review_serving_release")
	}
	plan.ProjectID, plan.EnvironmentID = review.ProjectID, review.EnvironmentID
	switch len(review.ServingDeploymentIDs) {
	case 0:
		return result("blocked", "no_serving_release", "This environment has no serving release.", "select_serving_environment")
	case 1:
		if !api.ValidDeploymentResponseCheckID(review.ServingDeploymentIDs[0]) {
			return result("unknown", "release_metadata_unavailable", "Gregale could not verify the serving deployment ID.", "review_serving_release")
		}
	default:
		return result("blocked", "multiple_serving_releases", "Choose an environment with a single serving release.", "review_serving_release")
	}
	plan.ServingDeploymentID = review.ServingDeploymentIDs[0]
	plan.ConfigurationHash = review.ConfigurationHash

	runtime, known := readRehearsalBindings(ctx, client, target, review, environment)
	if !known {
		return result("unknown", "binding_inventory_unverified", "Gregale could not verify a complete PostgreSQL binding inventory.", "review_postgres_bindings")
	}
	if len(runtime) != 1 || runtime[0].DatabaseID != target.DatabaseID {
		return result("blocked", "unsupported_binding", "The selected database must be the app's only runtime PostgreSQL binding in this environment.", "select_single_database_binding")
	}
	selected := runtime[0]
	switch selected.Access {
	case "read_write", "read_only", "session":
	default:
		return result("blocked", "unsupported_binding", "The selected runtime binding does not use a supported PostgreSQL access mode.", "review_postgres_bindings")
	}
	plan.SourceBinding = &selected
	if selected.State != "ready" || selected.RotationPending {
		return result("blocked", "binding_not_ready", "Wait for the selected runtime binding and its credential changes to finish.", "review_postgres_bindings")
	}

	restore, err := client.PlanManagedPostgresRestoreDrill(ctx, target.Organization, target.DatabaseID, api.ManagedPostgresRestoreDrillPlanRequest{
		PointInTime: request.PointInTime, AppRehearsal: true,
	})
	if err != nil {
		return result("unknown", "restore_preflight_unavailable", "Gregale could not read restore eligibility for the selected database.", "review_restore_readiness")
	}
	plan.RestoreReadiness, plan.BranchCapacity, plan.CopyTTLSeconds = restore.RestoreReadiness, restore.BranchCapacity, restore.CopyTTLSeconds
	if restore.Status != "ready" {
		code := restore.Code
		if code == "restore_drill_point_outside_window" {
			code = "restore_point_unavailable"
		}
		return result(restore.Status, code, restore.Detail, restore.NextAction)
	}
	if request.selectLatest {
		point, valid := plannedAppRehearsalPoint(restore)
		if !valid {
			return result("unknown", "restore_window_unknown", "Gregale could not verify the proposed restore point against the reported restore window.", "review_restore_readiness")
		}
		plan.PointInTime = point
		plan.selectLatest = false
	}

	probeRunID := request.probeFrom
	if probeRunID == AppRehearsalProbeLastPassing {
		// The age limit applies to the evidence verdict. Probe reuse uses the
		// last completed passing receipt even when the verdict is stale.
		check, err := client.GetPostgresAppRehearsalCheck(ctx, target.App, target.Scope, target.DatabaseID, 24*time.Hour)
		last := check.LastSuccess
		if err != nil || check.AppID != target.AppID || check.ProjectID != review.ProjectID || check.EnvironmentID != review.EnvironmentID ||
			(last == nil && check.Status == "unknown") ||
			(last != nil && (last.FinishedAt.IsZero() || last.FinishedAt.After(check.EvaluatedAt))) {
			return result("unknown", "rehearsal_probe_history_unavailable", "Gregale could not verify the last passing rehearsal for this target.", "retry_rehearsal_plan")
		}
		if last == nil {
			return result("blocked", "rehearsal_probe_missing", "No reusable passing probe is available for this app, database and environment. Supply a database-backed GET path and the expected response body SHA-256.", "configure_http_check")
		}
		probeRunID = last.ID
	}

	var probe api.PostgresAppRehearsalProbe
	if probeRunID != "" {
		probe, err = client.GetPostgresAppRehearsalProbe(ctx, target.App, probeRunID, target.DatabaseID, review)
		if err != nil {
			var problem *api.APIError
			if errors.As(err, &problem) && (problem.Problem.Status == http.StatusNotFound || problem.Problem.Status == http.StatusConflict) {
				return result("blocked", "rehearsal_probe_not_eligible", "Choose a completed passing rehearsal for this app, database and environment, or supply an explicit HTTP check.", "select_passing_rehearsal")
			}
			return result("unknown", "rehearsal_probe_unavailable", "Gregale could not verify the reusable HTTP check.", "retry_rehearsal_plan")
		}
	}

	freshBindings, known := readRehearsalBindings(ctx, client, target, review, environment)
	fresh, err := ReadReleaseReview(ctx, client, target.App, target.Scope)
	if !known || !slices.Equal(runtime, freshBindings) || err != nil || !rehearsalReleaseMatches(fresh, target, app) ||
		fresh.ProjectID != review.ProjectID || fresh.EnvironmentID != review.EnvironmentID ||
		fresh.ConfigurationHash != review.ConfigurationHash || fresh.WorkloadConfigHash != review.WorkloadConfigHash ||
		fresh.WorkloadRevision != review.WorkloadRevision || !slices.Equal(fresh.ServingDeploymentIDs, review.ServingDeploymentIDs) {
		plan.ServingDeploymentID, plan.ConfigurationHash, plan.SourceBinding = "", "", nil
		return result("unknown", "rehearsal_target_changed", "Gregale could not confirm that the serving release and runtime binding stayed fixed during planning.", "refresh_rehearsal_plan")
	}
	if probe.RunID != "" {
		plan.ProbeSourceRunID, plan.ProbePath, plan.ExpectedBodySHA256 = probe.RunID, probe.ProbePath, probe.ExpectedSHA256
		plan.probeFrom = ""
	}
	if plan.ProbePath == "" {
		return result("blocked", "http_check_required", "Supply a database-backed GET path and the expected response body SHA-256.", "configure_http_check")
	}
	admission, err := client.CheckPostgresAppRehearsalAdmission(ctx, target.App, api.PostgresAppRehearsalTarget{
		Scope: plan.Scope, ProjectID: plan.ProjectID, EnvironmentID: plan.EnvironmentID,
		AppID: plan.AppID, DeploymentID: plan.ServingDeploymentID, ConfigurationHash: plan.ConfigurationHash,
		SourceDatabaseID: plan.SourceDatabaseID, SourceBindingID: selected.ID, EnvironmentKey: selected.EnvironmentKey,
		PointInTime: plan.PointInTime,
	})
	if err != nil {
		admission = api.PostgresAppRehearsalAdmission{
			Status: api.PostgresRehearsalAdmissionUnknown, Code: "rehearsal_admission_unverified",
			Detail:     "Gregale could not confirm hosted rehearsal admission with this API.",
			NextAction: "retry_rehearsal_plan", CheckedAt: time.Now().UTC(),
		}
	}
	plan.ExecutionStatus, plan.Admission = admission.Status, &admission
	return result("ready", "rehearsal_preflight_ready", "The serving release, runtime binding and restore preflight support the proposed inputs.", admission.NextAction)
}

// RehearsalRestorePoint returns the exact timestamp accepted by restore-switch
// previews. Reject receipts that would lose precision during restore selection.
func RehearsalRestorePoint(receipt api.PostgresAppRehearsal) (string, error) {
	point := receipt.PointInTime.UTC()
	if point.IsZero() || !point.Equal(point.Truncate(time.Microsecond)) {
		return "", api.ErrValidation("rehearsal receipt did not record an exact restore point")
	}
	return point.Format(time.RFC3339Nano), nil
}

func plannedAppRehearsalPoint(restore api.ManagedPostgresRestoreDrillPlan) (time.Time, bool) {
	readiness := restore.RestoreReadiness
	if restore.PointInTime == nil || readiness == nil {
		return time.Time{}, false
	}
	point := restore.PointInTime.UTC()
	if point.IsZero() || !point.Equal(point.Truncate(time.Microsecond)) || !point.Before(restore.EvaluatedAt) {
		return time.Time{}, false
	}
	if readiness.Range == nil && restore.Code == api.RestoreRehearsalPolicyCandidate && readiness.Status == "unknown" {
		window := readiness.ConfiguredWindowSeconds
		if readiness.EffectiveWindowSeconds != nil {
			window = *readiness.EffectiveWindowSeconds
		}
		return point, window > 0 && restore.EvaluatedAt.Sub(point).Seconds() <= float64(window)
	}
	if readiness.Range == nil || (readiness.Status != "available" && readiness.Status != "limited") {
		return time.Time{}, false
	}
	first, firstErr := time.Parse(time.RFC3339Nano, readiness.Range.Earliest)
	last, lastErr := time.Parse(time.RFC3339Nano, readiness.Range.Latest)
	return point, firstErr == nil && lastErr == nil && !point.Before(first) && point.Before(last)
}

func rehearsalReleaseMatches(review api.AppReleaseReview, target IncidentTarget, app api.AppResponse) bool {
	return review.AppID == target.AppID && Scope(review.Scope) == target.Scope &&
		(target.Scope == api.DefaultEnvScope || app.ProjectID != "" && review.ProjectID == app.ProjectID && api.ValidDeploymentResponseCheckID(review.EnvironmentID)) &&
		(target.EnvironmentID == "" || review.EnvironmentID == target.EnvironmentID) &&
		api.ValidRestoreIdentityDigest(review.ConfigurationHash) && review.ServingDeploymentIDs != nil
}

func readRehearsalBindings(ctx context.Context, client *api.Client, target IncidentTarget, review api.AppReleaseReview, environment string) ([]api.AppResourceInventoryBinding, bool) {
	page, err := client.GetAppResourceInventory(ctx, target.App, "databases", environment, api.AppResourceInventoryMaxPage, 0)
	if err != nil || page.SchemaVersion != 1 || page.Kind != "databases" || page.AppID != target.AppID || page.Scope != target.Scope ||
		page.ProjectID != review.ProjectID || page.EnvironmentID != review.EnvironmentID || page.Offset != 0 ||
		page.Items == nil || len(page.Items) > api.AppResourceInventoryMaxPage || page.Total != int64(len(page.Items)) || page.HasMore || page.NextOffset != nil {
		return nil, false
	}
	runtime := make([]api.AppResourceInventoryBinding, 0, len(page.Items))
	for _, item := range page.Items {
		binding := item.Binding
		if item.AppID != target.AppID || item.Scope != target.Scope || binding == nil ||
			binding.AppID != target.AppID || binding.Scope != target.Scope || binding.DatabaseID != item.ID ||
			!api.ValidDeploymentResponseCheckID(binding.ID) || !api.ValidDeploymentResponseCheckID(binding.DatabaseID) ||
			binding.EnvironmentKey == "" || binding.Access == "" || binding.State == "" {
			return nil, false
		}
		if binding.Access != "migration" {
			runtime = append(runtime, *binding)
		}
	}
	return runtime, true
}
