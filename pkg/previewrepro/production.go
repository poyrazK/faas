package previewrepro

import (
	"context"
	"net/http"
	"net/url"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/productionregression"
	"github.com/onebox-faas/faas/pkg/safetext"
)

type ProductionRepair struct {
	App                string `json:"app"`
	AppID              string `json:"app_id"`
	PromotionAttemptID string `json:"promotion_attempt_id,omitempty"`
	IncidentID         string `json:"incident_id,omitempty"`
	ComparisonID       string `json:"comparison_id,omitempty"`
	FixtureSHA256      string `json:"fixture_sha256,omitempty"`
	DeploymentID       string `json:"deployment_id"`
	Repository         string `json:"repository"`
	CommitSHA          string `json:"commit_sha"`
	SourceRoot         string `json:"source_root"`
	Method             string `json:"method"`
	Path               string `json:"path"`
	RecordedHTTPStatus int    `json:"recorded_http_status"`
}

type ProductionRepairHandoff struct {
	ProductionRepair
	StartRepairCommand string `json:"start_repair_command"`
}

func (p ProductionRepair) Handoff() *ProductionRepairHandoff {
	return &ProductionRepairHandoff{ProductionRepair: p,
		StartRepairCommand: p.Command("../"+p.App+"-repair") + " --fetch --json"}
}

// FirstFailingRepair resolves the exact retained observation at a confirmed
// boundary using the same receipt and source checks as release repair.
func FirstFailingRepair(ctx context.Context, client *api.Client, app api.AppResponse, result productionregression.Result) (*ProductionRepairHandoff, error) {
	first := result.FirstFailing
	if result.Outcome != "confirmed" || first == nil {
		return nil, nil
	}
	proof, err := client.GetPromotionFailure(ctx, app.Slug, app.ID, first.AttemptID)
	if err != nil {
		return nil, err
	}
	if !proof.MatchesExpectedDeployment(first.DeploymentID) || proof.ProductionVerificationPath() != result.CheckPath ||
		proof.HTTPStatus != first.HTTPStatus || !proof.CheckedAt.Equal(first.CheckedAt) {
		return nil, productionRepairUnavailable("The retained failure no longer matches the first failing production check.")
	}
	repair, err := ForProductionFailure(ctx, client, app, first.AttemptID, proof)
	if err != nil {
		return nil, err
	}
	return repair.Handoff(), nil
}

// ForProductionFailure uses the deployment that answered the recorded
// production check, even when a different release now serves traffic.
// The production verifier issues a GET and records its exact URL.
func ForProductionFailure(ctx context.Context, client *api.Client, app api.AppResponse, attempt string, failure api.PromotionServingVerification) (ProductionRepair, error) {
	route, err := url.Parse(failure.URL)
	if err != nil || route.Scheme != "https" || route.Host == "" || route.User != nil ||
		route.RawQuery != "" || route.ForceQuery || route.Fragment != "" || !api.ValidProbePath(route.EscapedPath()) {
		return ProductionRepair{}, productionRepairUnavailable("The production check has no reproducible HTTP path.")
	}
	if !supportsProductionRepair(app) || !api.ValidDeploymentAttemptID(attempt) ||
		failure.Status != api.PromotionServingFailed || !failure.MatchesExpectedDeployment(failure.ObservedDeploymentID) ||
		failure.HTTPStatus < 300 || failure.HTTPStatus > 599 {
		return ProductionRepair{}, productionRepairUnavailable("Local repair requires an attributed production failure from an HTTP app.")
	}
	return productionRepairSource(ctx, client, app, ProductionRepair{
		PromotionAttemptID: attempt, DeploymentID: failure.ObservedDeploymentID,
		Path: route.EscapedPath(), RecordedHTTPStatus: failure.HTTPStatus,
	})
}

