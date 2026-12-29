package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/rehearsalcommand"
	"github.com/onebox-faas/faas/pkg/rehearsalrecorder"
	"github.com/onebox-faas/faas/pkg/state"
)

// ErrAppTaskAccountInactive refuses a task whose account was suspended (or is
// pending deletion) after the task was queued.
var ErrAppTaskAccountInactive = errors.New("sched: app task account is not active")

// ErrAppTaskNotOwner reports a task claimed by a schedd whose node does not own
// the task's app, so its placement would refuse the app. Nothing was
// dispatched: the coordinator leaves the restoring lease to the sweep, which
// requeues the task for the owning node's schedd instead of failing it.
var ErrAppTaskNotOwner = errors.New("sched: app task app is owned by another node")

// ErrAppTaskSpendCap refuses a task whose billing subject is at its monthly
// spend cap (cost-control review 2026-11-19, N16). Task VMs are billed like
// instances, so the cap holds them like wakes: nothing is dispatched and the
// coordinator leaves the restoring lease to the sweep, as for a held budget,
// so the task waits for the cap to lift instead of failing.
var ErrAppTaskSpendCap = errors.New("sched: app task billing subject is at its spend cap")

const (
	accountInactiveFailureCode    = "account_inactive"
	accountInactiveFailureMessage = "the account is suspended; resolve billing to run work again"
	appTaskCutoverFailureCode     = "database_cutover_fenced"
	appTaskCutoverFailureMessage  = "the app task was stopped before command dispatch because a database cutover is in progress"
	appTaskCapacityFailureCode    = "capacity_unavailable"
	appTaskCapacityFailureMessage = "no compute node had room for the app task environment"
)

