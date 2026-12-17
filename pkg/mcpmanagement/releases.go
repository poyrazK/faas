package mcpmanagement

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/comparisonabort"
	"github.com/onebox-faas/faas/pkg/comparisonadvance"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/productionregression"
)

// Expiring review handles. Durable remote grants can retain them on restart.
// Platform quotas remain in pkg/api/limits.go.
const releasePlanTTL = 15 * time.Minute
const maxReleasePlans = 256

type releasePlan struct {
	RequestBaseline         *releaseBaseline                          `json:"request_baseline,omitempty"`
	ApplyIfApproved         *savedPlanReference                       `json:"apply_if_approved,omitempty"`
	VerifyAfterApply        *reviewToolInputs                         `json:"verify_after_apply,omitempty"`
	ComparisonAdvance       *comparisonadvance.Review                 `json:"comparison_advance,omitempty"`
	ComparisonAbort         *comparisonabort.Review                   `json:"comparison_abort,omitempty"`
	Operation               *operationPlan                            `json:"operation,omitempty"`
	PostgresCapacity        *postgresdiagnosis.RolloutCapacityPreview `json:"postgres_capacity,omitempty"`
	Regression              *regressionActionPlan                     `json:"regression_triage,omitempty"`
	regressionResult        *api.DebugRegressionReview
	Budgets                 *routeBudgetPlan `json:"route_budgets,omitempty"`
	budgetResult            *api.EnvironmentRouteBudgets
	ID                      string                                  `json:"plan_id"`
	Action                  string                                  `json:"action"`
	AccountID               string                                  `json:"account_id"`
	APIBase                 string                                  `json:"api_base"`
	Profile                 string                                  `json:"profile"`
	AppID                   string                                  `json:"app_id"`
	App                     string                                  `json:"app"`
	Scope                   string                                  `json:"scope"`
	Project                 string                                  `json:"project,omitempty"`
	ProjectID               string                                  `json:"project_id,omitempty"`
	EnvironmentID           string                                  `json:"environment_id,omitempty"`
	ConfigurationHash       string                                  `json:"configuration_hash"`
	WorkloadRevision        int64                                   `json:"workload_revision,omitempty"`
	WorkloadConfigHash      string                                  `json:"workload_config_hash,omitempty"`
	Image                   string                                  `json:"image,omitempty"`
	Source                  *api.SourceReviewResponse               `json:"source,omitempty"`
	RolloutMode             string                                  `json:"rollout_mode,omitempty"`
	RolloutPolicy           *rolloutPolicy                          `json:"rollout_policy,omitempty"`
	PredecessorDeploymentID string                                  `json:"predecessor_deployment_id,omitempty"`
	ServiceRecovery         *api.ServiceRolloutRecoveryReceipt      `json:"service_recovery,omitempty"`
	RequestedRef            string                                  `json:"requested_ref,omitempty"`
	PullRequestURL          string                                  `json:"pull_request_url,omitempty"`
	PromotionAttemptID      string                                  `json:"promotion_attempt_id,omitempty"`
	RollbackComparisonID    string                                  `json:"comparison_id,omitempty"`
	RegressionIncidentID    string                                  `json:"incident_id,omitempty"`
	RollbackPath            string                                  `json:"rollback_verify_path,omitempty"`
	RollbackPassing         *productionregression.Observation       `json:"last_passing,omitempty"`
	RollbackChecks          []api.BindingCheckFinding               `json:"rollback_checks,omitempty"`
	PreviewRolloutURL       string                                  `json:"preview_rollout_url,omitempty"`
	StagedPreviewRoute      *api.StagedPreviewPromotion             `json:"staged_preview_route,omitempty"`
	VerifyProduction        bool                                    `json:"verify_production,omitempty"`
	RepairVerification      *api.ProductionRepairVerificationTarget `json:"repair_verification,omitempty"`
	AsyncRepairVerification bool                                    `json:"async_repair_verification,omitempty"`
	RepairPath              string                                  `json:"repair_path,omitempty"`
	StagedResponse          *apihostingreceipt.StagedResponse       `json:"staged_response,omitempty"`
	TargetDeploymentID      string                                  `json:"target_deployment_id,omitempty"`
	ExpectedCurrentID       string                                  `json:"expected_current_deployment_id"`
	Reason                  string                                  `json:"reason"`
	TrafficEffect           string                                  `json:"traffic_effect"`
	ExpiresAt               time.Time                               `json:"expires_at"`
	LocalSource             *localSourcePlan                        `json:"local_source,omitempty"`
	HostedFirstDeploy       bool                                    `json:"hosted_first_deploy,omitempty"`
	EnvChange               *envChangePlan                          `json:"env_change,omitempty"`
	Provision               *provisionPlan                          `json:"provision,omitempty"`
	// AgentBudget is what the change would cost the calling agent and
	// whether a person would be asked first (ADR-20261111114059,
	// amendment 2026-11-13); absent for credentials no budget limits.
	AgentBudget                *api.AgentBudgetPreview `json:"agent_budget,omitempty"`
	localReceipt               any
	failure                    *planFailure
	configReceipt              *api.EnvBatchResponse
	localInFlight              bool
	firstDeployRecoveryUntil   time.Time
	firstDeploySettingsPending bool
	uploadApproval             *pendingUploadApproval
	appHash                    [32]byte
	latestID                   string
	attempted                  bool
	result                     *api.DeploymentResponse
	promoted                   *api.DeploymentResponse
	promotionAttempted         bool
	promotionApprovalID        string
	review                     *api.AppReleaseReview
	resourcePlan               api.Plan
	// budgeted: the credential pays from an agent budget, so a priced
	// change is previewed. Not persisted.
	budgeted bool
}

