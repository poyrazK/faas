package state

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProjectReleaseEventLossError struct {
	Report *api.EventLossPromotionReport
	err    error
}

func (e *ProjectReleaseEventLossError) Error() string {
	return eventLossActivationError(e.Report, e.err).Error()
}

func (e *ProjectReleaseEventLossError) Unwrap() error { return e.err }

type projectEventRestoreKey struct{}
type projectEventCanaryStageKey struct{}

// Called with the project, app and candidate deployment locks held, while the
// old production routes still own subscriptions.
func prepareProjectReleaseEventChecks(ctx context.Context, tx pgx.Tx, accountID, environment string, members []ProjectReleaseMember) ([]pgtype.UUID, error) {
	if environment != "production" {
		return nil, nil
	}
	deployments := make([]pgtype.UUID, 0, len(members))
	for _, member := range members {
		if err := checkProjectReleaseEventPolicies(ctx, tx, member.DeploymentID); err != nil {
			return nil, err
		}
		deployments = append(deployments, mustPgUUID(member.DeploymentID))
	}
	// Use the same recovery exception as checked deployment rollback for the
	// prospective loss and routing checks.
	if ctx.Value(checkedReleaseRollbackKey{}) != nil || ctx.Value(projectEventRestoreKey{}) != nil {
		return nil, nil
	}
	q := sqlc.New()
	targets, err := q.ReadProjectReleaseEventCutovers(ctx, tx, deployments)
	if err != nil || len(targets) == 0 {
		return nil, err
	}
	account := mustPgUUID(accountID)
	if err := q.LockCanaryEventLossAcceptances(ctx, tx, account); err != nil {
		return nil, err
	}
	staging := ctx.Value(projectEventCanaryStageKey{}) != nil
	var routing []pgtype.UUID
	for _, target := range targets {
		id := uuidString(target.ID)
		if target.CheckLoss && !staging {
			lossCtx, report := WithStoredEventLossPromotion(ctx, accountID, id)
			if _, err := checkEventLossPromotionTx(lossCtx, tx, accountID, uuidString(target.AppID), id, 100, graphEventLossCutover, nil); err != nil {
				return nil, &ProjectReleaseEventLossError{Report: report, err: err}
			}
		}
		if target.CheckRouting {
			// Staged canaries emit into the baseline routes until the final
			// cutover, which checks the saved budget and the projected routes.
			if staging {
				if _, err := authorizeReleaseEventPromotionRouting(ctx, tx, q, id, false); err != nil {
					return nil, err
				}
				continue
			}
			routing = append(routing, target.ID)
		}
	}
	return routing, nil
}

// The active graph and its complete roster are visible in tx. Reuse the
// deferred cutover's projection to evaluate every route, then discard the
// speculative subscriptions and windows so staging leaves the baseline intact.
func checkProjectReleaseEventRoutes(ctx context.Context, tx pgx.Tx, release ProjectReleaseSet, deployments []pgtype.UUID) error {
	if len(deployments) == 0 {
		return nil
	}
	projection, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = projection.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := projection.Exec(ctx, `SELECT reconcile_production_graph_event_windows($1::uuid, $2::uuid)`, release.ProjectID, release.AccountID); err != nil {
		return err
	}
	q, account := sqlc.New(), mustPgUUID(release.AccountID)
	for _, id := range deployments {
		if _, err := evaluateReleaseEventRouting(ctx, projection, q, id, account, false); err != nil {
			return err
		}
	}
	return projection.Rollback(context.WithoutCancel(ctx))
}
