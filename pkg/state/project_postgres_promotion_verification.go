package state

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type PostgresPromotionVerificationReader interface {
	PostgresPromotionVerification(context.Context, ProjectEnvironment, string, string, api.PostgresPromotionQueryAlertThresholds, bool, time.Time) (api.PostgresPromotionVerification, error)
}

func (s *PgStore) PostgresPromotionVerification(ctx context.Context, env ProjectEnvironment, orgID, promotionID string, thresholds api.PostgresPromotionQueryAlertThresholds, explain bool, now time.Time) (api.PostgresPromotionVerification, error) {
	row, err := readPostgresPromotionCapture(ctx, s.pool, env.ID, orgID, promotionID, false, now)
	if err != nil {
		return api.PostgresPromotionVerification{}, err
	}
	return postgresPromotionVerification(env, row, thresholds, explain, now)
}

func readPostgresPromotionCapture(ctx context.Context, db sqlc.DBTX, environmentID, orgID, promotionID string, saved bool, now time.Time) (sqlc.ListPostgresPromotionCaptureHistoryRow, error) {
	rows, err := sqlc.New().ListPostgresPromotionCaptureHistory(ctx, db, sqlc.ListPostgresPromotionCaptureHistoryParams{
		EnvironmentID: mustPgUUID(environmentID), OrgID: mustPgUUID(orgID),
		PromotionIds: []pgtype.UUID{mustPgUUID(promotionID)}, IncludeComparison: !saved, IncludeSavedTimeline: saved, CheckedAt: pgTime(now),
	})
	if err != nil {
		return sqlc.ListPostgresPromotionCaptureHistoryRow{}, mapErr(err)
	}
	if len(rows) == 0 {
		return sqlc.ListPostgresPromotionCaptureHistoryRow{}, ErrNotFound
	}
	return rows[0], nil
}

func postgresPromotionVerification(env ProjectEnvironment, row sqlc.ListPostgresPromotionCaptureHistoryRow, thresholds api.PostgresPromotionQueryAlertThresholds, explain bool, now time.Time) (api.PostgresPromotionVerification, error) {
	evidence := projectPostgresPromotionHistoryItem(row, now)
	out := api.PostgresPromotionVerification{
		PromotionID: row.PromotionID, ProjectID: env.ProjectID, Project: row.ProjectSlug,
		EnvironmentID: env.ID, Environment: row.Environment, FromEnvironment: row.FromEnvironment,
		PreviousReleaseID: row.PreviousReleaseID, TargetReleaseID: row.TargetReleaseID, DatabaseID: evidence.DatabaseID,
		Thresholds: thresholds, CheckedAt: now, CapturedAt: evidence.CapturedAt, ExpiresAt: evidence.ExpiresAt,
		FollowUp: evidence.FollowUp, Status: api.PostgresPromotionVerificationInconclusive, Code: evidence.Code,
	}
	switch {
	case row.VerificationStatus == "failed":
		out.Code = "verification_failed"
	case row.PromotionStatus == "failed":
		out.Code = "promotion_failed"
	case row.PromotionStatus == "running" || row.VerificationStatus == "pending" || row.VerificationStatus == "verifying":
		out.Status, out.Code = api.PostgresPromotionVerificationPending, "promotion_verification_pending"
	case row.PromotionStatus != "succeeded" || row.VerificationStatus != "verified":
		out.Code = "promotion_not_verified"
	case evidence.Status == "pending":
		out.Status, out.RetryAt = api.PostgresPromotionVerificationPending, evidence.RetryAt
		if out.RetryAt == nil && row.ReadyAt.Valid && row.ReadyAt.Time.After(now) {
			out.RetryAt = timestamptzToTimePtr(row.ReadyAt)
		}
	case evidence.Status == "captured":
		if !row.MatchesReleaseGraph || len(row.ComparisonResult) == 0 {
			out.Code = "capture_release_evidence_unavailable"
			return out, nil
		}
		var result api.PostgresPromotionQueryImpact
		if err := json.Unmarshal(row.ComparisonResult, &result); err != nil {
			return out, fmt.Errorf("read saved promotion comparison: %w", err)
		}
		evaluatePostgresPromotionVerification(&out, result, explain)
	}
	return out, nil
}

func evaluatePostgresPromotionVerification(out *api.PostgresPromotionVerification, result api.PostgresPromotionQueryImpact, explain bool) {
	var onMatch func(api.PostgresQueryComparisonRow)
	matches := []api.PostgresPromotionVerificationQuery{}
	if explain {
		onMatch = func(row api.PostgresQueryComparisonRow) {
			matches = append(matches, api.PostgresPromotionVerificationQuery{
				QueryID: row.QueryID, Before: *row.Before, After: *row.After,
				LatencyIncreasePercent:    100 * (row.After.MeanExecutionMS - row.Before.MeanExecutionMS) / row.Before.MeanExecutionMS,
				AddedExecutionMSPerMinute: row.After.ExecutionMSPerMinute - row.Before.ExecutionMSPerMinute,
			})
		}
	}
	_, out.Code = evaluatePostgresPromotionQueryAlert(result, out.Thresholds.MinLatencyIncreasePercent, out.Thresholds.MinAddedExecutionMSPerMinute, onMatch)
	switch out.Code {
	case "query_regression_detected":
		out.Status = api.PostgresPromotionVerificationRegressed
	case "below_notification_threshold":
		out.Status, out.Code = api.PostgresPromotionVerificationPassed, "within_query_budget"
	default:
		return
	}
	if !explain {
		return
	}
	slices.SortFunc(matches, func(a, b api.PostgresPromotionVerificationQuery) int {
		if order := cmp.Compare(b.AddedExecutionMSPerMinute, a.AddedExecutionMSPerMinute); order != 0 {
			return order
		}
		return cmp.Compare(a.QueryID, b.QueryID)
	})
	explanation := api.PostgresPromotionVerificationExplanation{
		Scope: "database_wide", BeforeCoveragePercent: result.Comparison.Before.CoveragePercent,
		AfterCoveragePercent: result.Comparison.After.CoveragePercent, MatchingQueryCount: len(matches),
		Queries: matches[:min(len(matches), api.PostgresPromotionVerificationQueryLimit)],
	}
	if len(matches) > 0 {
		explanation.LargestAddedExecutionMSPerMinute = matches[0].AddedExecutionMSPerMinute
	}
	out.Explanation = &explanation
}

var _ PostgresPromotionVerificationReader = (*PgStore)(nil)
