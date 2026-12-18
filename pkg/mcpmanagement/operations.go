package mcpmanagement

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
	"github.com/onebox-faas/faas/pkg/secretscan"
)

// Requests are private journal inputs, not agent-facing plan contents. The
// encrypted storedPlan explicitly saves them; plans expose only affected keys.
type operationPlan struct {
	Changes           json.RawMessage                         `json:"changes,omitempty"`
	Kind              string                                  `json:"kind"`
	Request           json.RawMessage                         `json:"-"`
	Keys              []string                                `json:"keys,omitempty"`
	ResourceID        string                                  `json:"resource_id,omitempty"`
	ExpectedRevision  int64                                   `json:"expected_revision,omitempty"`
	ScalingBefore     *api.AppScalingSnapshot                 `json:"scaling_before,omitempty"`
	PostgresCapacity  *postgresdiagnosis.ScaleCapacityPreview `json:"postgres_capacity,omitempty"`
	EnvIdentityPinned bool                                    `json:"env_identity_pinned,omitempty"`
	RollbackGuarded   bool                                    `json:"rollback_guarded,omitempty"`
	CronHistorySafe   bool                                    `json:"cron_history_safe,omitempty"`
	EnvReceiptProof   string                                  `json:"-"`
	AppHash           string                                  `json:"app_configuration_hash"`
	ResourceHash      string                                  `json:"resource_hash,omitempty"`
}

var operationKinds = map[string]bool{"restart": true, "scale": true, "env": true, "config_rollback": true, "config_rollback_guarded": true, "cron_update": true, "cron_delete": true, "domain_delete": true, "run_command": true, "dlq_replay": true, "workflow_recovery": true, "monitoring_change": true, "edge_change": true, "preview_change": true, "event_change": true, "consumer_change": true, "workflow_publish": true, "verify_contract_change": true, "route_split_change": true}

type operationArgs struct {
	App         string `json:"app" jsonschema:"Existing app slug"`
	Project     string `json:"project,omitempty" jsonschema:"Required for named environments"`
	Environment string `json:"environment,omitempty" jsonschema:"Omit for default"`
	Reason      string `json:"reason" jsonschema:"Reason, up to 280 characters"`
}

type scalePlanArgs struct {
	ExpectedCurrentDeploymentID string `json:"expected_current_deployment_id,omitempty" jsonschema:"Sole serving deployment from the incident. Include with expected_app_id."`
	ExpectedAppID               string `json:"expected_app_id,omitempty" jsonschema:"Immutable app ID from incident capture. For named environments also include expected_environment_id."`
	ExpectedEnvironmentID       string `json:"expected_environment_id,omitempty" jsonschema:"Immutable named environment ID from incident capture. Requires expected_app_id."`
	App                         string `json:"app"`
	Project                     string `json:"project,omitempty"`
	Environment                 string `json:"environment,omitempty"`
	Reason                      string `json:"reason"`
	RAMMB                       *int   `json:"ram_mb,omitempty"`
	CPUMillicores               *int   `json:"cpu_millicores,omitempty"`
	MaxConcurrency              *int   `json:"max_concurrency,omitempty"`
	MinInstances                *int   `json:"min_instances,omitempty"`
	PostgresPoolMax             *int   `json:"postgres_pool_max,omitempty" jsonschema:"Total PostgreSQL connections per replica per bound database (1–1000), a preview assumption for a replica ceiling increase. Requires managed PostgreSQL read access."`
}

type configHistoryArgs struct {
	App         string `json:"app"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	Limit       int    `json:"limit,omitempty" jsonschema:"1 to 100; default 20"`
}

type configRollbackArgs struct {
	App         string `json:"app"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	Revision    int64  `json:"revision" jsonschema:"Exact revision from gregale_list_config_history"`
	Reason      string `json:"reason"`
}

type restartStatusArgs struct {
	App    string `json:"app"`
	WakeID string `json:"wake_id" jsonschema:"wake_id in the restart receipt"`
}

func (m *management) hasCapability(scope string) bool {
	return !m.remote() || slices.Contains(m.opts.Capabilities, scope)
}

