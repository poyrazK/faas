package state

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbqueryerrors"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type PostgresPromotionTimelineReader interface {
	PostgresPromotionTimeline(context.Context, ProjectEnvironment, string, string, bool, time.Time) (api.PostgresPromotionTimeline, error)
	PostgresPromotionSavedTimeline(context.Context, ProjectEnvironment, string, string, bool, time.Time) (api.PostgresPromotionTimeline, error)
}

func (s *PgStore) PostgresPromotionTimeline(ctx context.Context, env ProjectEnvironment, orgID, promotionID string, byBinding bool, now time.Time) (api.PostgresPromotionTimeline, error) {
	var out api.PostgresPromotionTimeline
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		out, err = readLivePostgresPromotionTimeline(ctx, tx, env, orgID, promotionID, byBinding, now)
		return err
	})
	return out, mapErr(err)
}

func readLivePostgresPromotionTimeline(ctx context.Context, db sqlc.DBTX, env ProjectEnvironment, orgID, promotionID string, byBinding bool, now time.Time) (api.PostgresPromotionTimeline, error) {
	row, err := readPostgresPromotionCapture(ctx, db, env.ID, orgID, promotionID, false, now)
	if err != nil {
		return api.PostgresPromotionTimeline{}, err
	}
	out, err := promotionTimelineFromCapture(env, row, now)
	if err != nil || out.Before == nil {
		return out, err
	}
	if row.DatabaseAccountID == "" {
		unavailable := api.PostgresPromotionTimelineSource{Status: "unavailable", Code: "captured_database_owner_changed"}
		out.Sources.ComputeActivity = unavailable
		out.Sources.QueryErrors.Before.PostgresPromotionTimelineSource = unavailable
		out.Sources.QueryErrors.After.PostgresPromotionTimelineSource = unavailable
		return out, nil
	}
	params := sqlc.ReadPostgresPromotionTimelineSQLStatesParams{
		DatabaseID: mustPgUUID(out.DatabaseID), DatabaseAccountID: mustPgUUID(row.DatabaseAccountID),
		ProjectID: mustPgUUID(env.ProjectID), OrgID: mustPgUUID(orgID), Environment: env.Slug, ByBinding: byBinding,
	}
	err = loadPostgresPromotionTimelineActivity(ctx, db, params, &out, now)
	return out, err
}

func promotionTimelineFromCapture(env ProjectEnvironment, row sqlc.ListPostgresPromotionCaptureHistoryRow, now time.Time) (api.PostgresPromotionTimeline, error) {
	history := projectPostgresPromotionHistoryItem(row, now)
	unavailable := api.PostgresPromotionTimelineSource{Status: "unavailable", Code: "comparison_windows_unavailable"}
	out := api.PostgresPromotionTimeline{
		PromotionID: row.PromotionID, ProjectID: env.ProjectID, Project: row.ProjectSlug,
		EnvironmentID: env.ID, Environment: row.Environment, FromEnvironment: row.FromEnvironment,
		DatabaseID: history.DatabaseID, PreviousReleaseID: row.PreviousReleaseID, TargetReleaseID: row.TargetReleaseID,
		Scope: "database_wide", CheckedAt: now, Events: []api.PostgresPromotionTimelineEvent{},
		Sources: api.PostgresPromotionTimelineSources{
			Promotion:       api.PostgresPromotionTimelineSource{Status: "observed", Code: row.PromotionStatus},
			Comparison:      api.PostgresPromotionTimelineSource{Status: history.Status, Code: history.Code, RetryAt: history.RetryAt},
			ComputeActivity: unavailable,
			QueryErrors: api.PostgresPromotionTimelineQueryErrors{
				Before: api.PostgresPromotionTimelineErrorWindow{PostgresPromotionTimelineSource: unavailable},
				After:  api.PostgresPromotionTimelineErrorWindow{PostgresPromotionTimelineSource: unavailable},
			},
		},
	}
	if len(row.ComparisonResult) > 0 && row.MatchesReleaseGraph && history.CapturedAt != nil {
		var impact api.PostgresPromotionQueryImpact
		if err := json.Unmarshal(row.ComparisonResult, &impact); err != nil {
			return out, fmt.Errorf("read saved promotion comparison: %w", err)
		}
		if validPromotionTimelineWindows(impact) {
			addPostgresPromotionTimelineWindows(&out, impact)
		}
	} else if len(row.ComparisonResult) > 0 && !row.MatchesReleaseGraph {
		out.Sources.Comparison.Status, out.Sources.Comparison.Code = "unavailable", "capture_release_evidence_unavailable"
	}
	addPromotionTimelineEvent(&out, timestamptzToTimePtr(row.PromotionCreatedAt), "promotion_started", "promotion", "")
	addPromotionTimelineEvent(&out, timestamptzToTimePtr(row.VerificationStartedAt), "verification_started", "promotion", "")
	addPromotionTimelineEvent(&out, timestamptzToTimePtr(row.VerificationCompletedAt), "verification_completed", "promotion", "")
	if row.PromotionCompletedAt.Valid && (!row.VerificationCompletedAt.Valid || !row.PromotionCompletedAt.Time.Equal(row.VerificationCompletedAt.Time)) {
		addPromotionTimelineEvent(&out, timestamptzToTimePtr(row.PromotionCompletedAt), "promotion_completed", "promotion", "")
	}
	if history.CapturedAt != nil && row.MatchesReleaseGraph {
		addPromotionTimelineEvent(&out, history.CapturedAt, "comparison_captured", "comparison", "")
	}
	sortPromotionTimelineEvents(out.Events)
	return out, nil
}

