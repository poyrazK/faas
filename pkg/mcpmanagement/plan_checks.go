package mcpmanagement

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Advisory observations never reserve authority or persist a new baseline.
type planCheck struct {
	PlanID           string                            `json:"plan_id"`
	ObservedAt       time.Time                         `json:"observed_at"`
	ExpiresAt        time.Time                         `json:"expires_at"`
	ApplyEligibility string                            `json:"apply_eligibility"`
	BaselineCheck    string                            `json:"baseline_check"`
	Blockers         []string                          `json:"blockers"`
	Drift            []planDrift                       `json:"drift"`
	NativeCompletion string                            `json:"native_completion"`
	Instruction      string                            `json:"instruction"`
	PostgresSchema   *environmentPlanSchemaObservation `json:"postgres_schema,omitempty"`
}

func newPlanCheck(id string, expires time.Time) *planCheck {
	return &planCheck{PlanID: id, ObservedAt: time.Now().UTC(), ExpiresAt: expires, ApplyEligibility: "no_observed_blockers", BaselineCheck: "not_checked", Blockers: []string{}, Drift: []planDrift{}, NativeCompletion: "not_observed", Instruction: "Advisory snapshot only. Apply rechecks authority and native guards; success is not guaranteed."}
}

func (v *planCheck) observe(err error) {
	if err == nil {
		return
	}
	var local *inputError
	if errors.As(err, &local) && local.code != "invalid_response" && local.code != "approval_not_checked" {
		v.Blockers = append(v.Blockers, local.code)
		v.ApplyEligibility = "blocked"
		// A saved proposal cannot confer authority on a reconnected client.
		// Preserve the original-attempt warning when a receipt is uncertain.
		switch {
		case local.code == "writes_disabled":
			v.Instruction = "Stop. This connection is read-only. Inspect any earlier attempt without replaying or replacing it."
		case local.code == "plan_stale" && len(v.Blockers) == 1 && v.BaselineCheck != "retry_preserved":
			v.Instruction = "Stop. The reviewed target or baseline changed. Inspect the changes and obtain a new review before applying."
		}
		return
	}
	code := "native_state_unavailable"
	if local != nil && local.code == "approval_not_checked" {
		code = local.code
	}
	v.Blockers = append(v.Blockers, code)
	if v.ApplyEligibility != "blocked" {
		v.ApplyEligibility = "unknown"
	}
}

func (v *planCheck) replay(attempted, receipt bool) bool {
	if !attempted && !receipt {
		return false
	}
	v.BaselineCheck = "retry_preserved"
	v.ApplyEligibility = "retry_original_plan"
	v.Instruction = "An earlier attempt may have committed. Inspect native state or retry the original unexpired plan through its guarded apply tool; do not replace its request."
	if receipt {
		v.ApplyEligibility = "receipt_recorded"
		v.Instruction = "This connection recorded a receipt. Inspect native state for completion; the receipt does not prove healthy traffic or recovery."
	}
	return true
}

func (m *management) checkPlan(ctx context.Context, args getActionArgs) (any, error) {
	value, err := m.getSavedPlan(ctx, args)
	if err != nil {
		return nil, err
	}
	guard := value.(*guardedRead)
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.plans[args.PlanID]
	if p == nil {
		return nil, invalid("invalid_plan", "saved plan is no longer available")
	}
	out := newPlanCheck(p.ID, p.ExpiresAt)
	replay := out.replay(p.attempted, p.result != nil || p.budgetResult != nil || p.regressionResult != nil || p.localReceipt != nil)
	if isFirstDeployProposal(p) {
		if !m.opts.AllowWrites {
			out.observe(invalid("writes_disabled", "connection writes are disabled"))
		} else if err := m.defaultAccess(true); err != nil {
			out.observe(err)
		} else if !replay {
			out.observe(m.checkFirstDeployPlan(ctx, p, out))
		}
		guard.value = out
		return guard, nil
	}
	out.observe(m.checkAppPlanAuthority(ctx, p))
	if !replay {
		out.observe(m.checkAppPlanBaseline(ctx, p, out))
	}
	guard.value = out
	return guard, nil
}