func registerOperations(s *mcp.Server, m *management) {
	register(s, m, "gregale_get_config", "Inspect variable names, latest configuration revision and guard status in the selected scope. No variable or secret values are returned.", m.getConfig)
	register(s, m, "gregale_list_config_history", "List bounded configuration history and guard decisions without values.", m.listConfigHistory)
	register(s, m, "gregale_plan_restart", "Review a fresh cold restart of the default app scope so current variables and secrets reach running processes. Native restart is app-wide; named-environment-only connections cannot use it.", m.planRestart)
	register(s, m, "gregale_get_restart", "Read restart processing by wake_id. Check health separately.", m.getRestart)
	register(s, m, "gregale_plan_scale", "Review RAM, CPU, concurrency or warm-instance changes. With managed PostgreSQL read access, uses serving Data API pool reports or the postgres_pool_max override to estimate extra connections for a higher replica ceiling. Pins a native scaling revision and immutable target. Apply recovers the same request after interruption; native plan and residency limits apply.", m.planScale)
	if m.hasCapability(api.ScopeEnvWrite) {
		register(s, m, "gregale_plan_config_rollback", "Review restoring non-secret variables to an exact configuration revision. Secret values cannot be restored. Protected environments require their approved workflow.", m.planConfigRollback)
		register(s, m, "gregale_plan_env_change", "Review non-secret variables for a consented environment. Apply with gregale_apply_env_change.", m.planNativeEnvChange)
		if m.opts.AllowWrites {
			registerTool(s, m, "gregale_apply_env_change", "Apply reviewed variables atomically. Lost reply? Check gregale_get_action_outcome before retrying.", false, m.applyOperation)
		}
	}
	if m.opts.AllowWrites {
		registerTool(s, m, "gregale_apply_operation", "Apply an unexpired restart, scaling, configuration or resource lifecycle plan. Follow the returned recovery guidance after errors; ambiguous cron updates and deletions cannot safely be replayed. Completed receipts are durable when the connection has a journal.", false, m.applyOperation)
	}
}

func (m *management) operationBase(ctx context.Context, a operationArgs, kind string, request any) (*releasePlan, error) {
	if err := validateReason(a.App, a.Reason); err != nil {
		return nil, err
	}
	app, env, err := m.appEnvironment(ctx, a.App, a.Project, a.Environment, false)
	if err != nil {
		return nil, err
	}
	if env.Protected {
		return nil, invalid("approval_required", "protected environments require their native approved configuration or release workflow")
	}
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	hash, err := appConfigurationHash(app)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	p := &releasePlan{Action: "operation_" + kind, App: a.App, AppID: app.ID, AccountID: account.ID, APIBase: m.opts.APIBase, Profile: m.opts.Profile, Scope: normalizedScope(a.Environment), Project: a.Project, ProjectID: env.ProjectID, EnvironmentID: env.ID, Reason: a.Reason, ExpiresAt: time.Now().Add(releasePlanTTL), Operation: &operationPlan{Kind: kind, Request: data, AppHash: hex.EncodeToString(hash[:])}}
	// Agent keys and hosted sign-ins (mcp-login keys) pay from an agent
	// budget (ADR-20261111114059); a person's own key never does.
	p.budgeted = m.budgeted(account)
	p.resourcePlan = app.ResourcePlan
	if a.Environment != "" {
		_, p.WorkloadRevision, err = m.client.GetAppInEnvironmentRevision(ctx, a.App, a.Environment)
	}
	return p, err
}

