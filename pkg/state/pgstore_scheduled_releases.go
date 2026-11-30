package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ ScheduledReleaseStore = (*PgStore)(nil)

func scheduledReleaseFromRow(r sqlc.ScheduledRelease, revision int32) ScheduledRelease {
	inProgress := r.CacheClaimUntil.Time.After(time.Now())
	s := ScheduledRelease{
		ID: pgUUIDString(r.ID), AccountID: pgUUIDString(r.AccountID), AppID: pgUUIDString(r.AppID),
		DeploymentID: pgUUIDString(r.DeploymentID), ReleaseAt: r.ReleaseAt.Time.UTC(),
		NotifyChannelIDs: pgUUIDStrings(r.NotifyChannelIds), OverrideFreeze: r.OverrideFreeze,
		OverrideFreezeIDs: pgUUIDStrings(r.OverrideFreezeIds), State: r.State, OutcomeCode: r.OutcomeCode,
		OutcomeDetail: r.OutcomeDetail, ScheduledBy: r.ScheduledBy,
		ScheduledByAccountID: pgUUIDString(r.ScheduledByAccountID), ScheduledByKeyID: pgUUIDString(r.ScheduledByKeyID),
		CreatedAt: r.CreatedAt.Time.UTC(),
		UpdatedAt: r.UpdatedAt.Time.UTC(), Revision: int(revision),
		CachePreparation: api.ScheduledCachePreparation{PlanVersion: r.CachePlanVersion, FailurePolicy: r.CacheFailurePolicy, StartCandidate: r.CacheStartCandidate},
		CacheOutcome:     r.CacheOutcome, CacheDetail: r.CacheDetail,
		CacheCandidateStart: r.CacheCandidateStart, CacheCandidateStartDetail: r.CacheCandidateStartDetail,
		CacheUsedPrestage: r.CacheUsedPrestage, CacheCutoverDelayReason: r.CacheCutoverDelayReason,
		CachePrestageAttempted:     r.CachePrestageAttemptID.Valid,
		CachePreparationInProgress: inProgress && r.CacheCandidateStart != api.ScheduledCacheCandidateStarting,
		CachePrestageInProgress:    inProgress && r.CachePrestageAttemptID.Valid && r.CacheClaimID == r.CachePrestageAttemptID,
	}
	if len(r.Canary) > 0 {
		s.Canary = json.RawMessage(r.Canary)
	}
	if r.StartedAt.Valid {
		at := r.StartedAt.Time.UTC()
		s.StartedAt = &at
	}
	return s
}