func (m *management) checkFirstDeployPlan(ctx context.Context, p *releasePlan, out *planCheck) error {
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return err
	}
	if account.ID != p.AccountID {
		return invalid("account_changed", "account identity changed; create a new connection and plan")
	}
	if _, err := m.client.GetApp(ctx, p.App); err == nil {
		out.BaselineCheck = "changed"
		return invalid("plan_stale", "the app was created since planning; plan again")
	} else if !notFound(err) {
		return err
	}
	out.BaselineCheck = "unchanged"
	if !p.LocalSource.CreateOnly {
		if err := firstDeployCapacity(account); err != nil {
			return invalid(api.CodePlanLimitApps, "this account has no available deployed app slots")
		}
	}
	return nil
}

func planEnvironment(p *releasePlan) string {
	if p.Scope == api.DefaultEnvScope {
		return ""
	}
	return p.Scope
}

func (m *management) checkAppPlanAuthority(ctx context.Context, p *releasePlan) error {
	if !m.opts.AllowWrites {
		return invalid("writes_disabled", "connection writes are disabled")
	}
	app, env, err := m.appEnvironment(ctx, p.App, p.Project, planEnvironment(p), true)
	if err != nil {
		return err
	}
	if app.ID != p.AppID || env.ID != p.EnvironmentID || env.ProjectID != p.ProjectID {
		return invalid("plan_stale", "target identity changed")
	}
	if env.Protected && (p.Action == "workload_rollout" || p.Action == "service_abort") {
		return invalid("approval_required", "protected workload release requires environment workflow")
	}
	if p.Action == "regression_action" && (!m.requestReadAllowed(p.App, p.AppID) || m.opts.Environments != nil && m.opts.Environments.RegressionWriteApps[p.App] != p.AppID) {
		return invalid("regression_access_denied", "triage write consent is missing")
	}
	return nil
}

func (m *management) checkAppPlanBaseline(ctx context.Context, p *releasePlan, out *planCheck) error {
	var err error
	switch p.Action {
	case "route_budgets":
		err = m.checkBudgetBaseline(ctx, p, out)
	case "regression_action":
		err = m.checkRegressionBaseline(ctx, p, out)
	default:
		if p.review == nil {
			return invalid("invalid_plan", "release review is missing")
		}
		err = m.checkReleaseBaseline(ctx, p, out)
	}
	if err != nil {
		out.BaselineCheck = "not_verified"
		if len(out.Drift) > 0 {
			out.BaselineCheck = "changed"
		}
		return err
	}
	out.BaselineCheck = "unchanged"
	return nil
}

func (m *management) checkBudgetBaseline(ctx context.Context, p *releasePlan, out *planCheck) error {
	if p.Budgets == nil || p.Budgets.Proposed.ExpectedRevision == nil || p.Budgets.Proposed.ExpectedAppRevision == nil {
		return invalid("invalid_plan", "budget revisions are missing")
	}
	value, err := m.getRouteBudgets(ctx, appArgs{App: p.App, Project: p.Project, Environment: planEnvironment(p)})
	if err != nil {
		return err
	}
	current := value.(api.EnvironmentRouteBudgets)
	addPlanDrift(out, "environment_budget_revision", *p.Budgets.Proposed.ExpectedRevision, current.Revision)
	addPlanDrift(out, "app_budget_revision", *p.Budgets.Proposed.ExpectedAppRevision, current.AppRevision)
	if len(out.Drift) > 0 {
		return invalid("plan_stale", "budget revisions changed")
	}
	return nil
}