func (m *management) planRestart(ctx context.Context, a operationArgs) (any, error) {
	if a.Project != "" || a.Environment != "" {
		return nil, invalid("unsupported_scope", "the native restart is app-wide; use an approved environment rollout for a named target")
	}
	// A parked app has nothing to restart: its next request boots it with the
	// current configuration. The apply used to be refused with a recovery
	// that said to plan the same restart again.
	if instances, err := m.client.ListInstancesWithHistory(ctx, a.App, false); err == nil && !anyInstanceRunning(instances) {
		return nil, invalid("nothing_to_restart", a.App+" is parked, so nothing is running to restart; its next request boots it with the current variables and secrets. No restart is needed.")
	}
	p, err := m.operationBase(ctx, a, "restart", struct{}{})
	if err != nil {
		return nil, err
	}
	p.TrafficEffect = "Cold restart with current configuration. Active requests may be interrupted; follow wake_id with gregale_get_restart, then check health."
	return m.savePlan(p)
}

func (m *management) getRestart(ctx context.Context, a restartStatusArgs) (any, error) {
	if _, err := uuid.Parse(a.WakeID); err != nil {
		return nil, invalid("invalid_argument", "wake_id must be a native restart UUID")
	}
	if _, _, err := m.appEnvironment(ctx, a.App, "", "", false); err != nil {
		return nil, err
	}
	out, err := m.client.GetRuntimeConfigRestartStatus(ctx, a.App, a.WakeID)
	if err == nil && out.WakeID != a.WakeID {
		return nil, invalid("invalid_response", "restart identity differs from the requested wake_id")
	}
	return out, err
}

func (m *management) planScale(ctx context.Context, a scalePlanArgs) (any, error) {
	if a.Environment == "production" {
		return nil, invalid("unsupported_scope", "production scaling requires a separate review of unscoped app settings")
	}
	if (a.ExpectedAppID != "" || a.ExpectedEnvironmentID != "" || a.ExpectedCurrentDeploymentID != "") &&
		(a.ExpectedAppID == "" || a.ExpectedCurrentDeploymentID == "" || (a.Environment == "") != (a.ExpectedEnvironmentID == "")) {
		return nil, invalid("invalid_argument", "include the captured app and serving deployment IDs and, only for a named environment, its environment ID")
	}
	if a.RAMMB == nil && a.CPUMillicores == nil && a.MaxConcurrency == nil && a.MinInstances == nil {
		return nil, invalid("invalid_argument", "provide at least one scaling setting")
	}
	for _, n := range []*int{a.RAMMB, a.CPUMillicores, a.MaxConcurrency} {
		if n != nil && *n <= 0 {
			return nil, invalid("invalid_argument", "RAM, CPU and concurrency must be positive")
		}
	}
	if a.MinInstances != nil && *a.MinInstances < 0 {
		return nil, invalid("invalid_argument", "min_instances must be non-negative")
	}
	var poolMax int
	if a.PostgresPoolMax != nil {
		if a.MaxConcurrency == nil || *a.PostgresPoolMax < 1 || *a.PostgresPoolMax > api.PostgresPoolMaxAccepted {
			return nil, invalid("invalid_argument", fmt.Sprintf("postgres_pool_max must be between 1 and %d and requires max_concurrency", api.PostgresPoolMaxAccepted))
		}
		poolMax = *a.PostgresPoolMax
	}
	req := api.UpdateAppRequest{RAMMB: a.RAMMB, CPUMillicores: a.CPUMillicores, MaxConcurrency: a.MaxConcurrency, MinInstances: a.MinInstances}
	p, err := m.operationBase(ctx, operationArgs{a.App, a.Project, a.Environment, a.Reason}, "scale", req)
	if err != nil {
		return nil, err
	}
	if a.ExpectedAppID != "" && (p.AppID != a.ExpectedAppID || p.EnvironmentID != a.ExpectedEnvironmentID) {
		return nil, invalid("baseline_scope_changed", "the captured app or environment changed before scaling review")
	}
	before, err := m.client.GetAppScaling(ctx, p.App, p.Scope)
	if err != nil {
		return nil, err
	}
	if before.AppID != p.AppID || before.Scope != p.Scope || before.EnvironmentID != p.EnvironmentID || before.Revision < 1 {
		return nil, invalid("invalid_response", "native scaling snapshot does not identify a materialized target")
	}
	p.Operation.ExpectedRevision = before.Revision
	p.Operation.ScalingBefore = &before
	var postgresCapacity *postgresdiagnosis.ScaleCapacityPreview
	if a.MaxConcurrency != nil && m.hasCapability(api.ScopeManagedPostgresRead) && m.appIDAllowed(p.AppID) {
		target := postgresdiagnosis.IncidentTarget{App: p.App, AppID: p.AppID, Scope: p.Scope, ProjectID: p.ProjectID, EnvironmentID: p.EnvironmentID, Organization: m.client.ProjectOrganization()}
		postgresCapacity = postgresdiagnosis.ReadScaleCapacity(ctx, m.client, target, p.resourcePlan, before.Settings.MaxConcurrency, *a.MaxConcurrency, poolMax)
	}
	p.AgentBudget = m.previewScaling(ctx, p, a, before.Revision)
	p.TrafficEffect = "Change selected app resource settings. Warm instances and increased resource sizes can increase usage charges; native quotas and residency rules remain enforced."
	p.Operation.Changes = p.Operation.Request
	p.ExpectedCurrentID = a.ExpectedCurrentDeploymentID
	if err := m.checkScaleDeployment(ctx, p); err != nil {
		return nil, err
	}
	saved, err := m.savePlan(p)
	if err != nil || postgresCapacity == nil {
		return saved, err
	}
	// Capacity is short-lived evidence. Keep it in the review response and
	// out of the plan journal and the native scaling request.
	limitPostgresCapacityResponse(&postgresCapacity.CapacityFindings)
	review := saved.(releasePlan)
	operation := *review.Operation
	operation.PostgresCapacity = postgresCapacity
	review.Operation = &operation
	return review, nil
}

