package state

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrComparisonAdvanceClaimLost = errors.New("the comparison advance no longer has a valid execution claim")

type ComparisonAdvanceExecutionClaim struct {
	Approval   AgentApproval
	LeaseUntil time.Time
}

type ComparisonApprovalExecutionStore interface {
	QueueApprovedComparisonAdvance(ctx context.Context, id, deciderID string) error
	ClaimApprovedComparisonAdvance(context.Context) (ComparisonAdvanceExecutionClaim, error)
	FinishApprovedComparisonAdvance(context.Context, ComparisonAdvanceExecutionClaim, string, string) error
}

func (a AgentApproval) EffectiveComparisonExecution(now time.Time) *api.ComparisonApprovalExecution {
	out := a.ComparisonExecution
	switch out.Status {
	case "":
		return nil
	case api.ComparisonApprovalQueued, api.ComparisonApprovalApplying:
		if !now.Before(a.ExpiresAt) {
			out.Status = api.ComparisonApprovalExpired
		}
	}
	return &out
}

func comparisonApprovalAuditID(id int64) string {
	if id <= 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

func (s *PgStore) ClaimApprovedComparisonAdvance(ctx context.Context) (ComparisonAdvanceExecutionClaim, error) {
	row, err := sqlc.New().ClaimApprovedComparisonAdvance(ctx, s.pool)
	if err != nil {
		return ComparisonAdvanceExecutionClaim{}, mapErr(err)
	}
	return ComparisonAdvanceExecutionClaim{Approval: agentApprovalFromRow(row), LeaseUntil: row.ComparisonExecutionLeaseUntil.Time}, nil
}

func (s *PgStore) FinishApprovedComparisonAdvance(ctx context.Context, claim ComparisonAdvanceExecutionClaim, status, code string) error {
	if (status != api.ComparisonApprovalStale && status != api.ComparisonApprovalBlocked) || code == "" {
		return ErrInvalidArgument
	}
	_, err := sqlc.New().FinishApprovedComparisonAdvance(ctx, s.pool, sqlc.FinishApprovedComparisonAdvanceParams{
		ID: mustPgUUID(claim.Approval.ID), LeaseUntil: pgTime(claim.LeaseUntil), Status: status, Code: code,
	})
	return mapErr(err)
}

func lockApprovedComparisonAdvance(ctx context.Context, tx pgx.Tx, id string, params CanaryAdvanceParams, claim ComparisonAdvanceExecutionClaim) error {
	row, err := sqlc.New().LockApprovedComparisonAdvance(ctx, tx, sqlc.LockApprovedComparisonAdvanceParams{
		ID: mustPgUUID(claim.Approval.ID), LeaseUntil: pgTime(claim.LeaseUntil),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrComparisonAdvanceClaimLost
	}
	if err != nil {
		return err
	}
	a := agentApprovalFromRow(row)
	if a.ComparisonAdvance == nil || a.ComparisonAdvanceDeploymentID() != id || a.DecidedBy != claim.Approval.DecidedBy || params.ComparisonAdvance == nil ||
		*params.ComparisonAdvance != *a.ComparisonAdvance {
		return ErrComparisonAdvanceClaimLost
	}
	return nil
}

func commitApprovedComparisonAdvance(ctx context.Context, tx pgx.Tx, claim ComparisonAdvanceExecutionClaim, auditID int64) error {
	n, err := sqlc.New().CommitApprovedComparisonAdvance(ctx, tx, sqlc.CommitApprovedComparisonAdvanceParams{
		ID: mustPgUUID(claim.Approval.ID), LeaseUntil: pgTime(claim.LeaseUntil), AuditID: auditID,
	})
	if err == nil && n != 1 {
		return ErrComparisonAdvanceClaimLost
	}
	return err
}
