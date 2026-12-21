package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func projectEnvironmentBackupPolicy(environment state.ProjectEnvironment) *api.ProjectPromotionBackupPolicy {
	if environment.PromotionBackupPolicyRevision == 0 {
		return nil
	}
	return &api.ProjectPromotionBackupPolicy{
		Revision: environment.PromotionBackupPolicyRevision, MaxAgeSeconds: environment.PromotionBackupMaxAgeSeconds,
	}
}

func (s *server) withPromotionBackupAdmission(ctx context.Context, r *http.Request, acct state.Account, plan projectEnvironmentPromotionPlan) context.Context {
	admission := state.ProjectEnvironmentPromotionBackupAdmission{
		EnvironmentID: plan.TargetEnvironment.ID, PolicyRevision: plan.TargetEnvironment.PromotionBackupPolicyRevision,
	}
	if policy := plan.Preview.PromotionBackupPolicy; policy != nil && policy.MaxAgeSeconds > 0 {
		grant, _ := projectaccess.From(ctx)
		evidenceCtx, evidenceErr := postgresaccess.PersonalContext(ctx, s.store, acct.ID)
		target := promotion.PostgresRecoveryTarget{
			AccountID: acct.ID, ProjectID: plan.ProjectID, OrganizationSlug: grant.Org.Slug,
			Environment: plan.Preview.ToEnvironment, Apps: plan.Apps, ReleaseGraphMode: plan.ReleaseGraphMode,
		}
		if evidenceErr == nil {
			target.OrganizationID = managedpostgres.Organization(evidenceCtx)
		}
		canRead := s.canReadPromotionPostgres(r) && s.nativePostgresOperationsEnabled(flagSubject(r, actorAccount(r, acct)))
		admission.Check = func(ctx context.Context, tx sqlc.DBTX) (*api.ProjectPromotionBackupReceipt, error) {
			gate := api.ProjectPromotionBackupGate{Policy: *policy, Status: "unavailable"}
			if target.OrganizationID == "" || s.managedPostgres == nil {
				return nil, promotionBackupUnavailable(&gate)
			}
			gate, receipt, err := promotion.CheckPostgresBackupPolicy(ctx, tx, s.managedPostgres, target, *policy, admission.EnvironmentID)
			if err != nil {
				return nil, promotionBackupUnavailable(&gate)
			}
			if gate.Status != "blocked" {
				return receipt, nil
			}
			problem := api.NewProblem(http.StatusConflict, api.CodePromotionBackupRequired, "Promotion requires a fresh verified backup",
				"One or more destination databases need a current portable backup verification. Retry this promotion once verification and cleanup pass.")
			if !canRead {
				gate.Blockers = nil
			}
			problem.PromotionBackupGate = &gate
			return nil, problem
		}
	}
	return state.WithProjectEnvironmentPromotionBackupAdmission(ctx, admission)
}

func promotionBackupUnavailable(gate *api.ProjectPromotionBackupGate) *api.Problem {
	problem := api.NewProblem(http.StatusServiceUnavailable, api.CodePromotionBackupUnavailable, "Promotion backup evidence unavailable",
		"Gregale could not establish portable backup readiness for the destination. Retry to evaluate the current backup evidence.")
	problem.PromotionBackupGate = gate
	return problem
}

func promotionBackupPolicyChanged() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodePromotionBackupPolicyChanged, "Promotion backup policy changed",
		"Preview the destination again and obtain approval for the current promotion backup policy.")
}

func promotionBackupAdmissionProblem(err error) *api.Problem {
	if problem := api.AsProblem(err); problem != nil && (problem.Code == api.CodePromotionBackupRequired || problem.Code == api.CodePromotionBackupUnavailable) {
		return problem
	}
	if errors.Is(err, state.ErrProjectEnvironmentBackupPolicyChanged) {
		return promotionBackupPolicyChanged()
	}
	if errors.Is(err, state.ErrProjectEnvironmentBackupGateUnavailable) {
		return promotionBackupUnavailable(nil)
	}
	return nil
}

func promotionBackupPreviewAge(plan *projectEnvironmentPromotionPlan, requested time.Duration) time.Duration {
	if requested == 0 {
		return time.Duration(plan.TargetEnvironment.PromotionBackupMaxAgeSeconds) * time.Second
	}
	return requested
}