func (m *management) getConfig(ctx context.Context, a appArgs) (any, error) {
	app, _, err := m.appEnvironment(ctx, a.App, a.Project, a.Environment, false)
	if err != nil {
		return nil, err
	}
	vars, err := m.client.GetAppsSlugEnvWithScope(ctx, a.App, normalizedScope(a.Environment))
	if err != nil {
		return nil, err
	}
	history, err := m.client.ListConfigRevisions(ctx, a.App, normalizedScope(a.Environment), 1)
	if err != nil {
		return nil, err
	}
	return map[string]any{"app_id": app.ID, "scope": normalizedScope(a.Environment), "variables": vars.Env, "revisions": history.Revisions, "guard": history.Guard}, nil
}

func (m *management) listConfigHistory(ctx context.Context, a configHistoryArgs) (any, error) {
	if _, _, err := m.appEnvironment(ctx, a.App, a.Project, a.Environment, false); err != nil {
		return nil, err
	}
	limit, err := pageLimit(a.Limit)
	if err != nil {
		return nil, err
	}
	return m.client.ListConfigRevisions(ctx, a.App, normalizedScope(a.Environment), limit)
}

func (m *management) configRevision(ctx context.Context, app, scope string) (int64, error) {
	r, err := m.client.ListConfigRevisions(ctx, app, normalizedScope(scope), 1)
	if err != nil || len(r.Revisions) == 0 {
		return 0, err
	}
	return r.Revisions[0].Revision, nil
}

func scanVariables(values map[string]string, app string) error {
	if _, _, err := envChangeInput(values); err != nil {
		return err
	}
	pairs := make([]secretscan.Pair, 0, len(values))
	for k, v := range values {
		if api.SensitiveConfigurationKey(k) {
			return secretRefusal(nil, app)
		}
		pairs = append(pairs, secretscan.Pair{Key: k, Value: v})
	}
	if len(secretscan.ScanEnvPairs(pairs, "MCP configuration")) > 0 {
		return secretRefusal(nil, app)
	}
	return nil
}