// ForRegressionIncident uses the failed sample recorded at detection. The
// incident keeps that status and release identity when request telemetry expires.
func ForRegressionIncident(ctx context.Context, client *api.Client, app api.AppResponse, id string, detail api.IncidentDetail) (ProductionRepair, error) {
	_, valid := api.RegressionIncidentKey(id)
	regression := detail.Regression
	if !valid || !supportsProductionRepair(app) || detail.Incident.ID != id ||
		detail.Incident.Source != api.IncidentSourceRegression || detail.Incident.App != app.Slug ||
		regression == nil || regression.AppID != app.ID ||
		!regression.MatchesRollbackPair(detail.Incident.DeploymentID, regression.BaselineDeploymentID) {
		return ProductionRepair{}, productionRepairUnavailable("The incident must identify a production regression for this HTTP app.")
	}
	path := regression.RollbackPath()
	if path == "" {
		return ProductionRepair{}, productionRepairUnavailable("The incident must record a literal GET path for local repair.")
	}
	sample := regression.Sample
	if sample == nil || !api.ValidDeploymentResponseCheckID(sample.TelemetryID) ||
		sample.HTTPStatus < 500 || sample.HTTPStatus >= 600 || regression.WindowStart.IsZero() ||
		sample.ReceivedAt.Before(regression.WindowStart) || !sample.ReceivedAt.Before(regression.WindowEnd) {
		return ProductionRepair{}, productionRepairUnavailable("The incident has no exact failed request sample in its detector window.")
	}
	return productionRepairSource(ctx, client, app, ProductionRepair{
		IncidentID: id, DeploymentID: regression.DeploymentID, Path: path, RecordedHTTPStatus: sample.HTTPStatus,
	})
}

func supportsProductionRepair(app api.AppResponse) bool {
	return api.ValidAppSlug(app.Slug) && app.SupportsProductionServingVerification() &&
		app.Type == "app" && app.Manifest.EffectiveExecutionMode() == api.ExecutionModeRequest
}

func productionRepairSource(ctx context.Context, client *api.Client, app api.AppResponse, repair ProductionRepair) (ProductionRepair, error) {
	deployment, err := client.GetDeployment(ctx, repair.DeploymentID)
	if err != nil {
		return ProductionRepair{}, err
	}
	root := deployment.SourceRoot
	if root == "" {
		root = "."
	}
	repo, pinned := apihostingreceipt.PinnedPreviewRepository(deployment)
	expected, expectedErr := uuid.Parse(repair.DeploymentID)
	observed, observedErr := uuid.Parse(deployment.ID)
	if deployment.AppID != app.ID || expectedErr != nil || observedErr != nil || expected == uuid.Nil || observed != expected ||
		(deployment.Scope != "" && deployment.Scope != api.DefaultEnvScope) || deployment.Kind != "github" ||
		!pinned || !api.ValidSourceConfigurationCommit(deployment.CommitSHA) || !api.ValidPreviewReproductionRoot(root) ||
		len(deployment.Companions) != 0 || len(deployment.OverrideMainDependsOn) != 0 {
		return ProductionRepair{}, productionRepairUnavailable("The failed release must have one HTTP workload and an exact GitHub source revision.")
	}
	repair.App, repair.AppID = app.Slug, app.ID
	repair.DeploymentID, repair.Repository = deployment.ID, repo
	repair.CommitSHA, repair.SourceRoot, repair.Method = deployment.CommitSHA, root, http.MethodGet
	return repair, nil
}

func (p ProductionRepair) Command(path string) string {
	selector := " --from-promotion " + p.PromotionAttemptID
	if p.IncidentID != "" {
		selector = " --from-incident " + p.IncidentID
	}
	if p.ComparisonID != "" {
		selector = " --from-comparison " + p.ComparisonID
	}
	return "gregale release repair --app " + safetext.ShellSingleQuote(p.App) +
		selector + " --path " + safetext.ShellSingleQuote(path)
}

func productionRepairUnavailable(detail string) error {
	return &api.APIError{Problem: *api.NewProblem(http.StatusConflict, "production_repair_unavailable", "Local repair unavailable", detail)}
}