func validPromotionTimelineWindows(impact api.PostgresPromotionQueryImpact) bool {
	before, after := impact.Before, impact.After
	return before != nil && after != nil && !before.Start.IsZero() && before.Start.Before(before.End) &&
		!before.End.After(after.Start) && after.Start.Before(after.End)
}

func addPostgresPromotionTimelineWindows(out *api.PostgresPromotionTimeline, impact api.PostgresPromotionQueryImpact) {
	out.Before = &api.PostgresPromotionTimelineWindow{PostgresObservationWindow: *impact.Before}
	out.After = &api.PostgresPromotionTimelineWindow{PostgresObservationWindow: *impact.After}
	out.Sources.Comparison.From, out.Sources.Comparison.Until = &out.Before.Start, &out.After.End
	addPromotionTimelineEvent(out, impact.CutoverAt, "release_cutover", "comparison", "")
	if impact.Comparison == nil {
		return
	}
	for _, pair := range []struct {
		window *api.PostgresPromotionTimelineWindow
		sample api.PostgresQueryComparisonWindow
	}{{out.Before, impact.Comparison.Before}, {out.After, impact.Comparison.After}} {
		pair.window.CoveragePercent, pair.window.ObservedBoots = &pair.sample.CoveragePercent, pair.sample.ObservedBoots
		pair.window.ObservedThrough, pair.window.BootAt = pair.sample.ObservedThrough, pair.sample.BootAt
		addPromotionTimelineEvent(out, pair.window.ObservedThrough, "query_sample_observed", "comparison", "")
	}
	addPromotionTimelineEvent(out, out.Before.BootAt, "database_boot_observed", "comparison", "")
	if out.After.BootAt != nil && (out.Before.BootAt == nil || !out.Before.BootAt.Equal(*out.After.BootAt)) {
		addPromotionTimelineEvent(out, out.After.BootAt, "database_boot_observed", "comparison", "")
	}
}

func addPromotionTimelineEvent(out *api.PostgresPromotionTimeline, at *time.Time, kind, source, likelyCause string) {
	if at == nil || at.IsZero() || at.After(out.CheckedAt) {
		return
	}
	phase := "outside"
	if out.Before != nil && !at.Before(out.Before.Start) && at.Before(out.After.End) {
		switch {
		case at.Before(out.Before.End):
			phase = "before"
		case at.Before(out.After.Start):
			phase = "rollout"
		default:
			phase = "after"
		}
	}
	out.Events = append(out.Events, api.PostgresPromotionTimelineEvent{
		At: at.UTC(), Kind: kind, Source: source, Phase: phase, LikelyCause: likelyCause,
	})
}

func sortPromotionTimelineEvents(events []api.PostgresPromotionTimelineEvent) {
	slices.SortStableFunc(events, func(a, b api.PostgresPromotionTimelineEvent) int {
		if order := a.At.Compare(b.At); order != 0 {
			return order
		}
		return cmp.Compare(a.Kind, b.Kind)
	})
}