func (m *management) planNativeEnvChange(ctx context.Context, a planEnvChangeArgs) (any, error) {
	if !m.hasCapability(api.ScopeEnvWrite) {
		return nil, invalid("capability_required", "configuration changes require env:write consent")
	}
	if err := scanVariables(a.Values, a.App); err != nil {
		return nil, err
	}
	if a.Restart && a.Environment != "" {
		return nil, invalid("unsupported_scope", "restart is app-wide; omit restart for a named scope")
	}
	p, err := m.operationBase(ctx, operationArgs{a.App, a.Project, a.Environment, a.Reason}, "env", a)
	if err != nil {
		return nil, err
	}
	p.Operation.Keys = slices.Sorted(maps.Keys(a.Values))
	p.Operation.EnvIdentityPinned = true
	var proof [32]byte
	if _, err := rand.Read(proof[:]); err != nil {
		return nil, err
	}
	p.Operation.EnvReceiptProof = hex.EncodeToString(proof[:])
	p.Operation.ExpectedRevision, err = m.configRevision(ctx, a.App, a.Environment)
	if err != nil {
		return nil, err
	}
	p.TrafficEffect = fmt.Sprintf("Atomically set %d non-secret variable(s) in %s with one revision and native config guards; existing instances retain their process environment until a cold restart.", len(a.Values), p.Scope)
	return m.savePlan(p)
}

func (m *management) planConfigRollback(ctx context.Context, a configRollbackArgs) (any, error) {
	if a.Revision < 1 {
		return nil, invalid("invalid_argument", "revision must be positive")
	}
	p, err := m.operationBase(ctx, operationArgs{a.App, a.Project, a.Environment, a.Reason}, "config_rollback_guarded", a.Revision)
	if err != nil {
		return nil, err
	}
	target, err := m.client.GetConfigRevision(ctx, a.App, p.Scope, a.Revision)
	if err != nil {
		return nil, err
	}
	if target.Revision != a.Revision || target.Scope != p.Scope {
		return nil, invalid("invalid_response", "configuration revision identity differs from the selection")
	}
	p.Operation.Keys = slices.Sorted(maps.Keys(target.Variables))
	p.Operation.RollbackGuarded = true
	var proof [32]byte
	if _, err := rand.Read(proof[:]); err != nil {
		return nil, err
	}
	p.Operation.EnvReceiptProof = hex.EncodeToString(proof[:])
	p.Operation.ExpectedRevision, err = m.configRevision(ctx, a.App, p.Scope)
	if err != nil {
		return nil, err
	}
	p.TrafficEffect = "Restore variables from the reviewed revision; secret values are not restored. Inspect the returned differences and native config guard."
	return m.savePlan(p)
}

func (m *management) applyOperation(ctx context.Context, a applyArgs) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.plans[a.PlanID]
	if p == nil || p.Operation == nil {
		return nil, invalid("invalid_plan", "unknown operation plan; inspect state before planning again")
	}
	if _, err := m.checkedPlan(ctx, p.ID, p.Action); err != nil {
		return nil, err
	}
	if p.localReceipt != nil {
		return p.localReceipt, nil
	}
	if p.failure != nil && p.failure.Status == "refused" {
		problem := p.failure.Problem
		return nil, &api.APIError{Problem: api.Problem{Status: problem.Status, Code: problem.Code, Detail: problem.Message, Hint: problem.Hint}}
	}
	if p.attempted && (p.Operation.Kind == "cron_update" || p.Operation.Kind == "cron_delete") {
		return nil, invalid("outcome_unknown", "this cron attempt has no durable native receipt; inspect the cron and its audit trail before taking further action")
	}
	if (p.Operation.Kind == "env" || p.Operation.Kind == "config_rollback" || p.Operation.Kind == "config_rollback_guarded") && !m.hasCapability(api.ScopeEnvWrite) {
		return nil, invalid("capability_required", "configuration changes require env:write consent")
	}
	app, env, err := m.appEnvironment(ctx, p.App, p.Project, namedScope(p.Scope), true)
	if err != nil {
		return nil, err
	}
	if env.Protected {
		return nil, invalid("approval_required", "protected environments require native approval")
	}
	if !p.attempted {
		h, err := appConfigurationHash(app)
		if err != nil {
			return nil, err
		}
		if hex.EncodeToString(h[:]) != p.Operation.AppHash {
			return nil, invalid("plan_stale", "app configuration changed; review a new plan")
		}
		// A failed preflight must not journal an attempted write.
		if p.Operation.Kind == "scale" {
			if err := m.checkScaleDeployment(ctx, p); err != nil {
				return nil, err
			}
		}
	}
	wasAttempted := p.attempted
	p.attempted = true
	if err := m.persistPlans(); err != nil {
		return nil, err
	}
	ctx = api.ContextWithIdempotencyKey(ctx, "mcp-operation-"+p.ID)
	result, err := m.runOperation(ctx, p, wasAttempted)
	if err != nil {
		return nil, m.operationFailure(p, err, wasAttempted)
	}
	p.failure = nil
	p.localReceipt = map[string]any{"plan_id": p.ID, "app": p.App, "scope": p.Scope, "kind": p.Operation.Kind, "result": result}
	if err := m.persistPlans(); err != nil {
		return nil, err
	}
	return p.localReceipt, nil
}