type planDeployArgs struct {
	PreflightDigest string `json:"preflight_digest,omitempty" jsonschema:"From gregale_preflight. Reject a changed candidate or release baseline."`
	App             string `json:"app" jsonschema:"App slug"`
	Image           string `json:"image" jsonschema:"Immutable OCI image reference ending in @sha256:<64 lowercase hex digits>"`
	Reason          string `json:"reason" jsonschema:"Reviewable release reason; at most 280 characters"`
	Project         string `json:"project,omitempty" jsonschema:"Required for named environments"`
	Environment     string `json:"environment,omitempty" jsonschema:"Omit for default"`
	PostgresPoolMax *int64 `json:"postgres_pool_max,omitempty" jsonschema:"Total PostgreSQL connections per candidate replica per bound database (1–1000). Optional advisory rollout assumption. Requires managed PostgreSQL read access."`
}

type planRollbackArgs struct {
	ExpectedAppID               string `json:"expected_app_id,omitempty" jsonschema:"Incident bundle or release comparison"`
	ComparisonID                string `json:"comparison_id,omitempty" jsonschema:"Failed repair pins predecessor and GET"`
	ExpectedCurrentDeploymentID string `json:"expected_current_deployment_id,omitempty" jsonschema:"Must still be serving"`
	PromotionAttemptID          string `json:"promotion_attempt_id,omitempty" jsonschema:"Failed promotion and predecessor"`
	LastPassingDeploymentID     string `json:"last_passing_deployment_id,omitempty" jsonschema:"Baseline, requires promotion_attempt_id"`
	IncidentID                  string `json:"incident_id,omitempty" jsonschema:"Regression selects failure, baseline and GET"`
	App                         string `json:"app"`
	TargetDeploymentID          string `json:"target_deployment_id,omitempty" jsonschema:"Retained release"`
	Reason                      string `json:"reason" jsonschema:"Max 280 characters"`
}

type applyArgs struct {
	PlanID string `json:"plan_id" jsonschema:"Reuse reviewed ID"`
}

type waitArgs struct {
	App                string `json:"app" jsonschema:"Slug"`
	DeploymentID       string `json:"deployment_id"`
	WaitSeconds        int    `json:"wait_seconds,omitempty" jsonschema:"1–45 (default 20)"`
	Project            string `json:"project,omitempty"`
	Environment        string `json:"environment,omitempty" jsonschema:"Requires project. Omit both for default."`
	Until              string `json:"until,omitempty" jsonschema:"production_verified checks serving identity"`
	PromotionAttemptID string `json:"promotion_attempt_id,omitempty" jsonschema:"Reuse on resume"`
}

func registerReleases(s *mcp.Server, m *management) {
	registerWorkloadRollouts(s, m)
	register(s, m, "gregale_plan_source_deploy", "Review a connected GitHub source deployment. Resolve a branch once to an exact commit, pin repository/installation identities and target configuration, then apply with gregale_apply_deploy at zero traffic for request mode. For service/worker specify rollout_mode and apply with gregale_apply_workload_rollout; activation follows native handoff/consumer replacement after build. Repository configuration declarations are not imported.", m.planSourceDeploy)
	register(s, m, "gregale_plan_deploy", "Preview an immutable image deployment in the default or an explicitly selected named project environment. Plan pins account, environment identity, configuration revision and current release for 15 minutes. With managed PostgreSQL read access, postgres_pool_max estimates additional rollout connections. Apply stages at zero traffic; promotion is separate.", m.planDeploy)
	register(s, m, "gregale_plan_rollback", "Review rollback by app slug. Apply needs writes and an unchanged release.", m.planRollback)
	register(s, m, "gregale_wait_deployment", "Poll the same deployment ID. At 0% it's staged. Check handoff for service or worker readiness.", m.waitDeployment)
	registerPromotionPlans(s, m)
	if !m.opts.AllowWrites {
		return
	}
	registerTool(s, m, "gregale_apply_deploy", "Apply a reviewed deploy plan, creating an idempotent zero-traffic revision. This can incur build/runtime costs. Use wait, then explicit promotion. Retry with the same plan ID after ambiguous errors.", false, m.applyDeploy)
	registerTool(s, m, "gregale_promote_deployment", "Promote a reviewed release if its predecessor still serves. Release gates and named-environment approvals apply.", false, m.promoteDeployment)
	registerTool(s, m, "gregale_apply_rollback", "Restore if current release matches. Reuse approved plan. Follow rollback_status or resume_rollback.", false, m.applyRollback)
}