func (m *management) checkRegressionBaseline(ctx context.Context, p *releasePlan, out *planCheck) error {
	if err := validateRegressionPlan(p); err != nil {
		return err
	}
	r := p.Regression.Proposed
	dep, err := m.client.GetDeployment(ctx, r.DeploymentID)
	if err != nil {
		return err
	}
	if dep.ID != r.DeploymentID || dep.AppID != p.AppID || normalizedScope(dep.Scope) != p.Scope {
		out.hiddenDrift("regression_deployment_identity", true)
		return invalid("plan_stale", "regression deployment changed")
	}
	current, err := m.client.GetAppDebugRegressionReview(ctx, p.App, r.DeploymentID, r.Route)
	if err != nil {
		return err
	}
	if err := validateRegressionReview(current, p.AppID, r.DeploymentID, r.Route); err != nil {
		return err
	}
	addPlanDrift(out, "regression_observation_version", r.ExpectedVersion, current.Version)
	if len(out.Drift) > 0 {
		return invalid("plan_stale", "regression observation changed")
	}
	if r.DismissedUntil != "" {
		until, err := time.Parse(time.RFC3339Nano, r.DismissedUntil)
		if err != nil || !time.Now().Before(until) {
			return invalid("dismissal_expired", "original dismissal expiry passed")
		}
	}
	return nil
}

func (m *management) checkEnvironmentPlan(ctx context.Context, args getEnvironmentActionArgs) (any, error) {
	value, err := m.getEnvironmentPlan(ctx, args)
	if err != nil {
		return nil, err
	}
	guard := value.(*guardedRead)
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.environmentPlans[args.PlanID]
	if p == nil {
		return nil, invalid("invalid_plan", "saved environment plan is no longer available")
	}
	out := newPlanCheck(p.ID, p.ExpiresAt)
	replay := out.replay(p.attempted, p.result != nil)
	_, err = m.checkedEnvironmentPlan(ctx, p.ID, p.Action)
	out.observe(err)
	if !replay {
		err := m.checkEnvironmentBaseline(ctx, p, out)
		if len(out.Drift) > 0 {
			out.BaselineCheck = "changed"
		} else if err != nil && out.BaselineCheck == "not_checked" {
			out.BaselineCheck = "not_verified"
		}
		out.observe(err)
	} else if p.result == nil && p.schemaRefusal != nil && m.canReadPromotionSchema() {
		out.PostgresSchema = p.schemaRefusal
		out.ApplyEligibility = "blocked"
		out.Blockers = append(out.Blockers, api.CodePromotionPostgresSchemaNeedsReview)
		out.Instruction = "Native admission recorded a schema conflict. Review the affected databases against the approved baselines before creating a new plan."
	}
	guard.value = out
	return guard, nil
}

func (m *management) checkEnvironmentBaseline(ctx context.Context, p *environmentPlan, out *planCheck) error {
	if p.Action == "environment_rollback" {
		return m.checkEnvironmentRollbackBaseline(ctx, p, out)
	}
	preview, err := m.previewSavedEnvironmentPromotion(ctx, p)
	if err != nil {
		return err
	}
	if !environmentPromotionPreviewIdentityMatches(p, preview) {
		out.hiddenDrift("promotion_identity", true)
		return invalid("plan_stale", "environment preview identity changed")
	}
	out.PostgresSchema = projectEnvironmentPlanSchema(p.schemaManifest, preview.PostgresSchema, time.Now().UTC())
	if gate, err := p.checkPromotionPostgres(preview); err != nil {
		if promotionCheckHasCode(err, "plan_stale") || promotionCheckHasCode(err, api.CodePromotionPostgresSchemaNeedsReview) {
			out.hiddenDrift(gate, true)
		}
		return err
	}
	out.hiddenDrift("promotion_baseline", preview.PromotionHash != p.PromotionHash)
	addPlanDrift(out, "promotion_allowed", true, preview.CanPromote)
	addPlanDrift(out, "promotion_sync_config", false, preview.SyncConfig)
	if len(out.Drift) > 0 {
		return invalid("plan_stale", "environment preview changed or promotion is blocked")
	}
	out.BaselineCheck = "unchanged"
	// Never poll browser reviews or inspect/return private approval credentials.
	if p.ApprovalRequired || preview.ApprovalRequired {
		return invalid("approval_not_checked", "native approval remains required and was not checked")
	}
	return nil
}