func (m *management) runOperation(ctx context.Context, p *releasePlan, retry bool) (any, error) {
	switch p.Operation.Kind {
	case "restart":
		return m.client.RestartAppFresh(ctx, p.App)
	case "scale":
		return m.applyNativeScaling(ctx, p, retry)
	case "env":
		return m.applyNativeEnv(ctx, p, retry)
	case "config_rollback":
		return nil, invalid("legacy_plan", "this older rollback plan has no native revision guard; inspect current configuration before reviewing a new plan")
	case "config_rollback_guarded":
		if !p.Operation.RollbackGuarded {
			return nil, invalid("legacy_plan", "this older rollback plan has no native revision guard; inspect current configuration before reviewing a new plan")
		}
		if err := m.checkOperationConfigRevision(ctx, p); err != nil {
			return nil, err
		}
		var revision int64
		if err := json.Unmarshal(p.Operation.Request, &revision); err != nil {
			return nil, err
		}
		if !api.ValidEnvBatchReceiptProof(p.Operation.EnvReceiptProof) {
			return nil, invalid("invalid_plan", "original rollback receipt proof is unavailable")
		}
		result, err := m.client.RollbackConfigReviewed(ctx, p.App, p.Scope, api.ConfigRollbackRequest{Revision: revision, ExpectedRevision: &p.Operation.ExpectedRevision, ExpectedAppID: p.AppID, ExpectedEnvironmentID: p.EnvironmentID, RequestID: configRollbackRequestID(p), ReceiptProof: p.Operation.EnvReceiptProof})
		if err != nil {
			return nil, redactApprovalError(err, p.Operation.EnvReceiptProof)
		}
		return result, nil
	case "dlq_replay", "workflow_recovery", "monitoring_change":
		return m.runAsyncOperation(ctx, p)
	case "run_command":
		return m.runCommand(ctx, p)
	case "edge_change":
		return m.runEdgeChange(ctx, p, retry)
	case "verify_contract_change":
		return m.runVerifyContractChange(ctx, p)
	case "route_split_change":
		return m.runRouteSplitChange(ctx, p, retry)
	case "preview_change":
		return m.runPreviewChange(ctx, p, retry)
	case "event_change":
		return m.runEventChange(ctx, p)
	case "consumer_change":
		return m.runConsumerChange(ctx, p)
	case "workflow_publish":
		return m.runWorkflowPublish(ctx, p)
	case "cron_update", "cron_delete", "domain_delete":
		return m.applyResourceOperation(ctx, p)
	}
	return nil, invalid("invalid_plan", "unsupported operation kind")
}

func (m *management) checkOperationConfigRevision(ctx context.Context, p *releasePlan) error {
	revision, err := m.configRevision(ctx, p.App, p.Scope)
	if err != nil {
		return err
	}
	if revision != p.Operation.ExpectedRevision {
		return invalid("plan_stale", "configuration changed or a previous write has an unknown outcome; inspect configuration history before planning again")
	}
	return nil
}