var immutableImage = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]*@sha256:[a-f0-9]{64}$`)

func validateReason(app, reason string) error {
	if err := validateSegment(app, "app"); err != nil {
		return err
	}
	if reason == "" || !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > 280 {
		return invalid("invalid_argument", "reason must contain between 1 and 280 valid Unicode characters")
	}
	return nil
}

func (m *management) planDeploy(ctx context.Context, args planDeployArgs) (any, error) {
	if err := validateReason(args.App, args.Reason); err != nil {
		return nil, err
	}
	if len(args.Image) > 512 || !immutableImage.MatchString(args.Image) {
		return nil, invalid("invalid_argument", "image must be a digest-pinned OCI reference; tags, credentials, local paths, and mutable branches are not accepted")
	}
	var poolMax int64
	if args.PostgresPoolMax != nil {
		poolMax = *args.PostgresPoolMax
		if poolMax < 1 || poolMax > api.PostgresPoolMaxAccepted {
			return nil, invalid("invalid_argument", fmt.Sprintf("postgres_pool_max must be between 1 and %d", api.PostgresPoolMaxAccepted))
		}
	}
	p, err := m.captureScopedPlan(ctx, args.App, args.Project, args.Environment, args.Reason, "deploy")
	if err != nil {
		return nil, err
	}
	if err := p.checkPreflight(args.PreflightDigest, deployCandidate{Image: args.Image}); err != nil {
		return nil, err
	}
	p.Image, p.TrafficEffect = args.Image, "Stage a new revision at 0% traffic. Explicit promotion sends 100% to it only if the original serving release is unchanged."
	var capacity *postgresdiagnosis.RolloutCapacityPreview
	if m.hasCapability(api.ScopeManagedPostgresRead) && m.appIDAllowed(p.AppID) && p.ExpectedCurrentID != "" {
		target := postgresdiagnosis.IncidentTarget{App: p.App, AppID: p.AppID, Scope: p.Scope, ProjectID: p.ProjectID, EnvironmentID: p.EnvironmentID, Organization: m.client.ProjectOrganization()}
		candidate := postgresdiagnosis.NewRolloutCandidate(args.Image, "", "")
		capacity = postgresdiagnosis.ReadRolloutCapacity(ctx, m.client, target, p.review, candidate, poolMax)
	}
	saved, err := m.savePlan(p)
	if err != nil || capacity == nil {
		return saved, err
	}
	// Attach the expiring evidence to the review response only.
	limitPostgresCapacityResponse(&capacity.CapacityFindings)
	review := saved.(releasePlan)
	review.PostgresCapacity = capacity
	return review, nil
}

func (m *management) planRollback(ctx context.Context, args planRollbackArgs) (any, error) {
	if err := validateReason(args.App, args.Reason); err != nil {
		return nil, err
	}
	if args.LastPassingDeploymentID != "" && (!api.ValidDeploymentResponseCheckID(args.LastPassingDeploymentID) || !api.ValidDeploymentAttemptID(args.PromotionAttemptID)) {
		return nil, invalid("invalid_argument", "last_passing_deployment_id requires an exact deployment UUID and promotion_attempt_id")
	}
	if args.PromotionAttemptID != "" || args.IncidentID != "" || args.ComparisonID != "" {
		if args.ExpectedAppID != "" {
			return nil, invalid("invalid_argument", "expected_app_id requires an explicit retained rollback target")
		}
		return m.planEvidenceRollback(ctx, args)
	}
	if err := validateSegment(args.TargetDeploymentID, "target_deployment_id"); err != nil {
		return nil, err
	}
	if args.ExpectedAppID != "" && args.ExpectedCurrentDeploymentID == "" {
		return nil, invalid("invalid_argument", "include expected_current_deployment_id with the pinned app ID")
	}
	p, err := m.capturePlan(ctx, args.App, args.Reason, "rollback")
	if err != nil {
		return nil, err
	}
	if args.ExpectedAppID != "" && (args.ExpectedAppID != p.AppID || p.RolloutMode != api.ExecutionModeRequest) {
		return nil, invalid("baseline_scope_changed", "the captured request app no longer matches this rollback")
	}
	if args.ExpectedCurrentDeploymentID != "" && !promotionServingMatches(p.ExpectedCurrentID, args.ExpectedCurrentDeploymentID) {
		return nil, invalid("rollback_current_changed", "a different release is serving; inspect production before reviewing rollback")
	}
	d, err := m.client.GetDeployment(ctx, args.TargetDeploymentID)
	if err != nil {
		return nil, err
	}
	if !promotionServingMatches(d.ID, args.TargetDeploymentID) || d.AppID != p.AppID || normalizedScope(d.Scope) != p.Scope ||
		promotionServingMatches(d.ID, p.ExpectedCurrentID) || (d.Status != "superseded" && (d.Status != "live" || d.TrafficPercent != 0)) {
		return nil, invalid("invalid_target", "rollback target must be a retained, non-serving release of this app and default scope")
	}
	if p.ExpectedCurrentID == "" {
		return nil, invalid("invalid_target", "checked rollback requires a current serving release")
	}
	p.TargetDeploymentID, p.TrafficEffect = d.ID, "Restore the exact retained release after server-side integrity and binding checks; replace the current serving release."
	p.Image = d.ImageDigest
	saved, err := m.savePlan(p)
	if err != nil || args.ExpectedAppID == "" {
		return saved, err
	}
	// Return the verification inputs before apply so a lost reply cannot
	// strand the caller. Keep this session's catalog hints out of the journal.
	review := saved.(releasePlan)
	if tool := m.incidentRollbackApplyTool(ctx); tool != "" {
		review.ApplyIfApproved = &savedPlanReference{Tool: tool, Arguments: applyArgs{PlanID: review.ID}}
	}
	verify := m.reviewInputs(ctx, "gregale_verify_incident_recovery", map[string]string{
		"app": review.App, "rollback_plan_id": review.ID,
	}, "baseline")
	review.VerifyAfterApply = &verify
	return review, nil
}

func (m *management) capturePlan(ctx context.Context, slug, reason, action string) (*releasePlan, error) {
	return m.captureScopedPlan(ctx, slug, "", "", reason, action)
}

func (m *management) captureScopedPlan(ctx context.Context, slug, project, environment, reason, action string) (*releasePlan, error) {
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	app, env, err := m.appEnvironment(ctx, slug, project, environment, false)
	if err != nil {
		return nil, err
	}
	// Services have a separate replica/binding rollout contract. Never use a
	// function's manual traffic path to bypass it.
	if action == "deploy" && app.Manifest.EffectiveExecutionMode() != api.ExecutionModeRequest {
		return nil, invalid("unsupported_release", "service and worker image releases require their dedicated rollout workflow; use the CLI release command")
	}
	mode := app.Manifest.EffectiveExecutionMode()
	if action == "rollback" && mode == api.ExecutionModeWorker {
		return nil, invalid("unsupported_release", "worker rollback requires gregale_plan_workload_rollout with an exact retained image deployment; changing HTTP weights does not select worker consumers")
	}
	if action == "workload_rollout" && mode != api.ExecutionModeService && mode != api.ExecutionModeWorker || action == "service_abort" && mode != api.ExecutionModeService {
		return nil, invalid("unsupported_release", "this plan requires the matching service or worker execution mode")
	}
	health, err := m.scopedHealth(ctx, appArgs{App: slug, Project: project, Environment: environment})
	if err != nil {
		return nil, err
	}
	if account.ID == "" || app.ID == "" || app.Slug != slug || health.AppID != app.ID || normalizedScope(health.Scope) != normalizedScope(environment) {
		return nil, invalid("invalid_response", "API returned inconsistent account, app, or health identity")
	}
	if len(health.ServingDeploymentIDs) > 1 {
		return nil, invalid("release_split", "this workflow requires a single serving release; review the active traffic split in the CLI")
	}
	current := ""
	if len(health.ServingDeploymentIDs) == 1 {
		current = health.ServingDeploymentIDs[0]
	}
	hash, err := appConfigurationHash(app)
	if err != nil {
		return nil, err
	}
	var review api.AppReleaseReview
	if environment == "" {
		review, err = m.client.GetAppReleaseReview(ctx, slug)
	} else {
		review, err = m.client.GetAppReleaseReviewInEnvironment(ctx, slug, environment)
	}
	if err != nil {
		return nil, err
	}
	if review.AppID != app.ID || normalizedScope(review.Scope) != normalizedScope(environment) || (env.ID != "" && (review.EnvironmentID != env.ID || review.ProjectID != env.ProjectID)) || len(review.ConfigurationHash) != 64 || review.LatestDeploymentID != health.LatestDeploymentID || len(review.ServingDeploymentIDs) != len(health.ServingDeploymentIDs) || (len(review.ServingDeploymentIDs) == 1 && review.ServingDeploymentIDs[0] != current) {
		return nil, invalid("plan_stale", "App release changed during review; inspect and plan again")
	}
	p := &releasePlan{RolloutMode: mode, RolloutPolicy: captureRolloutPolicy(app), review: &review, Action: action, AccountID: account.ID, APIBase: m.opts.APIBase, Profile: m.opts.Profile, AppID: app.ID, App: slug, Scope: normalizedScope(environment), Project: project, ProjectID: env.ProjectID, EnvironmentID: env.ID, ConfigurationHash: review.ConfigurationHash, WorkloadRevision: review.WorkloadRevision, WorkloadConfigHash: review.WorkloadConfigHash, ExpectedCurrentID: current, Reason: reason, ExpiresAt: time.Now().Add(releasePlanTTL), appHash: hash, latestID: health.LatestDeploymentID}
	p.RequestBaseline = p.captureReleaseBaseline(health, time.Now().UTC())
	return p, nil
}

func appConfigurationHash(app api.AppResponse) ([32]byte, error) {
	app.DeploymentAvailability, app.BuildCacheHitRatePct, app.WorkloadClass = "", 0, ""
	app.LastScaleOutAt, app.LastScaleInAt, app.ParkedDeployment, app.OverflowNode = nil, nil, nil, nil
	data, err := json.Marshal(app)
	return sha256.Sum256(data), err
}

func normalizedScope(scope string) string {
	if scope == "" {
		return api.DefaultEnvScope
	}
	return scope
}

func (m *management) savePlan(p *releasePlan) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneReleasePlans()
	if len(m.plans)+len(m.environmentPlans) >= maxReleasePlans {
		return nil, invalid("plan_capacity", "connection has too many active release plans; wait for expiration")
	}
	id := make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	p.ID = hex.EncodeToString(id)
	if p.HostedFirstDeploy {
		if err := m.opts.uploads.retainFirstDeploy(p, m.opts.planNamespace); err != nil {
			return nil, err
		}
	}
	m.plans[p.ID] = p
	if err := m.persistPlans(); err != nil {
		return nil, err
	}
	return *p, nil
}

func (m *management) checkedPlan(ctx context.Context, id, action string) (*releasePlan, error) {
	if !m.opts.AllowWrites {
		return nil, invalid("writes_disabled", "restart the connection with --allow-writes to enable reviewed release actions")
	}
	p := m.plans[id]
	if p == nil || p.Action != action {
		if err := m.defaultAccess(true); err != nil {
			return nil, err
		}
		return nil, invalid("invalid_plan", "plan ID is unknown or belongs to a different action or connection")
	}
	if time.Now().After(p.ExpiresAt) {
		delete(m.plans, id)
		return nil, invalid("plan_expired", "plan expired; inspect existing deployments before creating a new plan")
	}
	environment := ""
	if p.Scope != api.DefaultEnvScope {
		environment = p.Scope
	}
	app, env, err := m.appEnvironment(ctx, p.App, p.Project, environment, true)
	if err != nil {
		return nil, err
	}
	if env.Protected && (action == "workload_rollout" || action == "service_abort") {
		return nil, invalid("approval_required", "protected targets require their approved environment release workflow")
	}
	if app.ID != p.AppID || env.ID != p.EnvironmentID || env.ProjectID != p.ProjectID {
		return nil, invalid("plan_stale", "app or environment identity changed; create a new plan")
	}
	if !m.appIDAllowed(p.AppID) {
		return nil, invalid("app_access_denied", "release plan is outside this connection's app consent")
	}
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	if account.ID != p.AccountID {
		return nil, invalid("account_changed", "account identity changed; create a new connection and plan")
	}
	return p, nil
}

func (m *management) verifyBaseline(ctx context.Context, p *releasePlan) error {
	environment := ""
	if p.Scope != api.DefaultEnvScope {
		environment = p.Scope
	}
	fresh, err := m.captureScopedPlan(ctx, p.App, p.Project, environment, p.Reason, p.Action)
	if err != nil {
		return err
	}
	if fresh.AccountID != p.AccountID || fresh.AppID != p.AppID || fresh.EnvironmentID != p.EnvironmentID || fresh.appHash != p.appHash || fresh.ExpectedCurrentID != p.ExpectedCurrentID || fresh.latestID != p.latestID || fresh.review.ConfigurationHash != p.review.ConfigurationHash {
		return invalid("plan_stale", "app configuration or release changed since planning; inspect and create a new plan")
	}
	return nil
}

func (m *management) applyDeploy(ctx context.Context, args applyArgs) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.checkedPlan(ctx, args.PlanID, "deploy")
	if err != nil {
		return nil, err
	}
	if p.LocalSource != nil {
		return nil, invalid("invalid_plan", "local source plans apply with gregale_apply_local_deploy")
	}
	if p.result != nil {
		return releaseResult(p, p.result), nil
	}
	if p.review == nil {
		return nil, invalid("invalid_plan", "release plan lacks atomic staging review; create a new plan")
	}
	if !p.attempted {
		if err := m.verifyBaseline(ctx, p); err != nil {
			return nil, err
		}
	}
	writeCtx, err := m.prepareDeploymentSubmission(ctx, p)
	if err != nil {
		return nil, err
	}
	p.attempted = true // Ambiguous retries must reuse the same key and payload.
	if err := m.persistPlans(); err != nil {
		return nil, err
	}
	zero := 0
	request := api.CreateDeploymentRequest{Image: p.Image, TrafficPercent: &zero, Scope: p.Scope, Reason: &p.Reason, ExpectedReview: p.review}
	if p.EnvironmentID != "" {
		request.Scope, request.Environment = "", p.Scope
	}
	var d api.DeploymentResponse
	if p.Source != nil {
		d, err = m.stageSourcePlan(writeCtx, p)
	} else {
		d, err = m.client.Deploy(api.ContextWithIdempotencyKey(writeCtx, "mcp-deploy-"+p.ID), p.App, request)
	}
	if err != nil {
		return nil, err
	}
	if d.ID == "" || d.AppID != p.AppID || normalizedScope(d.Scope) != p.Scope || d.TrafficPercent != 0 {
		return nil, invalid("invalid_response", "API returned an inconsistent staged revision; inspect deployments before retrying this plan")
	}
	if p.Source != nil && (d.CommitSHA != p.Source.CommitSHA || d.Kind != "github" || d.BuildID == "") {
		return nil, invalid("invalid_response", "API returned different source provenance or no build identity; inspect deployments before retrying")
	}
	if p.EnvironmentID != "" && (d.StagedReview == nil || d.StagedReview.EnvironmentID != p.EnvironmentID || d.StagedReview.ProjectID != p.ProjectID || d.StagedReview.AppID != p.AppID || d.StagedReview.LatestDeploymentID != d.ID || d.StagedReview.WorkloadRevision < 1) {
		return nil, invalid("invalid_response", "API did not return the committed workload revision; retry the original plan")
	}
	p.result = &d
	if err := m.persistPlans(); err != nil {
		return nil, err
	}
	return releaseResult(p, &d), nil
}

func releaseResult(p *releasePlan, d *api.DeploymentResponse) map[string]any {
	out := map[string]any{"plan_id": p.ID, "account_id": p.AccountID, "app": p.App, "deployment": projectDeployment(*d)}
	if d.StagedReview != nil {
		out["staged_review"] = d.StagedReview
	}
	if p.ServiceRecovery != nil {
		out["service_recovery"] = p.ServiceRecovery
	}
	if d.RollbackOperation != nil {
		out["rollback_operation"] = map[string]any{"id": d.RollbackOperation.ID, "status": d.RollbackOperation.Status, "code": d.RollbackOperation.Code}
	}
	return out
}

func (m *management) promoteDeployment(ctx context.Context, args applyArgs) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.checkedPlan(ctx, args.PlanID, "deploy")
	if err != nil {
		return nil, err
	}
	if p.promoted != nil {
		return m.productionPromotionResult(ctx, p, p.promoted), nil
	}
	if p.result == nil {
		return nil, invalid("not_staged", "apply this plan and wait for the staged revision before promotion")
	}
	environment := ""
	if p.EnvironmentID != "" {
		environment = p.Scope
	}
	app, env, err := m.appEnvironment(ctx, p.App, p.Project, environment, true)
	if err != nil {
		return nil, err
	}
	if env.Protected {
		return nil, invalid("approval_required", "protected targets require an approved environment promotion; manual traffic promotion is unavailable")
	}
	hash, err := appConfigurationHash(app)
	if err != nil {
		return nil, err
	}
	if app.ID != p.AppID || hash != p.appHash {
		return nil, invalid("plan_stale", "app configuration changed since planning; inspect the staged revision in the CLI")
	}
	if p.EnvironmentID != "" {
		fresh, err := m.client.GetAppReleaseReviewInEnvironment(ctx, p.App, p.Scope)
		if err != nil {
			return nil, err
		}
		if p.result.StagedReview == nil || fresh.ConfigurationHash != p.result.StagedReview.ConfigurationHash || fresh.EnvironmentID != p.EnvironmentID || fresh.LatestDeploymentID != p.result.ID {
			return nil, invalid("plan_stale", "environment configuration or candidate changed; create a new plan")
		}
	}
	d, err := m.client.GetDeployment(ctx, p.result.ID)
	if err != nil {
		return nil, err
	}
	if d.AppID != p.AppID || normalizedScope(d.Scope) != p.Scope || d.Status != "live" {
		return nil, invalid("not_ready", "the planned revision is not live in the expected app and scope")
	}
	if p.VerifyProduction && p.promotionAttempted {
		if _, accepted := m.productionPromotionReceipt(ctx, p); accepted {
			return m.productionPromotionResult(ctx, p, &d), nil
		}
		return nil, invalid("promotion_acceptance_unresolved", "check the original promotion action outcome before proceeding")
	}
	if err := requirePromotableCanary(d); err != nil {
		return nil, err
	}
	if p.PullRequestURL != "" {
		if err := m.verifyBaseline(ctx, p); err != nil {
			return nil, err
		}
	}
	if p.RepairVerification != nil {
		if !api.ValidPreviewReviewPath(p.RepairPath) {
			return nil, invalid("plan_stale", "the original repair path must still match this plan")
		}
		registeredPromotion := p.RepairVerification.FromPromotion != "" && p.RepairVerification.QueuesVerification()
		consented := app
		if !registeredPromotion {
			var err error
			consented, err = m.requestApp(ctx, p.App)
			if err != nil {
				return nil, err
			}
			if consented.ID != p.AppID {
				return nil, invalid("plan_stale", "the original repair and app must still match this plan")
			}
		}
		if p.RepairVerification.FromComparison != "" {
			if err := previewrepro.RecheckComparisonFix(ctx, m.client, consented, *p.RepairVerification, d.ID, p.RepairPath); err != nil {
				return nil, err
			}
		} else if p.RepairVerification.FromIncident != "" {
			if err := previewrepro.RecheckIncidentFix(ctx, m.client, consented, *p.RepairVerification, d.ID, p.RepairPath); err != nil {
				return nil, err
			}
		} else if registeredPromotion {
			if err := previewrepro.RecheckPromotionFix(ctx, m.client, consented, *p.RepairVerification, d.ID, p.RepairPath); err != nil {
				return nil, err
			}
		}
		var staging *api.ReleaseStagingEvidence
		if p.StagedResponse != nil {
			staged := p.StagedResponse
			staging = &api.ReleaseStagingEvidence{Path: staged.Path, Status: staged.Status, HTTPStatus: staged.HTTPStatus}
		}
		if err := previewrepro.CheckProductionFixStage(ctx, m.client, app, d.ID, p.RepairPath, staging); err != nil {
			return nil, err
		}
	}
	if p.StagedPreviewRoute != nil {
		if !p.StagedPreviewRoute.Valid() {
			return nil, invalid("plan_stale", "the saved preview route selection is invalid")
		}
		if _, _, err := m.previewDiagnosticApps(ctx, p.App, p.App); err != nil {
			return nil, err
		}
	}
	writeCtx, err := m.preparePromotionOutcome(ctx, p)
	if err != nil {
		return nil, err
	}
	p.promotionAttempted = true
	if err := m.persistPlans(); err != nil {
		return nil, err
	}
	writeCtx = api.ContextWithIdempotencyKey(writeCtx, "mcp-promote-"+p.ID)
	request := promotionRequest(p)
	if repair := request.QueuedRepair(); repair != nil {
		d, err = m.client.PatchDeploymentTrafficReviewedWithRepair(writeCtx, d.ID, p.ExpectedCurrentID, *request.ExpectedReview, *repair)
	} else if request.StagedPreviewRoute != nil {
		d, err = m.client.PatchDeploymentTrafficReviewedWithPreviewRoute(writeCtx, d.ID, p.ExpectedCurrentID, *request.ExpectedReview, *request.StagedPreviewRoute)
	} else if review := request.ExpectedReview; review != nil {
		d, err = m.client.PatchDeploymentTrafficReviewed(writeCtx, d.ID, p.ExpectedCurrentID, *review)
	} else {
		d, err = m.client.PatchDeploymentTrafficIfServing(writeCtx, d.ID, 100, p.ExpectedCurrentID)
	}
	if err != nil {
		if p.VerifyProduction {
			var refused *api.APIError
			if errors.As(err, &refused) && refused.Problem.Status == http.StatusPreconditionRequired &&
				refused.Problem.Code == api.CodeApprovalRequired && refused.Problem.AgentApproval != nil {
				// The approval gate refused the traffic write. A confirmed
				// refusal leaves the same reviewed plan safe to submit again.
				p.promotionAttempted = false
				if p.RepairVerification != nil && p.RepairVerification.QueuesVerification() &&
					api.ValidDeploymentResponseCheckID(refused.Problem.AgentApproval.ID) {
					p.promotionApprovalID = refused.Problem.AgentApproval.ID
				}
				delete(m.promotionOutcomes, p.ID)
				if p.PullRequestURL != "" {
					now := time.Now()
					if expiry, err := time.Parse(time.RFC3339, refused.Problem.AgentApproval.ExpiresAt); err == nil &&
						expiry.After(p.ExpiresAt) && !expiry.After(now.Add(api.AgentApprovalTTL)) {
						p.ExpiresAt = expiry
					}
				}
				if persistErr := m.persistPlans(); persistErr != nil {
					return nil, persistErr
				}
				return nil, err
			}
			if _, accepted := m.productionPromotionReceipt(ctx, p); accepted {
				current, readErr := m.client.GetDeployment(ctx, p.result.ID)
				if readErr == nil && current.ID == p.result.ID && current.AppID == p.AppID {
					return m.productionPromotionResult(ctx, p, &current), nil
				}
			}
		}
		return nil, err
	}
	p.promoted = &d
	if err := m.persistPlans(); err != nil {
		return nil, err
	}
	return m.productionPromotionResult(ctx, p, &d), nil
}

func (m *management) applyRollback(ctx context.Context, args applyArgs) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.checkedPlan(ctx, args.PlanID, "rollback")
	if err != nil {
		return nil, err
	}
	if p.PromotionAttemptID != "" || p.RegressionIncidentID != "" {
		return m.applyEvidenceRollback(ctx, p)
	}
	if p.result != nil {
		return releaseResult(p, p.result), nil
	}
	if !p.attempted {
		if err := m.verifyBaseline(ctx, p); err != nil {
			return nil, err
		}
	}
	ctx, err = m.prepareRollbackOutcome(ctx, p)
	if err != nil {
		return nil, err
	}
	p.attempted = true
	if err := m.persistPlans(); err != nil {
		return nil, err
	}
	d, err := m.client.CheckedRollback(api.ContextWithIdempotencyKey(ctx, "mcp-rollback-"+p.ID), p.App, rollbackRequest(p))
	if err != nil {
		return nil, err
	}
	p.result = &d
	if err := m.persistPlans(); err != nil {
		return nil, err
	}
	return releaseResult(p, &d), nil
}

func (m *management) waitDeployment(ctx context.Context, args waitArgs) (any, error) {
	if err := validateSegment(args.App, "app"); err != nil {
		return nil, err
	}
	if err := validateSegment(args.DeploymentID, "deployment_id"); err != nil {
		return nil, err
	}
	production := args.Until == "production_verified"
	if args.Until != "" && !production {
		return nil, invalid("invalid_argument", "until must be production_verified")
	}
	if args.PromotionAttemptID != "" && (!production || !api.ValidDeploymentAttemptID(args.PromotionAttemptID)) {
		return nil, invalid("invalid_argument", "promotion_attempt_id requires a valid attempt ID and until: production_verified")
	}
	if production && (!api.ValidDeploymentResponseCheckID(args.DeploymentID) || args.Environment != "" || args.Project != "") {
		return nil, invalid("invalid_argument", "production verification requires an exact deployment UUID in the default environment")
	}
	seconds := args.WaitSeconds
	if seconds == 0 {
		seconds = 20
	}
	if seconds < 1 || seconds > 45 {
		return nil, invalid("invalid_argument", "wait_seconds must be between 1 and 45")
	}
	app, _, err := m.appEnvironment(ctx, args.App, args.Project, args.Environment, false)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	if outer, ok := ctx.Deadline(); ok && outer.Before(deadline) {
		deadline = outer.Add(-100 * time.Millisecond)
	}
	if production {
		waitCtx, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		result, err := m.client.WaitForProductionVerification(waitCtx, api.ProductionVerificationTarget{
			DeploymentID: args.DeploymentID, App: args.App, AppID: app.ID, PromotionAttemptID: args.PromotionAttemptID,
		})
		if err != nil {
			return nil, err
		}
		pending := result.Status == api.PromotionServingPending
		return struct {
			api.ProductionVerificationWaitResult
			Pending  bool `json:"pending"`
			Terminal bool `json:"terminal"`
		}{result, pending, !pending}, nil
	}
	return m.pollDeployment(ctx, args.DeploymentID, app.ID, deadline, args.Environment)
}

func (m *management) pollDeployment(ctx context.Context, id, appID string, deadline time.Time, scopes ...string) (any, error) {
	for {
		d, err := m.client.GetDeployment(ctx, id)
		if err != nil {
			return nil, err
		}
		if d.AppID != appID || (len(scopes) > 0 && normalizedScope(d.Scope) != normalizedScope(scopes[0])) {
			return nil, invalid("invalid_target", "deployment does not belong to the requested app")
		}
		terminal := deploymentTerminal(d)
		if terminal || !time.Now().Before(deadline) {
			out := map[string]any{"deployment": m.deploymentDiagnosis(ctx, d, false), "terminal": terminal, "pending": !terminal}
			if d.BuildID != "" {
				build, err := m.client.GetBuildsId(ctx, d.BuildID)
				if err != nil {
					return nil, err
				}
				if build.ID != d.BuildID || build.DeploymentID != d.ID {
					return nil, invalid("invalid_response", "build does not belong to the observed deployment")
				}
				out["build"] = build
			}
			return out, nil
		}
		timer := time.NewTimer(min(time.Second, time.Until(deadline)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
