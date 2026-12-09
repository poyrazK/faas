package mcpmanagement

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routemonitor"
)

type storedPlan struct {
	Failure                    *planFailure          `json:",omitempty"`
	ConfigReceipt              *api.EnvBatchResponse `json:",omitempty"`
	Provision                  *nativeProvision      `json:",omitempty"`
	OperationRequest           json.RawMessage       `json:",omitempty"`
	ConfigReceiptProof         string                `json:",omitempty"`
	LocalReceipt               json.RawMessage       `json:",omitempty"`
	RegressionResult           *api.DebugRegressionReview
	BudgetResult               *api.EnvironmentRouteBudgets
	Plan                       releasePlan
	AppHash                    [32]byte
	LatestID                   string
	Attempted                  bool
	Result                     *api.DeploymentResponse
	Promoted                   *api.DeploymentResponse
	PromotionAttempted         bool
	FirstDeploySettingsPending bool      `json:",omitempty"`
	FirstDeployRecoveryUntil   time.Time `json:",omitzero"`
	PromotionApprovalID        string    `json:",omitempty"`
	Review                     *api.AppReleaseReview
}

func (m *management) restorePlans() error {
	if m.opts.planStore == nil {
		return nil
	}
	var records map[string]storedPlan
	if err := m.opts.planStore.read("plans/"+m.opts.planNamespace, &records); err != nil {
		return err
	}
	if len(records) > maxReleasePlans {
		return errors.New("invalid stored plan capacity")
	}
	now := time.Now()
	for id, record := range records {
		p := record.Plan
		p.firstDeployRecoveryUntil = record.FirstDeployRecoveryUntil
		p.firstDeploySettingsPending = record.FirstDeploySettingsPending
		if p.firstDeploySettingsPending && (!p.HostedFirstDeploy || p.Action != "local_deploy" || !record.Attempted) {
			return errors.New("stored first deploy settings binding mismatch")
		}
		if !p.firstDeployRecoveryUntil.IsZero() && (!p.HostedFirstDeploy || p.Action != "local_deploy" ||
			p.Scope != api.DefaultEnvScope || !api.ValidAppSlug(p.App) || !validUploadHex(id, 32) ||
			p.AccountID == "" || (m.opts.accountID != "" && p.AccountID != m.opts.accountID) || !record.Attempted ||
			p.firstDeployRecoveryUntil.After(p.ExpiresAt.Add(firstDeployReceiptTTL))) {
			return errors.New("stored first deploy recovery binding mismatch")
		}
		recoverable := p.firstDeployRecoveryActive(now)
		if now.After(p.ExpiresAt) && !recoverable {
			continue
		}
		// Older bridges accidentally journaled temporary plans. Ignore these
		// records: source files and variable values cannot survive a restart.
		// A completed receipt, stripped of its temporary inputs, is restorable.
		if temporaryPlan(&p) && len(record.LocalReceipt) == 0 && record.Provision == nil && !recoverable {
			continue
		}
		if p.LocalSource != nil || p.EnvChange != nil || p.Provision != nil {
			return errors.New("stored temporary plan inputs")
		}
		if record.Provision != nil {
			if record.Provision.CancelRequested && record.Provision.Phase != "completed" {
				record.Provision.Phase = "cancelled"
			}
			if problem := record.Provision.Problem; problem != nil {
				problem.SchemaVersion = recoveryContractVersion
				problem.Recovery = recoveryForError(*problem)
			}
			if !record.Provision.valid(&p) {
				return errors.New("stored native provisioning binding mismatch")
			}
			p.Provision = &provisionPlan{Kind: record.Provision.Kind, Native: record.Provision, Resumable: true, PostgresSetup: record.Provision.PostgresSetup}
		}
		if id != p.ID || len(id) != 64 || p.APIBase != m.opts.APIBase || !m.appIDAllowed(p.AppID) || (p.Scope != api.DefaultEnvScope && (!api.ValidProjectEnvironmentSlug(p.Scope) || p.EnvironmentID == "" || p.ProjectID == "" || p.Project == "")) {
			return errors.New("stored release plan binding mismatch")
		}
		if (p.Action == comparisonAdvanceAction || p.ComparisonAdvance != nil) && !validComparisonAdvancePlan(&p) {
			return errors.New("stored comparison canary advance binding mismatch")
		}
		if (p.Action == comparisonAbortAction || p.ComparisonAbort != nil) && !validComparisonAbortPlan(&p) {
			return errors.New("stored comparison canary abort binding mismatch")
		}
		if p.PullRequestURL != "" {
			_, _, parseErr := api.ParseGitHubPullRequestURL(p.PullRequestURL)
			if parseErr != nil || p.Action != "deploy" || p.Scope != api.DefaultEnvScope || !p.VerifyProduction ||
				record.Result == nil || record.Result.ID != p.TargetDeploymentID || record.Result.AppID != p.AppID ||
				record.Review == nil || record.Review.LatestDeploymentID != p.TargetDeploymentID ||
				record.Result.StagedReview == nil || !reflect.DeepEqual(record.Result.StagedReview, record.Review) {
				return errors.New("stored pull request promotion binding mismatch")
			}
		}
		if p.AsyncRepairVerification && (p.RepairVerification == nil || !p.RepairVerification.Valid() ||
			!p.RepairVerification.QueuesVerification() || p.PullRequestURL == "" || record.Review == nil) {
			return errors.New("stored durable repair verification binding mismatch")
		}
		if p.PromotionAttemptID != "" && (!api.ValidDeploymentAttemptID(p.PromotionAttemptID) || p.Action != "rollback" ||
			p.Scope != api.DefaultEnvScope || p.RolloutMode != api.ExecutionModeRequest || p.EnvironmentID != "" ||
			!api.ValidDeploymentResponseCheckID(p.TargetDeploymentID) || !api.ValidDeploymentResponseCheckID(p.ExpectedCurrentID) ||
			p.RollbackPath != "" && (!api.ValidPreviewReviewPath(p.RollbackPath) || !api.ValidProbePath(p.RollbackPath)) ||
			promotionServingMatches(p.TargetDeploymentID, p.ExpectedCurrentID)) {
			return errors.New("stored promotion rollback binding mismatch")
		}
		if p.RollbackComparisonID != "" && (!api.ValidProductionReplayComparisonID(p.RollbackComparisonID) ||
			p.PromotionAttemptID == "" || p.RollbackPath == "" || p.RegressionIncidentID != "" || p.RollbackPassing != nil) {
			return errors.New("stored comparison rollback binding mismatch")
		}
		if passing := p.RollbackPassing; passing != nil && (p.PromotionAttemptID == "" || p.RegressionIncidentID != "" ||
			p.RollbackPath == "" || !api.ValidDeploymentAttemptID(passing.AttemptID) || passing.CheckedAt.IsZero() ||
			passing.HTTPStatus < 200 || passing.HTTPStatus >= 300 || !promotionServingMatches(p.TargetDeploymentID, passing.DeploymentID)) {
			return errors.New("stored last passing rollback binding mismatch")
		}
		if p.Source != nil && ((p.Action != "deploy" && p.Action != "workload_rollout") || p.Image != "" || p.Source.AppID != p.AppID || !sourceCommit.MatchString(p.Source.CommitSHA) || !sourceRepository.MatchString(p.Source.Repo) || p.Source.RepositoryID <= 0 || p.Source.InstallationID <= 0 || record.Review == nil || !reflect.DeepEqual(p.Source.ReleaseReview, *record.Review)) {
			return errors.New("stored source plan binding mismatch")
		}
		if (p.Action == "workload_rollout" || p.Action == "service_abort") && (record.Review == nil || record.Review.Protected || !immutableImage.MatchString(p.Image) && p.Source == nil && p.Action == "workload_rollout" || p.RolloutMode != api.ExecutionModeService && p.RolloutMode != api.ExecutionModeWorker || p.Action == "service_abort" && p.RolloutMode != api.ExecutionModeService) {
			return errors.New("stored native rollout binding mismatch")
		}

		if p.Action == "route_budgets" {
			if p.Budgets == nil || routemonitor.ValidateEnvironmentBudgets(p.Budgets.Proposed) != nil || validateBudgetResponse(p.Budgets.Before, p.AppID, p.Scope, p.ProjectID, p.EnvironmentID) != nil || p.Budgets.Proposed.AppID != p.AppID || p.Budgets.Proposed.ProjectID != p.ProjectID || p.Budgets.Proposed.EnvironmentID != p.EnvironmentID || *p.Budgets.Proposed.ExpectedRevision != p.Budgets.Before.Revision || *p.Budgets.Proposed.ExpectedAppRevision != p.Budgets.Before.AppRevision {
				return errors.New("stored route budget plan binding mismatch")
			}
			if record.BudgetResult != nil && (!record.Attempted || validateBudgetReceipt(&p, *record.BudgetResult) != nil) {
				return errors.New("stored route budget receipt binding mismatch")
			}
		}
		if p.Action == "regression_action" {
			if validateRegressionPlan(&p) != nil {
				return errors.New("stored regression plan binding mismatch")
			}
			if record.RegressionResult != nil && validateRegressionReceipt(p.Regression, *record.RegressionResult) != nil {
				return errors.New("stored regression receipt binding mismatch")
			}
		}
		p.regressionResult = record.RegressionResult
		if record.Failure != nil {
			if record.Failure.Status != "refused" && record.Failure.Status != "partial" && record.Failure.Status != "outcome_unknown" {
				return errors.New("stored operation outcome mismatch")
			}
			if record.Failure.Problem.SchemaVersion != recoveryContractVersion || record.Failure.Problem.Outcome != record.Failure.Status || (record.Failure.Status == "partial") != (record.ConfigReceipt != nil) {
				return errors.New("stored operation receipt mismatch")
			}
			p.failure = record.Failure
		}
		if record.ConfigReceipt != nil {
			if !validConfigCheckpoint(&p, record.ConfigReceipt) {
				return errors.New("stored configuration checkpoint mismatch")
			}
			p.configReceipt = record.ConfigReceipt
		}
		if p.Operation != nil {
			if !operationKinds[p.Operation.Kind] || p.Action != "operation_"+p.Operation.Kind || !json.Valid(record.OperationRequest) {
				return errors.New("stored operation binding mismatch")
			}
			if p.Operation.CronHistorySafe && p.Operation.Kind != "cron_update" && p.Operation.Kind != "cron_delete" {
				return errors.New("stored cron history binding mismatch")
			}
			p.Operation.Request = record.OperationRequest
			if p.Operation.EnvIdentityPinned || p.Operation.RollbackGuarded {
				if (p.Operation.Kind != "env" || !p.Operation.EnvIdentityPinned) && (p.Operation.Kind != "config_rollback_guarded" || !p.Operation.RollbackGuarded) || !api.ValidEnvBatchReceiptProof(record.ConfigReceiptProof) {
					return errors.New("stored configuration receipt proof mismatch")
				}
				p.Operation.EnvReceiptProof = record.ConfigReceiptProof
			} else if record.ConfigReceiptProof != "" {
				return errors.New("unexpected stored configuration receipt proof")
			}
		}
		if len(record.LocalReceipt) > 0 {
			p.localReceipt = record.LocalReceipt
		}
		p.budgetResult = record.BudgetResult
		p.appHash, p.latestID, p.attempted = record.AppHash, record.LatestID, record.Attempted
		p.review = record.Review
		p.result, p.promoted, p.promotionAttempted = record.Result, record.Promoted, record.PromotionAttempted
		if record.PromotionApprovalID != "" {
			if !api.ValidDeploymentResponseCheckID(record.PromotionApprovalID) || p.RepairVerification == nil || !p.RepairVerification.QueuesVerification() {
				return errors.New("stored incident repair approval binding mismatch")
			}
			p.promotionApprovalID = record.PromotionApprovalID
		}
		m.plans[id] = &p
	}
	return nil
}