func (m *management) applyNativeEnv(ctx context.Context, p *releasePlan, retry bool) (any, error) {
	var a planEnvChangeArgs
	if err := json.Unmarshal(p.Operation.Request, &a); err != nil {
		return nil, err
	}
	if err := scanVariables(a.Values, p.App); err != nil {
		return nil, err
	}
	requestID := envRequestID(p)
	request := api.EnvBatchRequest{RequestID: requestID, ExpectedRevision: &p.Operation.ExpectedRevision, Values: a.Values}
	if p.Operation.EnvIdentityPinned {
		if !api.ValidEnvBatchReceiptProof(p.Operation.EnvReceiptProof) {
			return nil, invalid("invalid_plan", "original configuration receipt proof is unavailable")
		}
		request.ExpectedAppID, request.ExpectedEnvironmentID = p.AppID, p.EnvironmentID
		request.ReceiptProof = p.Operation.EnvReceiptProof
	}
	result, err := m.client.ApplyEnvBatch(ctx, p.App, p.Scope, request)
	if err != nil {
		return nil, redactApprovalError(err, p.Operation.EnvReceiptProof)
	}
	if !validConfigCheckpoint(p, &result) {
		return nil, invalid("invalid_response", "configuration receipt identity differs from this plan")
	}
	if p.configReceipt == nil {
		p.configReceipt = &result
		// A confirmed commit supersedes an earlier uncertain attempt. A crash
		// before the restart or final receipt restores this checkpoint as partial.
		p.failure = nil
		if err := m.persistPlans(); err != nil {
			return nil, err
		}
	} else if p.configReceipt.ConfigChange.Revision != result.ConfigChange.Revision {
		return nil, invalid("invalid_response", "configuration checkpoint changed across retries")
	}
	out := map[string]any{"updated_keys": result.UpdatedKeys, "revision": result.ConfigChange.Revision, "config_change": result.ConfigChange}
	if a.Restart {
		// Restart only the deployment serving the scope written, as the CLI
		// does: a staging change leaves production running.
		r, notRunning, err := m.client.RestartAppFreshInScope(ctx, p.App, p.Scope)
		if err != nil {
			return nil, err
		}
		if notRunning {
			out["not_running"] = true
		} else {
			out["wake_id"] = r.WakeID
		}
	}
	return out, nil
}

func envRequestID(p *releasePlan) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale-mcp-env:"+p.ID)).String()
}

func validConfigCheckpoint(p *releasePlan, r *api.EnvBatchResponse) bool {
	return p.Operation != nil && p.Operation.Kind == "env" && r.AppID == p.AppID && r.Scope == p.Scope && (!p.Operation.EnvIdentityPinned || r.EnvironmentID == p.EnvironmentID) && r.RequestID == envRequestID(p) && r.ConfigChange.Revision > p.Operation.ExpectedRevision && slices.Equal(r.UpdatedKeys, p.Operation.Keys) && len(r.DeletedKeys) == 0
}

func resourceFingerprint(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// previewScaling asks apid what the scaling change would cost this agent,
// without making it. A preview that fails leaves the plan without a price:
// apply is priced and gated all the same.
func (m *management) previewScaling(ctx context.Context, p *releasePlan, a scalePlanArgs, revision int64) *api.AgentBudgetPreview {
	if !p.budgeted {
		return nil
	}
	revision = max(revision, 0)
	req := api.ApplyAppScalingRequest{ExpectedAppID: p.AppID, ExpectedEnvironmentID: p.EnvironmentID, RequestID: uuid.NewString(), ExpectedRevision: &revision,
		RAMMB: a.RAMMB, CPUMillicores: a.CPUMillicores, MaxConcurrency: a.MaxConcurrency, MinInstances: a.MinInstances}
	out, err := m.client.PreviewAppScaling(ctx, p.App, p.Scope, req)
	if err != nil || !out.Charged {
		return nil
	}
	return &out
}

// anyInstanceRunning reports an instance holding host memory or booting.
func anyInstanceRunning(instances []api.InstanceResponse) bool {
	for _, ins := range instances {
		switch strings.ToLower(ins.State) {
		case "running", "waking", "cold_booting":
			return true
		}
		if ins.Resident {
			return true
		}
	}
	return false
}