func loadPostgresPromotionTimelineActivity(ctx context.Context, db sqlc.DBTX, params sqlc.ReadPostgresPromotionTimelineSQLStatesParams, out *api.PostgresPromotionTimeline, now time.Time) error {
	q := sqlc.New()
	compute := retainedPromotionTimelineWindow(out.Before.Start, out.After.End, now, api.ManagedPostgresActivityRetention, "retained_compute_starts")
	if compute.From != nil {
		rows, err := q.ListPostgresPromotionTimelineStarts(ctx, db, sqlc.ListPostgresPromotionTimelineStartsParams{
			DatabaseID: params.DatabaseID, DatabaseAccountID: params.DatabaseAccountID, FromAt: pgTime(*compute.From), UntilAt: pgTime(*compute.Until),
			RowLimit: api.ManagedPostgresActivityMaxStarts + 1,
		})
		if err != nil {
			return err
		}
		switch {
		case len(rows) > api.ManagedPostgresActivityMaxStarts:
			compute.Status, compute.Code = "partial", "compute_starts_truncated"
		case len(rows) == 0 && compute.Status == "observed":
			compute.Status, compute.Code = "empty", "no_recorded_compute_starts"
		}
		for _, row := range rows[:min(len(rows), api.ManagedPostgresActivityMaxStarts)] {
			addPromotionTimelineEvent(out, timestamptzToTimePtr(row.StartedAt), "database_compute_started", "compute_activity", row.Cause)
		}
	}
	out.Sources.ComputeActivity = compute
	before, beforeGroups, err := readPromotionTimelineErrorWindow(ctx, db, params, out.Before.PostgresObservationWindow, now)
	if err != nil {
		return err
	}
	after, afterGroups, err := readPromotionTimelineErrorWindow(ctx, db, params, out.After.PostgresObservationWindow, now)
	if err != nil {
		return err
	}
	out.Sources.QueryErrors = api.PostgresPromotionTimelineQueryErrors{Before: before, After: after}
	if params.ByBinding && (before.Counts != nil || after.Counts != nil) {
		addPromotionTimelineBindingBreakdown(out, beforeGroups, afterGroups)
	}
	sortPromotionTimelineEvents(out.Events)
	return nil
}

func readPromotionTimelineErrorWindow(ctx context.Context, db sqlc.DBTX, params sqlc.ReadPostgresPromotionTimelineSQLStatesParams, window api.PostgresObservationWindow, now time.Time) (api.PostgresPromotionTimelineErrorWindow, []sqlc.ReadPostgresPromotionTimelineSQLStatesRow, error) {
	out := api.PostgresPromotionTimelineErrorWindow{
		PostgresPromotionTimelineSource: retainedPromotionTimelineWindow(window.Start, window.End, now, dbqueryerrors.Retention, "retained_error_counts_only"),
	}
	if out.From == nil {
		return out, nil, nil
	}
	params.FromAt, params.UntilAt = pgTime(*out.From), pgTime(*out.Until)
	rows, err := sqlc.New().ReadPostgresPromotionTimelineSQLStates(ctx, db, params)
	if err != nil {
		return out, nil, err
	}
	if len(rows) == 0 || !rows[0].IsTotal {
		return out, nil, fmt.Errorf("read timeline SQLSTATE totals: missing aggregate row")
	}
	record := rows[0]
	out.CollectionEnabledNow = &record.Enabled
	if record.Deadlock+record.LockNotAvailable+record.QueryCanceled == 0 {
		if out.Status == "observed" {
			out.Status, out.Code = "empty", "no_retained_matching_errors"
			if !record.Enabled {
				out.Status, out.Code = "unavailable", "error_collection_disabled"
			}
		}
		if !record.Enabled {
			return out, nil, nil
		}
	}
	counts := promotionTimelineSQLStateCounts(record)
	out.Counts = &counts
	return out, rows[1:], nil
}

// The bounds describe what can be read from retention, independent of the
// completeness of the collector's evidence within those bounds.
func retainedPromotionTimelineWindow(from, until, now time.Time, retention time.Duration, code string) api.PostgresPromotionTimelineSource {
	cutoff := now.Add(-retention)
	if !until.After(cutoff) {
		return api.PostgresPromotionTimelineSource{Status: "expired", Code: "outside_retention"}
	}
	if !from.Before(now) {
		return api.PostgresPromotionTimelineSource{Status: "pending", Code: "window_not_started"}
	}
	out := api.PostgresPromotionTimelineSource{Status: "observed", Code: code}
	if from.Before(cutoff) {
		from, out.Status, out.Code = cutoff, "partial", "retention_clamped"
	}
	if until.After(now) {
		until, out.Status, out.Code = now, "partial", "window_not_closed"
	}
	out.From, out.Until = &from, &until
	return out
}

var _ PostgresPromotionTimelineReader = (*PgStore)(nil)
