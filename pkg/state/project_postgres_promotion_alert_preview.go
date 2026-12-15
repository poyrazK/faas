package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrPostgresPromotionCaptureBindingRequired = errors.New("PostgreSQL promotion capture requires a selected binding")

type PostgresPromotionQueryAlertPreviewReader interface {
	PostgresPromotionQueryAlertPreview(context.Context, ProjectEnvironment, string, api.PostgresPromotionQueryAlertPreviewOptions, time.Time, time.Time) (api.PostgresPromotionQueryAlertPreview, error)
}

func (s *PgStore) PostgresPromotionQueryAlertPreview(ctx context.Context, env ProjectEnvironment, orgID string, opts api.PostgresPromotionQueryAlertPreviewOptions, from, until time.Time) (api.PostgresPromotionQueryAlertPreview, error) {
	report := api.PostgresPromotionQueryAlertPreview{EnvironmentID: env.ID, From: from, Until: until}
	var rows []sqlc.ListPostgresPromotionQueryAlertPreviewCapturesRow
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		policy, err := readPostgresPromotionCapturePolicy(ctx, tx, env.ID, orgID)
		if err != nil {
			return err
		}
		if policy.BindingID == "" || policy.DatabaseID == "" {
			return ErrPostgresPromotionCaptureBindingRequired
		}
		report.BindingID, report.DatabaseID = policy.BindingID, policy.DatabaseID
		report.Baseline, report.BaselineSource = api.DefaultPostgresPromotionQueryAlertThresholds(), "defaults"
		if policy.RegressionAlert != nil {
			report.Baseline, report.BaselineSource = policy.RegressionAlert.Thresholds(), "saved_policy"
		}
		proposed, problem := report.Baseline.WithOverrides(opts.MinLatencyIncreasePercent, opts.MinAddedExecutionMSPerMinute)
		if problem != nil {
			return problem
		}
		report.Proposed = proposed
		rows, err = sqlc.New().ListPostgresPromotionQueryAlertPreviewCaptures(ctx, tx, sqlc.ListPostgresPromotionQueryAlertPreviewCapturesParams{
			EnvironmentID: mustPgUUID(env.ID), OrgID: mustPgUUID(orgID), BindingID: mustPgUUID(policy.BindingID),
			DatabaseID: mustPgUUID(policy.DatabaseID), AppID: mustPgUUID(policy.AppID),
			FromAt: pgTime(from), UntilAt: pgTime(until), RowLimit: api.PostgresPromotionQueryAlertPreviewLimit + 1,
		})
		return err
	})
	if err != nil {
		return report, mapErr(err)
	}

	report.Truncated = len(rows) > api.PostgresPromotionQueryAlertPreviewLimit
	rows = rows[:min(len(rows), api.PostgresPromotionQueryAlertPreviewLimit)]
	report.Items = make([]api.PostgresPromotionQueryAlertPreviewItem, 0, len(rows))
	for _, row := range rows {
		var result api.PostgresPromotionQueryImpact
		if err := json.Unmarshal(row.Result, &result); err != nil {
			return report, fmt.Errorf("read saved promotion comparison: %w", err)
		}
		report.Items = append(report.Items, previewPostgresPromotionQueryAlert(&report, row, result))
	}
	return report, nil
}

func previewPostgresPromotionQueryAlert(report *api.PostgresPromotionQueryAlertPreview, row sqlc.ListPostgresPromotionQueryAlertPreviewCapturesRow, result api.PostgresPromotionQueryImpact) api.PostgresPromotionQueryAlertPreviewItem {
	baseline, proposed := postgresPromotionThresholdVerdict(result, report.Baseline), postgresPromotionThresholdVerdict(result, report.Proposed)
	item := api.PostgresPromotionQueryAlertPreviewItem{
		PromotionID: row.PromotionID, CompletedAt: row.CompletedAt.Time, ComparisonCode: result.Code,
		BaselineVerdict: baseline, ProposedVerdict: proposed, Change: "unchanged",
	}
	report.Counts.Evaluated++
	if baseline == "insufficient_evidence" {
		item.Change = "insufficient_evidence"
		report.Counts.InsufficientEvidence++
	} else {
		report.Counts.Comparable++
	}
	if baseline == "eligible" {
		report.Counts.BaselineEligible++
	}
	if proposed == "eligible" {
		report.Counts.ProposedEligible++
	}
	switch {
	case baseline == "below_threshold" && proposed == "eligible":
		item.Change = "newly_eligible"
		report.Counts.NewlyEligible++
	case baseline == "eligible" && proposed == "below_threshold":
		item.Change = "no_longer_eligible"
		report.Counts.NoLongerEligible++
	}
	if row.FollowUpApp != "" {
		item.FollowUp = &api.PostgresPromotionQueryIncidentCall{
			Tool: api.PostgresPromotionQueryIncidentTool,
			Arguments: api.PostgresPromotionQueryIncidentArguments{
				App: row.FollowUpApp, Project: row.ProjectSlug, Environment: row.Environment,
				Database: report.DatabaseID, PromotionID: row.PromotionID,
			},
		}
	}
	return item
}

func postgresPromotionThresholdVerdict(result api.PostgresPromotionQueryImpact, thresholds api.PostgresPromotionQueryAlertThresholds) string {
	_, code := postgresPromotionQueryAlertDecision(result, thresholds.MinLatencyIncreasePercent, thresholds.MinAddedExecutionMSPerMinute)
	switch code {
	case "query_regression_detected":
		return "eligible"
	case "below_notification_threshold":
		return "below_threshold"
	default:
		return "insufficient_evidence"
	}
}

var _ PostgresPromotionQueryAlertPreviewReader = (*PgStore)(nil)