func (s *PgStore) ScheduleRelease(ctx context.Context, sr ScheduledRelease, replacedCode, replacedDetail string, now time.Time) (_ ScheduledRelease, _ []ScheduledRelease, resultErr error) {
	defer func() { resultErr = mapErr(resultErr) }()
	tx, err := s.beginAppTrafficMutation(ctx, sr.AppID)
	if err != nil {
		return ScheduledRelease{}, nil, fmt.Errorf("state: schedule release begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }() //nolint:errcheck // no-op after Commit
	created, replaced, err := scheduleReleaseTx(ctx, tx, sr, replacedCode, replacedDetail, now)
	if err != nil {
		return ScheduledRelease{}, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ScheduledRelease{}, nil, fmt.Errorf("state: schedule release commit: %w", err)
	}
	return created, replaced, nil
}

// scheduleReleaseTx shares the app lock with deployment creation and manual
// scheduling so only one of their schedules can replace the pending one.
func scheduleReleaseTx(ctx context.Context, tx pgx.Tx, sr ScheduledRelease, replacedCode, replacedDetail string, now time.Time) (ScheduledRelease, []ScheduledRelease, error) {
	if sr.ID == "" {
		sr.ID = uuid.NewString()
	}
	q := sqlc.New()
	cancelled, err := q.CancelPendingScheduledReleasesForApp(ctx, tx, sqlc.CancelPendingScheduledReleasesForAppParams{
		OutcomeCode: replacedCode, OutcomeDetail: replacedDetail, Now: pgTimestamptzUTC(now), AppID: mustPgUUID(sr.AppID),
	})
	if err != nil {
		return ScheduledRelease{}, nil, fmt.Errorf("state: cancel earlier scheduled release: %w", err)
	}
	var canary []byte
	if len(sr.Canary) > 0 {
		canary = []byte(sr.Canary)
	}
	row, err := q.InsertScheduledRelease(ctx, tx, sqlc.InsertScheduledReleaseParams{
		ID: mustPgUUID(sr.ID), AccountID: mustPgUUID(sr.AccountID), AppID: mustPgUUID(sr.AppID),
		DeploymentID: mustPgUUID(sr.DeploymentID), ReleaseAt: pgTimestamptzUTC(sr.ReleaseAt), Canary: canary,
		NotifyChannelIds: pgUUIDList(sr.NotifyChannelIDs), OverrideFreeze: sr.OverrideFreeze,
		OverrideFreezeIds: pgUUIDList(sr.OverrideFreezeIDs), ScheduledBy: sr.ScheduledBy,
		ScheduledByAccountID: dbSwitchNullUUID(sr.ScheduledByAccountID), ScheduledByKeyID: dbSwitchNullUUID(sr.ScheduledByKeyID),
		CachePlanVersion: sr.CachePreparation.PlanVersion, CacheFailurePolicy: sr.CachePreparation.FailurePolicy, CacheStartCandidate: sr.CachePreparation.StartCandidate,
		Now: pgTimestamptzUTC(now),
	})
	if err != nil {
		return ScheduledRelease{}, nil, fmt.Errorf("state: insert scheduled release: %w", err)
	}
	created, err := q.GetScheduledRelease(ctx, tx, row.ID)
	if err != nil {
		return ScheduledRelease{}, nil, err
	}
	replaced := make([]ScheduledRelease, 0, len(cancelled))
	for _, c := range cancelled {
		previous, err := q.GetScheduledRelease(ctx, tx, c.ID)
		if err != nil {
			return ScheduledRelease{}, nil, err
		}
		replaced = append(replaced, scheduledReleaseFromRow(previous.ScheduledRelease, previous.Revision))
	}
	return scheduledReleaseFromRow(created.ScheduledRelease, created.Revision), replaced, nil
}

func (s *PgStore) ScheduledRelease(ctx context.Context, id string) (ScheduledRelease, error) {
	row, err := sqlc.New().GetScheduledRelease(ctx, s.pool, mustPgUUID(id))
	if err != nil {
		return ScheduledRelease{}, mapErr(err)
	}
	return scheduledReleaseFromRow(row.ScheduledRelease, row.Revision), nil
}

func (s *PgStore) LatestScheduledRelease(ctx context.Context, deploymentID string) (ScheduledRelease, error) {
	row, err := sqlc.New().GetLatestScheduledReleaseForDeployment(ctx, s.pool, mustPgUUID(deploymentID))
	if err != nil {
		return ScheduledRelease{}, mapErr(err)
	}
	return scheduledReleaseFromRow(row.ScheduledRelease, row.Revision), nil
}

func (s *PgStore) ListScheduledReleases(ctx context.Context, accountID, appID string, limit int) ([]ScheduledRelease, error) {
	app := pgtype.UUID{}
	if appID != "" {
		app = mustPgUUID(appID)
	}
	rows, err := sqlc.New().ListScheduledReleases(ctx, s.pool, sqlc.ListScheduledReleasesParams{
		AccountID: mustPgUUID(accountID), AppID: app, MaxRows: int32(limit),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ScheduledRelease, 0, len(rows))
	for _, r := range rows {
		out = append(out, scheduledReleaseFromRow(r.ScheduledRelease, r.Revision))
	}
	return out, nil
}

func (s *PgStore) DueScheduledReleases(ctx context.Context, now time.Time, limit int) ([]ScheduledRelease, error) {
	return s.DueScheduledReleasesPage(ctx, now, limit, ReleaseScanCursor{})
}

func (s *PgStore) DueScheduledReleasesPage(ctx context.Context, now time.Time, limit int, cursor ReleaseScanCursor) ([]ScheduledRelease, error) {
	afterAt, afterID, err := cursor.parameters()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		return nil, nil
	}
	rows, err := sqlc.New().ListDueScheduledReleases(ctx, s.pool, sqlc.ListDueScheduledReleasesParams{
		Now: pgTimestamptzUTC(now), MaxRows: int32(limit),
		AfterReleaseAt: afterAt, AfterID: afterID,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ScheduledRelease, 0, len(rows))
	for _, r := range rows {
		out = append(out, scheduledReleaseFromRow(r.ScheduledRelease, r.Revision))
	}
	return out, nil
}

func (s *PgStore) FinishScheduledRelease(ctx context.Context, id, state, code, detail string, now time.Time) (ScheduledRelease, error) {
	if _, err := sqlc.New().FinishScheduledRelease(ctx, s.pool, sqlc.FinishScheduledReleaseParams{
		State: state, OutcomeCode: code, OutcomeDetail: detail, Now: pgTimestamptzUTC(now), ID: mustPgUUID(id),
	}); err != nil {
		return ScheduledRelease{}, mapErr(err)
	}
	return s.ScheduledRelease(ctx, id)
}

func (s *PgStore) ClaimScheduledCachePreparation(ctx context.Context, scheduleID, claimID string, dueAt time.Time) (bool, error) {
	count, err := sqlc.New().ClaimScheduledCachePreparation(ctx, s.pool, sqlc.ClaimScheduledCachePreparationParams{
		ID: mustPgUUID(scheduleID), ClaimID: mustPgUUID(claimID), DueAt: pgTimestamptzUTC(dueAt),
	})
	return count == 1, err
}

func (s *PgStore) ReleaseScheduledCachePreparationClaim(ctx context.Context, scheduleID, claimID string) error {
	return sqlc.New().ReleaseScheduledCachePreparationClaim(ctx, s.pool, sqlc.ReleaseScheduledCachePreparationClaimParams{
		ID: mustPgUUID(scheduleID), ClaimID: mustPgUUID(claimID),
	})
}

func (s *PgStore) ListScheduledCacheCandidateStarts(ctx context.Context, now time.Time, limit int) ([]ScheduledRelease, error) {
	rows, err := sqlc.New().ListScheduledCacheCandidateStarts(ctx, s.pool, sqlc.ListScheduledCacheCandidateStartsParams{
		BeforeOrAt: pgTimestamptzUTC(now.Add(api.ScheduledCacheCandidateStartLead)), MaxRows: int32(limit),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ScheduledRelease, 0, len(rows))
	for _, row := range rows {
		out = append(out, scheduledReleaseFromRow(row.ScheduledRelease, row.Revision))
	}
	return out, nil
}

func (s *PgStore) ClaimScheduledCacheCandidateStart(ctx context.Context, scheduleID, claimID string, now time.Time) (bool, error) {
	count, err := sqlc.New().ClaimScheduledCacheCandidateStart(ctx, s.pool, sqlc.ClaimScheduledCacheCandidateStartParams{
		ID: mustPgUUID(scheduleID), ClaimID: mustPgUUID(claimID), BeforeOrAt: pgTimestamptzUTC(now.Add(api.ScheduledCacheCandidateStartLead)),
	})
	return count == 1, err
}

func (s *PgStore) ValidateScheduledCacheCandidateStart(ctx context.Context, scheduleID, claimID, appID, deploymentID, version string) (bool, error) {
	return sqlc.New().ValidateScheduledCacheCandidateStart(ctx, s.pool, sqlc.ValidateScheduledCacheCandidateStartParams{
		ID: mustPgUUID(scheduleID), ClaimID: mustPgUUID(claimID), AppID: mustPgUUID(appID),
		DeploymentID: mustPgUUID(deploymentID), PlanVersion: version,
	})
}

func (s *PgStore) RecordScheduledCacheCandidateStart(ctx context.Context, scheduleID, claimID, result, detail string) (bool, error) {
	count, err := sqlc.New().RecordScheduledCacheCandidateStart(ctx, s.pool, sqlc.RecordScheduledCacheCandidateStartParams{
		ID: mustPgUUID(scheduleID), ClaimID: mustPgUUID(claimID), Result: result, Detail: detail,
	})
	return count == 1, err
}

func (s *PgStore) ExpireScheduledCacheCandidateStart(ctx context.Context, scheduleID, detail string) (bool, error) {
	count, err := sqlc.New().ExpireScheduledCacheCandidateStart(ctx, s.pool, sqlc.ExpireScheduledCacheCandidateStartParams{
		ID: mustPgUUID(scheduleID), Detail: detail,
	})
	return count == 1, err
}

func (s *PgStore) StartScheduledRelease(ctx context.Context, start ScheduledReleaseStart) (Deployment, error) {
	return s.updateDeploymentTraffic(withScheduledStart(ctx, start), start.DeploymentID, start.startPercent(), nil, nil)
}

// checkScheduledStartTx locks the schedule a traffic change starts and
// refuses a schedule that is no longer pending or a release that is not
// parked.
func checkScheduledStartTx(ctx context.Context, tx pgx.Tx, start ScheduledReleaseStart, deploymentID string) error {
	q := sqlc.New()
	row, err := q.LockScheduledRelease(ctx, tx, mustPgUUID(start.ScheduleID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("state: lock scheduled release: %w", err)
	}
	if row.State != ScheduledReleasePending || !sameDeploymentID(pgUUIDString(row.DeploymentID), deploymentID) {
		return ErrNotFound
	}
	if start.Cache != nil && (row.ReleaseAt.Time.After(start.Now) || pgUUIDString(row.CacheClaimID) != start.Cache.ClaimID ||
		!row.CacheClaimUntil.Time.After(time.Now())) {
		return ErrNotFound
	}
	if err := start.checkCache(api.ScheduledCachePreparation{PlanVersion: row.CachePlanVersion, FailurePolicy: row.CacheFailurePolicy}); err != nil {
		return err
	}
	parked, err := q.ReadScheduledStartDeployment(ctx, tx, mustPgUUID(deploymentID))
	if err != nil {
		return fmt.Errorf("state: read scheduled release: %w", mapErr(err))
	}
	if parked.TrafficPercent != 0 || parked.CanaryTotalSteps != 0 {
		return ErrScheduledReleaseNotParked
	}
	return nil
}

func publishScheduledCacheWithPromotion(ctx context.Context, tx pgx.Tx, d Deployment, start ScheduledReleaseStart) error {
	var owned bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM response_cache_preparations p JOIN scheduled_releases sr ON sr.id = p.scheduled_release_id
		WHERE p.app_id = $1 AND p.deployment_id = $2 AND p.scheduled_release_id = $3
		  AND p.edge_attempt_id = CASE WHEN $6::boolean THEN sr.cache_prestage_attempt_id ELSE $4::uuid END
		  AND (NOT $6::boolean OR p.prepared_at <= sr.release_at)
		  AND p.edge_stage_id = $5 AND p.publication_id IS NULL
	)`, d.AppID, d.ID, start.ScheduleID, start.Cache.ClaimID, start.Cache.Prepared.StageID, start.Cache.Prestaged).Scan(&owned); err != nil {
		return err
	}
	if !owned {
		return ErrPreparedCachePromotion
	}
	return publishPreparedCacheWithPromotion(ctx, tx, d, *start.Cache.Prepared)
}

// stampScheduledStartTx records the started rollout on the release and the
// schedule, inside the traffic change that gave the release its traffic.
func stampScheduledStartTx(ctx context.Context, tx pgx.Tx, start ScheduledReleaseStart, deploymentID string) error {
	q := sqlc.New()
	now := pgTimestamptzUTC(start.Now)
	var err error
	if start.Ladder.TotalSteps > 0 {
		var stages []byte
		if len(start.Ladder.Stages) > 0 {
			stages = []byte(start.Ladder.Stages)
		}
		err = q.StampScheduledCanaryStart(ctx, tx, sqlc.StampScheduledCanaryStartParams{
			CanaryPreset: start.Ladder.Preset, CanaryStages: stages, CanaryTotalSteps: int32(start.Ladder.TotalSteps),
			Now: now, ID: mustPgUUID(deploymentID),
		})
	} else {
		err = q.StampScheduledCutoverStart(ctx, tx, sqlc.StampScheduledCutoverStartParams{Now: now, ID: mustPgUUID(deploymentID)})
	}
	if err != nil {
		return fmt.Errorf("state: stamp scheduled release rollout: %w", mapErr(err))
	}
	params := sqlc.MarkScheduledReleaseStartedParams{Now: now, ID: mustPgUUID(start.ScheduleID)}
	if start.Cache != nil {
		params.CacheOutcome, params.CacheDetail = start.Cache.Outcome(), start.Cache.Detail
		params.CacheUsedPrestage = start.Cache.Prestaged && start.Cache.Prepared != nil
		if start.Cache.PreparedAtCutover {
			params.DelayReason = api.ScheduledCacheDelayPreparation
		}
	}
	if err := q.MarkScheduledReleaseStarted(ctx, tx, params); err != nil {
		return fmt.Errorf("state: mark scheduled release started: %w", err)
	}
	return nil
}
