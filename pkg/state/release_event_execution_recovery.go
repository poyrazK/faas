package state

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const releaseExecutionRecoveryTokenPrefix = "ree1."

type ReleaseEventExecutionRecoveryStore interface {
	PreviewReleaseEventExecutionRecovery(context.Context, string, string, string, string, int) (api.ReleaseEventExecutionRecoveryPreview, error)
	ApplyReleaseEventExecutionRecovery(context.Context, string, string, string, string) (api.EventRecoveryJob, error)
	ListReleaseEventExecutionRecoveryItems(context.Context, string, string, string, string, int64, int) (api.EventRecoveryItems, error)
}

type releaseExecutionRecoveryToken struct {
	Window   uuid.UUID   `json:"window"`
	AfterAt  *time.Time  `json:"at,omitempty"`
	AfterID  *uuid.UUID  `json:"after,omitempty"`
	Selected []uuid.UUID `json:"ids,omitempty"`
}

func (token releaseExecutionRecoveryToken) encode() string {
	raw, _ := json.Marshal(token)
	return releaseExecutionRecoveryTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

func decodeReleaseExecutionRecoveryToken(encoded string) (releaseExecutionRecoveryToken, error) {
	var token releaseExecutionRecoveryToken
	payload, ok := strings.CutPrefix(encoded, releaseExecutionRecoveryTokenPrefix)
	if !ok || len(payload) > 8<<10 {
		return token, ErrReleaseEventRecoveryQuery
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || json.Unmarshal(raw, &token) != nil || token.Window == uuid.Nil {
		return token, ErrReleaseEventRecoveryQuery
	}
	return token, nil
}

func loadReleaseExecutionRecoveryWindow(ctx context.Context, tx pgx.Tx, scope releaseEventRecoveryScope, windowID pgtype.UUID) (sqlc.ReleaseEventExecutionRecoveryWindowRow, error) {
	q := sqlc.New()
	window, err := q.ReleaseEventExecutionRecoveryWindow(ctx, tx, sqlc.ReleaseEventExecutionRecoveryWindowParams{
		AccountID: scope.account, AppID: scope.app, DeploymentID: scope.deployment, WindowID: windowID,
	})
	if err == nil {
		_, err = q.ReleaseEventExecutionRecoveryServing(ctx, tx, sqlc.ReleaseEventExecutionRecoveryServingParams{
			AppID: scope.app, WindowID: window.RestoredWindowID,
		})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return window, ErrReleaseEventRecoveryWindow
	}
	return window, err
}

func releaseExecutionRecoveryCandidates(ctx context.Context, tx pgx.Tx, scope releaseEventRecoveryScope, window sqlc.ReleaseEventExecutionRecoveryWindowRow, opts releaseExecutionRecoveryToken, ignoreJob pgtype.UUID, limit int, now time.Time) ([]sqlc.ReleaseEventExecutionRecoveryCandidatesRow, error) {
	params := sqlc.ReleaseEventExecutionRecoveryCandidatesParams{
		AccountID: scope.account, AppID: scope.app, WindowID: window.ID, DeploymentID: window.DeploymentID, RollbackAt: window.ClosedAt,
		AfterAt: window.OpenedAt, AfterRoot: pgtype.UUID{Valid: true}, IgnoreJobID: ignoreJob,
		PageLimit: int32(limit), NowAt: pgtypeFromTime(now),
	}
	if opts.AfterAt != nil {
		params.AfterAt = pgtypeFromTime(*opts.AfterAt)
		params.AfterRoot.Bytes = *opts.AfterID
	}
	for _, id := range opts.Selected {
		params.RootIds = append(params.RootIds, pgtype.UUID{Bytes: id, Valid: true})
	}
	return sqlc.New().ReleaseEventExecutionRecoveryCandidates(ctx, tx, params)
}

func (s *PgStore) PreviewReleaseEventExecutionRecovery(ctx context.Context, account, app, deployment, after string, limit int) (api.ReleaseEventExecutionRecoveryPreview, error) {
	var out api.ReleaseEventExecutionRecoveryPreview
	scope, err := newReleaseEventRecoveryScope(account, app, deployment)
	if err != nil || limit < 0 || limit > api.EventReplayPreviewPageMax {
		return out, ErrReleaseEventRecoveryQuery
	}
	if limit == 0 {
		limit = api.EventReplayPreviewPageDefault
	}
	var cursor releaseExecutionRecoveryToken
	if after != "" {
		cursor, err = decodeReleaseExecutionRecoveryToken(after)
		if err != nil || cursor.AfterAt == nil || cursor.AfterID == nil || *cursor.AfterID == uuid.Nil || len(cursor.Selected) > 0 {
			return out, ErrReleaseEventRecoveryQuery
		}
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	window, err := loadReleaseExecutionRecoveryWindow(ctx, tx, scope, pgtype.UUID{})
	if err != nil {
		return out, err
	}
	windowID := uuid.UUID(window.ID.Bytes)
	if cursor.AfterAt != nil && (cursor.Window != windowID || cursor.AfterAt.Before(window.OpenedAt.Time) || !cursor.AfterAt.Before(window.ClosedAt.Time)) {
		return out, ErrReleaseEventRecoveryChanged
	}
	rows, err := releaseExecutionRecoveryCandidates(ctx, tx, scope, window, cursor, pgtype.UUID{}, limit+1, time.Now().UTC())
	if err != nil {
		return out, err
	}
	out = api.ReleaseEventExecutionRecoveryPreview{
		DeploymentID: deployment, RestoredDeploymentID: uuidString(window.RestoredDeploymentID),
		CutoverAt: window.OpenedAt.Time, RollbackAt: window.ClosedAt.Time, ExaminedCount: min(limit, len(rows)),
		Skipped: map[string]int{}, Executions: []api.EventRecoveryItem{},
	}
	selection := releaseExecutionRecoveryToken{Window: windowID}
	for _, row := range rows[:out.ExaminedCount] {
		if row.SkipReason != "" {
			out.Skipped[row.SkipReason]++
			continue
		}
		out.Executions = append(out.Executions, recoveryCandidateItem(executionRecoveryReleaseItem(row), int64(len(out.Executions)+1)))
		selection.Selected = append(selection.Selected, uuid.UUID(row.RootInvocationID.Bytes))
	}
	if len(rows) > limit {
		last := rows[limit-1]
		root := uuid.UUID(last.RootInvocationID.Bytes)
		out.NextCursor = (releaseExecutionRecoveryToken{Window: windowID, AfterAt: &last.AcceptedAt.Time, AfterID: &root}).encode()
	}
	if len(selection.Selected) > 0 {
		out.Selection = selection.encode()
	}
	return out, tx.Commit(ctx)
}

func executionRecoveryReleaseItem(row sqlc.ReleaseEventExecutionRecoveryCandidatesRow) sqlc.EventRecoveryCandidatesRow {
	return sqlc.EventRecoveryCandidatesRow{
		OutboxID: row.OutboxID, SubscriptionID: uuidString(row.SubscriptionID), EventSource: row.EventSource, EventID: row.EventID,
		EventType: row.EventType, FailedAt: row.FailedAt, FailureCode: row.FailureCode, Retryable: true, ExpectedProgress: row.ExpectedProgress,
	}
}

func (s *PgStore) ApplyReleaseEventExecutionRecovery(ctx context.Context, account, app, deployment, selection string) (api.EventRecoveryJob, error) {
	var out api.EventRecoveryJob
	scope, err := newReleaseEventRecoveryScope(account, app, deployment)
	if err != nil {
		return out, err
	}
	token, err := decodeReleaseExecutionRecoveryToken(selection)
	if err != nil || token.AfterAt != nil || token.AfterID != nil || len(token.Selected) == 0 || len(token.Selected) > api.EventReplayPreviewPageMax {
		return out, ErrReleaseEventRecoveryQuery
	}
	identities := make([]string, len(token.Selected))
	for i, id := range token.Selected {
		if id == uuid.Nil {
			return out, ErrReleaseEventRecoveryQuery
		}
		identities[i] = id.String()
	}
	slices.Sort(identities)
	if len(slices.Compact(identities)) != len(identities) {
		return out, ErrReleaseEventRecoveryQuery
	}
	jobID := uuid.NewSHA1(token.Window, []byte(strings.Join(identities, ",")))
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	if err := q.EventReplayBackfillLockAccountRange(ctx, tx, scope.account); err != nil {
		return out, err
	}
	existing, err := q.ReleaseEventExecutionRecoveryApproval(ctx, tx, sqlc.ReleaseEventExecutionRecoveryApprovalParams{
		ID: pgtype.UUID{Bytes: jobID, Valid: true}, AccountID: scope.account, AppID: scope.app, DeploymentID: scope.deployment,
	})
	if err == nil {
		return getEventRecovery(ctx, q, tx, account, uuidString(existing))
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if _, err := q.LockCanaryRouteGateApp(ctx, tx, app); err != nil {
		return out, mapErr(err)
	}
	window, err := loadReleaseExecutionRecoveryWindow(ctx, tx, scope, pgtype.UUID{Bytes: token.Window, Valid: true})
	if err != nil {
		return out, err
	}
	out, err = createReleaseExecutionRecovery(ctx, tx, scope, window, token, jobID, time.Now().UTC())
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func createReleaseExecutionRecovery(ctx context.Context, tx pgx.Tx, scope releaseEventRecoveryScope, window sqlc.ReleaseEventExecutionRecoveryWindowRow, token releaseExecutionRecoveryToken, jobID uuid.UUID, now time.Time) (api.EventRecoveryJob, error) {
	var out api.EventRecoveryJob
	q := sqlc.New()
	rows, err := releaseExecutionRecoveryCandidates(ctx, tx, scope, window, token, pgtype.UUID{}, len(token.Selected), now)
	if err != nil {
		return out, err
	}
	if len(rows) != len(token.Selected) || slices.ContainsFunc(rows, func(row sqlc.ReleaseEventExecutionRecoveryCandidatesRow) bool { return row.SkipReason != "" }) {
		return out, ErrReleaseEventRecoveryChanged
	}
	active, err := q.EventRecoveryActiveCount(ctx, tx, scope.account)
	if err != nil {
		return out, err
	}
	if active >= api.EventRecoveryActiveJobsMax {
		return out, ErrEventRecoveryQuota
	}
	id, err := q.CreateReleaseEventExecutionRecovery(ctx, tx, sqlc.CreateReleaseEventExecutionRecoveryParams{
		ID: pgtype.UUID{Bytes: jobID, Valid: true}, AccountID: scope.account, AppID: scope.app,
		WindowID: window.ID, Rate: api.EventRecoveryRateDefault, NowAt: pgtypeFromTime(now), ExpiresAt: pgtypeFromTime(now.Add(api.EventRecoveryJobLifetime)),
	})
	if err != nil {
		return out, err
	}
	for i, row := range rows {
		if err := q.EventRecoveryInsertItem(ctx, tx, sqlc.EventRecoveryInsertItemParams{
			JobID: id, Position: int64(i + 1), OutboxID: row.OutboxID, SubscriptionID: uuidString(row.SubscriptionID),
			EventSource: row.EventSource, EventID: row.EventID, EventType: row.EventType, FailedAt: row.FailedAt,
			FailureCode: row.FailureCode, Retryable: true, ExpectedProgress: row.ExpectedProgress,
		}); err != nil {
			return out, err
		}
	}
	if err := insertRecoveryHistory(ctx, q, tx, jobID.String(), "created", "", 0, now); err != nil {
		return out, err
	}
	return getEventRecovery(ctx, q, tx, uuidString(scope.account), jobID.String())
}

func checkReleaseExecutionRecoveryItem(ctx context.Context, tx pgx.Tx, job sqlc.EventRecoveryJob, root pgtype.UUID, now time.Time) (pgtype.UUID, string, error) {
	scope := releaseEventRecoveryScope{account: job.AccountID, app: job.AppID}
	window, err := loadReleaseExecutionRecoveryWindow(ctx, tx, scope, job.ReleaseEventWindowID)
	if errors.Is(err, ErrReleaseEventRecoveryWindow) {
		return pgtype.UUID{}, "target_unavailable", nil
	}
	if err != nil {
		return pgtype.UUID{}, "", err
	}
	selection := releaseExecutionRecoveryToken{Selected: []uuid.UUID{uuid.UUID(root.Bytes)}}
	rows, err := releaseExecutionRecoveryCandidates(ctx, tx, scope, window, selection, job.ID, 1, now)
	if err != nil {
		return pgtype.UUID{}, "", err
	}
	if len(rows) != 1 || rows[0].SkipReason != "" {
		return pgtype.UUID{}, "changed", nil
	}
	return window.RestoredWindowID, "", nil
}

func (s *PgStore) ListReleaseEventExecutionRecoveryItems(ctx context.Context, account, app, deployment, job string, after int64, limit int) (api.EventRecoveryItems, error) {
	scope, err := newReleaseEventRecoveryScope(account, app, deployment)
	if err != nil || eventRecoveryIDs(account, job) != nil || after < 0 || limit < 0 || limit > api.EventRecoveryItemsPageMax {
		return api.EventRecoveryItems{}, ErrReleaseEventRecoveryQuery
	}
	_, err = sqlc.New().ReleaseEventExecutionRecoveryApproval(ctx, s.pool, sqlc.ReleaseEventExecutionRecoveryApprovalParams{
		ID: mustPgUUID(job), AccountID: scope.account, AppID: scope.app, DeploymentID: scope.deployment,
	})
	if err != nil {
		return api.EventRecoveryItems{}, mapErr(err)
	}
	return s.ListEventRecoveryItems(ctx, account, job, after, limit)
}
