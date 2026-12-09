package state

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ComparisonAdvanceDeploymentID returns the exact API target whose hashed
// request supplies the approval review.
func (a AgentApproval) ComparisonAdvanceDeploymentID() string {
	if a.Category != api.AgentApprovalProduction || a.Method != http.MethodPost ||
		len(a.BodySHA256) != sha256.Size || a.ComparisonAdvance == nil || !a.ComparisonAdvance.Valid() {
		return ""
	}
	path, ok := strings.CutPrefix(a.Path, "/v1/deployments/")
	if !ok {
		return ""
	}
	id, ok := strings.CutSuffix(path, "/canary/advance")
	if !ok || !api.ValidDeploymentResponseCheckID(id) ||
		api.ComparisonAbortSameDeployment(id, a.ComparisonAdvance.PredecessorDeploymentID) {
		return ""
	}
	return id
}

// ReviewsComparisonApp limits evidence to the production app in the key's scope.
func (a AgentApproval) ReviewsComparisonApp(app App) bool {
	return app.PreviewOfSlug == "" && (a.OrgID != "" && a.OrgID == app.OrgID || a.OrgID == "" && a.AccountID == app.AccountID)
}

func checkComparisonCanaryApproval(ctx context.Context, tx pgx.Tx, a AgentApproval) error {
	id := a.ComparisonAdvanceDeploymentID()
	if id == "" {
		return ErrComparisonCanaryStageChanged
	}
	// Use the same lock order as AdvanceCanary. A traffic change either
	// precedes the approval or runs after its decision commits.
	snapshot, err := pgLockCanaryRouteSnapshot(ctx, tx, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrComparisonCanaryStageChanged
		}
		return err
	}
	row, err := sqlc.New().LockComparisonApprovalDeployment(ctx, tx, mustPgUUID(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrComparisonCanaryStageChanged
	}
	if err != nil {
		return err
	}
	app := snapshot.App
	app.OrgID, app.PreviewOfSlug = pgUUIDString(row.OwningOrgID), row.PreviewOfSlug
	if !a.ReviewsComparisonApp(app) {
		return ErrComparisonCanaryStageChanged
	}
	if DeploymentStatus(row.Status) != DeployLive || (row.RolloutState != "pending" && row.RolloutState != "rolling_out") {
		return ErrComparisonCanaryStageChanged
	}
	d := Deployment{
		ID: row.DeploymentID, AppID: row.AppID, Scope: row.Scope, CanaryPreset: row.CanaryPreset,
		CanaryStep: int(row.CanaryStep), CanaryTotalSteps: int(row.CanaryTotalSteps), TrafficPercent: int(row.TrafficPercent),
		StageState: row.StageState,
	}
	g := a.ComparisonAdvance
	if err := checkReviewedComparisonCanary(ctx, tx, d, g.PredecessorDeploymentID, g.ComparisonCanaryStage); err != nil {
		return err
	}
	return checkComparisonCanaryAdvance(ctx, tx, d)
}