// ResolveAppTaskRuntime resolves the immutable deployment pin captured when
// the task was created. It deliberately accepts AppTaskRestoreRequest, which
// has no command field, so placement, secret loading, and vmmd restore cannot
// observe customer command bytes before the durable running fence.
func (e *Engine) ResolveAppTaskRuntime(ctx context.Context, request AppTaskRestoreRequest) (ResolvedAppTaskRuntime, error) {
	if e == nil || e.store == nil || e.ledger == nil {
		return ResolvedAppTaskRuntime{}, ErrAppTaskCoordinatorNotWired
	}
	if request.ID == "" || request.AccountID == "" || request.AppID == "" || request.DeploymentID == "" {
		return ResolvedAppTaskRuntime{}, fmt.Errorf("%w: incomplete app task identity", state.ErrAppTaskInvalid)
	}
	release := e.lockApp(request.AppID)
	defer release()
	if err := e.checkManagedPostgresAdmission(ctx, request.AppID); err != nil {
		return ResolvedAppTaskRuntime{}, err
	}

	app, err := e.store.AppByID(ctx, request.AppID)
	if err != nil {
		return ResolvedAppTaskRuntime{}, fmt.Errorf("sched: resolve app task app: %w", err)
	}
	if app.AccountID != request.AccountID || app.Status == state.AppDeleted {
		return ResolvedAppTaskRuntime{}, state.ErrAppTaskDeploymentUnavailable
	}
	if err := e.checkApplicationStandardAdmission(ctx, app); err != nil {
		return ResolvedAppTaskRuntime{}, err
	}
	if reached, observed, capCents := e.admitSpendCap(ctx, &app); reached {
		return ResolvedAppTaskRuntime{}, withAppTaskStage("admission",
			errors.Join(ErrAppTaskSpendCap, api.ErrAdmissionRefused(observed, capCents)))
	}
	dep, err := e.store.DeploymentByID(ctx, request.DeploymentID)
	if err != nil {
		return ResolvedAppTaskRuntime{}, fmt.Errorf("sched: resolve app task deployment: %w", err)
	}
	if dep.AppID != app.ID || dep.RootfsKey == "" || dep.RootfsKey != request.ArtifactKey ||
		dep.ImageDigest != request.ImageDigest ||
		normalizedDeploymentScope(dep.Scope) != normalizedDeploymentScope(request.DeploymentScope) {
		return ResolvedAppTaskRuntime{}, state.ErrAppTaskDeploymentUnavailable
	}
	if err := e.checkFinancialBudgetAdmission(ctx, app, dep.ID); err != nil {
		return ResolvedAppTaskRuntime{}, err
	}
	if securityQuarantineErr(dep) != nil {
		return ResolvedAppTaskRuntime{}, fmt.Errorf("%w: deployment is security quarantined", state.ErrAppTaskDeploymentUnavailable)
	}
	app, err = state.ResolveAppForDeployment(ctx, e.store, app, dep)
	if err != nil {
		return ResolvedAppTaskRuntime{}, fmt.Errorf("sched: resolve app task workload settings: %w", err)
	}
	acct, err := state.AppResourceAccount(ctx, e.store, app)
	if err != nil {
		return ResolvedAppTaskRuntime{}, fmt.Errorf("sched: resolve app task account: %w", err)
	}
	if acct.ID != app.AccountID {
		return ResolvedAppTaskRuntime{}, state.ErrAppTaskDeploymentUnavailable
	}
	// Spec §4.7: a suspended account's apps are parked. A task queued (or
	// scheduled for retry) before the suspension must not boot a VM.
	if !acct.Active() {
		return ResolvedAppTaskRuntime{}, ErrAppTaskAccountInactive
	}
	if !e.ownsAppDecision(app) {
		return ResolvedAppTaskRuntime{}, withAppTaskStage("placement", ErrAppTaskNotOwner)
	}
	limits := api.MustLimitsFor(acct.Plan)
	placementRequest, err := e.withStaticEgressPlacement(ctx, Request{
		AppID: app.ID, Plan: acct.Plan, RAMMB: app.RAMMB, VCPU: appVCPUs(app),
		CPUMillicores: appCPUBookingMillicores(app), MaxConcurrency: app.MaxConcurrency,
		PreferredNodeID: app.NodeID,
	}, acct.ID, deploymentStaticEgressIP(app, dep, acct.Plan))
	if err != nil {
		return ResolvedAppTaskRuntime{}, withAppTaskStage("placement", err)
	}
	// ADR-20261204195146: a developer layer still uploading boots only where
	// it is.
	placementRequest, err = e.pinPendingLayer(ctx, placementRequest, app, dep)
	if err != nil {
		return ResolvedAppTaskRuntime{}, withAppTaskStage("placement", err)
	}
	placement, err := e.choosePlacementLocked(ctx, placementRequest)
	if err != nil {
		return ResolvedAppTaskRuntime{}, withAppTaskStage("placement", err)
	}
	if err := e.verifyPrimeLayer(ctx, app.ID, request.ArtifactKey); err != nil {
		return ResolvedAppTaskRuntime{}, withAppTaskStage("prime_layer", fmt.Errorf("sched: resolve app task artifact: %w", err))
	}
	task, err := e.store.AppTaskByID(ctx, request.AccountID, request.AppID, request.ID)
	if err != nil || task.DeploymentID != dep.ID || task.Kind != request.Kind {
		return ResolvedAppTaskRuntime{}, state.ErrAppTaskDeploymentUnavailable
	}
	// Only a current managed probe can restore a reviewed source build without
	// an OCI digest. Ordinary tasks retain their image-only admission contract.
	if dep.ImageDigest == "" && (task.BindingVerification == nil || task.BindingVerification.ManagedService == nil) {
		return ResolvedAppTaskRuntime{}, state.ErrAppTaskDeploymentUnavailable
	}
	if task.BindingVerification != nil && task.BindingVerification.ManagedService != nil {
		store, ok := e.store.(state.ManagedServiceProbeStore)
		if !ok || state.ManagedServiceProbeCurrent(ctx, store, task) != nil {
			return ResolvedAppTaskRuntime{}, state.ErrAppTaskDeploymentUnavailable
		}
	}
	runID, err := e.rehearsalNetworkRun(ctx, app.ID)
	if err != nil {
		return ResolvedAppTaskRuntime{}, err
	}
	if runID != "" || rehearsalcommand.IsCommand(task.Command) {
		store, ok := e.store.(interface {
			ScenarioRehearsalCommand(context.Context, rehearsalrecorder.Identity) (rehearsalcommand.Spec, error)
		})
		if !ok || runID == "" {
			return ResolvedAppTaskRuntime{}, errors.New("contained command policy unavailable")
		}
		if _, err := store.ScenarioRehearsalCommand(ctx, rehearsalrecorder.Identity{AccountID: app.AccountID, AppID: app.ID, RunID: runID, InstanceID: request.ID, DeploymentID: dep.ID}); err != nil {
			return ResolvedAppTaskRuntime{}, err
		}
	}
	// Release and schema tasks receive migration credentials (ADR-1448,
	// ADR-20261201151132).
	migration := task.Kind.ChangesSchema()
	if recorder, ok := e.store.(state.ProjectMigrationTaskRuntimeStore); ok && !migration {
		contract, readErr := recorder.ProjectMigrationTaskIsContract(ctx, task)
		if readErr != nil {
			return ResolvedAppTaskRuntime{}, readErr
		}
		migration = contract
	}
	runtimeValues, err := e.loadRuntimeDeploymentValuesForTask(ctx, app, dep, migration)
	if err != nil {
		return ResolvedAppTaskRuntime{}, withAppTaskStage("sealed_env", fmt.Errorf("sched: resolve app task sealed env: %w", err))
	}
	if task.Kind == state.AppTaskKindSchema {
		runtimeValues.MainSecrets.Entries, err = schemaTaskSealedEnv(task, runtimeValues.MainSecrets.Entries)
		if err != nil {
			return ResolvedAppTaskRuntime{}, withAppTaskStage("sealed_env", err)
		}
	}
	if recorder, ok := e.store.(state.ProjectMigrationTaskRuntimeStore); ok {
		if err := recorder.BindProjectMigrationTaskRuntime(ctx, task, runtimeValues.ConfigFence); err != nil {
			return ResolvedAppTaskRuntime{}, err
		}
	}
	apiEnv, err := appendEnvironmentGitOpsServiceBindings(runtimeValues.APIEnv, runtimeValues.MainSecrets.Entries, dep)
	if err != nil {
		return ResolvedAppTaskRuntime{}, fmt.Errorf("sched: resolve app task GitOps service bindings: %w", err)
	}
	if runID != "" {
		apiEnv = appendRehearsalPlatformAPI(apiEnv)
	}
	privateNetwork := e.privateNetworkProjection(ctx, app)
	healthcheckPath, healthcheckGRPC, healthcheckGRPCService := startupProbeForApp(dep, app)
	pinnedBase, err := e.deploymentBaseKey(ctx, app, dep, request.ArtifactKey)
	if err != nil {
		return ResolvedAppTaskRuntime{}, withAppTaskStage("base_layer", err)
	}
	volumes, err := e.deploymentVolumes(ctx, dep.ID)
	if err != nil {
		return ResolvedAppTaskRuntime{}, err
	}
	app = app.WithAPISandboxEgress()
	spec := AppSpec{
		Volumes:        volumes,
		RehearsalRunID: runID,
		BaseKey:        pinnedBase, LayerKey: request.ArtifactKey,
		VCPUCount: int32(appVCPUs(app)), MemSizeMiB: int32(app.RAMMB),
		CPUWeight: appCPUWeight(app), CPUUncapped: true,
		CPUMillicores: int32(appCPUMillicores(app)), EgressMbit: int32(limits.EgressMbit),
		StartupDeadlineS: startupDeadlineForApp(app, acct.Plan), ExecutionMode: executionModeForApp(app),
		Plan: acct.Plan, AccountID: acct.ID, AppID: app.ID, DeploymentID: dep.ID,
		SealedEnv: runtimeValues.MainSecrets.Entries,
		APIEnv: e.withWorkloadS3Env(app, e.withPublicAPIURL(app, appendPlatformIdentity(apiEnv,
			app, dep, acct, placement.NodeID, request.ID, placement.Region))),
		EgressAllowlist:     prefixesToCIDRStrings(app.EgressAllowlist),
		EgressPorts:         app.EgressPorts,
		EgressRevision:      app.EgressAllowlistRevision,
		PrivateNetworkCIDRs: privateNetwork.CIDRs, PrivateNetworkAllowedCIDRs: privateNetwork.AllowedCIDRs,
		PrivateNetworkFirewallRules: privateNetwork.FirewallRules, PrivateNetworkID: privateNetwork.NetworkID,
		PrivateNetworkAddress: privateNetwork.Address, StaticEgressIP: deploymentStaticEgressIP(app, dep, acct.Plan),
		Port: deploymentRuntimePort(dep), HealthcheckPath: healthcheckPath,
		HealthcheckGRPC:        healthcheckGRPC,
		HealthcheckGRPCService: healthcheckGRPCService,
		Runtime:                app.Runtime, AppProtocol: app.AppProtocol,
	}
	if spec.BaseKey == "" || spec.LayerKey == "" || !spec.Plan.Valid() {
		return ResolvedAppTaskRuntime{}, errors.New("sched: app task runtime projection is incomplete")
	}
	runtimeID := request.ID
	if recorder, ok := e.store.(state.PromotionMigrationRuntimeStore); ok {
		id, err := recorder.RegisterPromotionMigrationRuntime(ctx, task, placement.NodeID)
		if err != nil {
			return ResolvedAppTaskRuntime{}, err
		}
		if id != "" {
			runtimeID = id
		}
	}
	if err := e.ledger.Admit(Request{
		Instance: runtimeID, AppID: app.ID, DeploymentID: dep.ID, DeploymentScope: dep.Scope, Plan: acct.Plan,
		RAMMB: app.RAMMB, VCPU: appVCPUs(app), CPUMillicores: appCPUBookingMillicores(app),
		MaxConcurrency: app.MaxConcurrency, Kind: KindAppTask, NodeID: placement.NodeID,
		NodeCeilingMB: placement.CeilingMB, VCPUBudget: placement.VCPUBudget,
		CPUBudgetMillicores: placement.CPUBudgetMillicores,
	}); err != nil {
		return ResolvedAppTaskRuntime{}, withAppTaskStage("admission", err)
	}
	var publish func(context.Context, *AppTaskRestoreOutcome) error
	if runID != "" {
		publisher, ok := e.store.(interface {
			RecordScenarioCommandNetwork(context.Context, rehearsalrecorder.Identity, string, string, string) error
		})
		if !ok || task.LeaseToken == nil {
			e.ledger.Release(runtimeID)
			return ResolvedAppTaskRuntime{}, errors.New("contained command network publisher unavailable")
		}
		identity := rehearsalrecorder.Identity{AccountID: app.AccountID, AppID: app.ID, RunID: runID, InstanceID: request.ID, DeploymentID: dep.ID}
		publish = func(ctx context.Context, out *AppTaskRestoreOutcome) error {
			return publisher.RecordScenarioCommandNetwork(ctx, identity, placement.NodeID, *task.LeaseToken, out.HostIP)
		}
	}
	var retire func(context.Context) error
	if networks, ok := e.store.(state.AppTaskNetworkStore); ok && runID == "" && task.LeaseToken != nil {
		// The task VM calls the app's services as the app
		// (ADR-20261118070000): record its address under the restoring
		// lease for gatewayd-internal's caller lookup.
		lease := *task.LeaseToken
		publish = func(ctx context.Context, out *AppTaskRestoreOutcome) error {
			return networks.RecordAppTaskNetwork(ctx, request.ID, placement.NodeID, lease, out.HostIP)
		}
		retire = func(ctx context.Context) error {
			return networks.RetireAppTaskNetwork(context.WithoutCancel(ctx), request.ID)
		}
	}
	var commands state.FinancialPreviewCommandStore
	if app.PreviewOfSlug != "" {
		var ok bool
		commands, ok = e.store.(state.FinancialPreviewCommandStore)
		deadline, bounded := ctx.Deadline()
		if !ok || !bounded || task.LeaseToken == nil || request.LeaseToken != *task.LeaseToken {
			e.ledger.Release(runtimeID)
			return ResolvedAppTaskRuntime{}, state.ErrAppTaskLeaseLost
		}
		if err := commands.RegisterFinancialPreviewCommand(ctx, state.FinancialPreviewCommandRuntime{TaskID: request.ID, LeaseToken: request.LeaseToken,
			AccountID: app.AccountID, AppID: app.ID, DeploymentID: dep.ID, NodeID: placement.NodeID, EnvironmentID: runtimeValues.Snapshot.EnvironmentID,
			RAMMB: app.RAMMB, CPUMillicores: appCPUBookingMillicores(app), RecordedAt: e.financialBudgetNow(), PrepareUntil: deadline.UTC()}); err != nil {
			e.ledger.Release(runtimeID)
			return ResolvedAppTaskRuntime{}, err
		}
	}
	var releaseBindings state.ReleasePostgresBindings
	if task.Kind.ChangesSchema() {
		releaseBindings = runtimeValues.releasePostgresBindings(true)
	}
	return ResolvedAppTaskRuntime{
		releaseBindings: releaseBindings,
		publish:         publish,
		retire:          retire,
		NodeID:          placement.NodeID,
		RuntimeID:       runtimeID,
		Spec: AppTaskRestoreSpec{Instance: runtimeID, DeploymentID: dep.ID, App: spec,
			RequireServiceCallerIdentity: task.BindingVerification != nil && task.BindingVerification.ManagedService != nil},
		release: func() {
			if commands != nil {
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultAppTaskFinalizeTimeout)
				defer cancel()
				if err := commands.RetireFinancialPreviewCommand(cleanup, request.ID, request.LeaseToken, e.financialBudgetNow()); err != nil {
					e.log.Warn("preview command teardown receipt failed", "task", request.ID, "err", err)
				}
			}
			e.ledger.Release(runtimeID)
		},
		ready: func(readyCtx context.Context) error {
			if commands != nil {
				return commands.ActivateFinancialPreviewCommand(readyCtx, request.ID, request.LeaseToken)
			}
			return nil
		},
	}, nil
}

// schemaTaskSealedEnv keeps only the migration credential a schema run or
// migration tunnel names (ADR-20261201151132 §3, amendment 1): the task VM
// receives that one secret and no other app or project secret.
func schemaTaskSealedEnv(task state.AppTask, entries []fcvm.SealedEnvEntry) ([]fcvm.SealedEnvEntry, error) {
	envKey, ok := api.AppTaskSchemaCommandEnvKey(task.Command)
	if !ok || task.CommandShell {
		return nil, errors.New("sched: schema task command is not the SQL or tunnel built-in")
	}
	var kept []fcvm.SealedEnvEntry
	for _, entry := range entries {
		if entry.Key == envKey {
			kept = append(kept, entry)
		}
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("sched: schema task credential %s is not delivered to this deployment scope", envKey)
	}
	return kept, nil
}