// Called with the management lock held. Persist the attempt BEFORE the customer
// API write, so a process death after commit retries the original key and body.
func (m *management) persistPlans() error {
	if err := m.syncActionHistory(time.Now().UTC()); err != nil {
		return err
	}
	if m.opts.planStore == nil {
		return nil
	}
	environments, err := m.storedEnvironmentPlans()
	if err != nil {
		return err
	}
	records := make(map[string]storedPlan, len(m.plans))
	now := time.Now()
	for id, p := range m.plans {
		recoverable := p.firstDeployRecoveryActive(now)
		if now.After(p.ExpiresAt) && !recoverable {
			continue
		}
		if temporaryPlan(p) && p.localReceipt == nil && !recoverable {
			continue
		}
		plan := *p
		plan.LocalSource, plan.EnvChange, plan.Provision = nil, nil, nil
		var receipt json.RawMessage
		if p.localReceipt != nil {
			var err error
			receipt, err = json.Marshal(p.localReceipt)
			if err != nil {
				return err
			}
		}
		records[id] = storedPlan{Failure: p.failure, ConfigReceipt: p.configReceipt, LocalReceipt: receipt, RegressionResult: p.regressionResult, BudgetResult: p.budgetResult, Plan: plan, AppHash: p.appHash, LatestID: p.latestID, Attempted: p.attempted, Result: p.result, Promoted: p.promoted, PromotionAttempted: p.promotionAttempted, PromotionApprovalID: p.promotionApprovalID, FirstDeployRecoveryUntil: p.firstDeployRecoveryUntil, FirstDeploySettingsPending: p.firstDeploySettingsPending, Review: p.review}
		if p.Operation != nil {
			r := records[id]
			r.OperationRequest = p.Operation.Request
			if p.Operation.EnvIdentityPinned || p.Operation.RollbackGuarded {
				r.ConfigReceiptProof = p.Operation.EnvReceiptProof
			}
			records[id] = r
		}
		if p.Provision != nil && p.Provision.Native != nil {
			r := records[id]
			r.Provision = p.Provision.Native
			records[id] = r
		}
	}
	legacy, workloads, budgets, scaling, configs, configRollbacks, crons := make(map[string]actionRecord), make(map[string]actionRecord), make(map[string]actionRecord), make(map[string]actionRecord), make(map[string]actionRecord), make(map[string]actionRecord), make(map[string]actionRecord)
	for id, entry := range m.actions {
		if workloadHistoryAction(entry.Action) {
			workloads[id] = entry
		} else if entry.Action == "route_budgets" {
			budgets[id] = entry
		} else if entry.Action == "operation_scale" {
			scaling[id] = entry
		} else if entry.Action == "operation_env" {
			configs[id] = entry
		} else if entry.Action == "operation_config_rollback_guarded" {
			configRollbacks[id] = entry
		} else if cronHistoryAction(entry.Action) {
			crons[id] = entry
		} else {
			legacy[id] = entry
		}
	}
	defaults, named := m.serviceAbortOutcomeSnapshots()
	return m.opts.planStore.updateMany(map[string]any{
		environmentPromotionOutcomeNamespace + m.opts.planNamespace: environmentRollbackSnapshot{Version: 1, Items: m.environmentPromotionOutcomes},
		environmentRollbackOutcomeNamespace + m.opts.planNamespace:  environmentRollbackSnapshot{Version: 1, Items: m.environmentRollbackOutcomes},
		namedServiceAbortOutcomeNamespace + m.opts.planNamespace:    named,
		serviceAbortOutcomeNamespace + m.opts.planNamespace:         defaults,
		serviceRollbackOutcomeNamespace + m.opts.planNamespace:      rollbackOutcomeSnapshot{Version: 1, Items: m.serviceRollbackOutcomes},
		rollbackOutcomeNamespace + m.opts.planNamespace:             rollbackOutcomeSnapshot{Version: 1, Items: m.rollbackOutcomes},
		promotionOutcomeNamespace + m.opts.planNamespace:            promotionOutcomeSnapshot{Version: 1, Items: m.promotionOutcomes},
		deploymentOutcomeNamespace + m.opts.planNamespace:           deploymentOutcomeSnapshot{Version: 1, Items: m.deploymentOutcomes},
		budgetOutcomeNamespace + m.opts.planNamespace:               budgetOutcomeSnapshot{Version: 1, Items: m.budgetOutcomes},
		"environment-plans/" + m.opts.planNamespace:                 environments,
		environmentActionsNamespace + m.opts.planNamespace:          environmentActionSnapshot{Version: 1, Items: m.environmentActions},
		"plans/" + m.opts.planNamespace:                             records,
		"actions/" + m.opts.planNamespace:                           actionHistorySnapshot{Version: 1, Items: legacy},
		workloadActionsNamespace + m.opts.planNamespace:             actionHistorySnapshot{Version: 1, Items: workloads},
		budgetActionsNamespace + m.opts.planNamespace:               actionHistorySnapshot{Version: 1, Items: budgets},
		scalingOutcomeNamespace + m.opts.planNamespace:              scalingOutcomeSnapshot{Version: 1, Items: m.scalingOutcomes},
		configOutcomeNamespace + m.opts.planNamespace:               configOutcomeSnapshot{Version: 1, Items: m.configOutcomes},
		configRollbackOutcomeNamespace + m.opts.planNamespace:       configRollbackSnapshot{Version: 1, Items: m.configRollbacks},
		scalingActionsNamespace + m.opts.planNamespace:              actionHistorySnapshot{Version: 1, Items: scaling},
		configActionsNamespace + m.opts.planNamespace:               actionHistorySnapshot{Version: 1, Items: configs},
		configRollbackActionsNamespace + m.opts.planNamespace:       actionHistorySnapshot{Version: 1, Items: configRollbacks},
		cronActionsNamespace + m.opts.planNamespace:                 actionHistorySnapshot{Version: 1, Items: crons},
	})
}

func temporaryPlan(p *releasePlan) bool {
	durableProvision := p.Provision != nil && p.Provision.Native != nil
	return p.LocalSource != nil || p.EnvChange != nil || p.Provision != nil && !durableProvision || p.Action == "local_deploy" || p.Action == "env_change" || strings.HasPrefix(p.Action, "provision_") && !durableProvision
}
