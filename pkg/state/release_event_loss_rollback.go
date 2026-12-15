package state

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const (
	CodeReleaseEventLossWatchExpired  = "event_loss_watch_expired"
	CodeReleaseEventLossIncomplete    = "event_loss_evidence_incomplete"
	CodeReleaseEventLossTaskPending   = "rollback_release_command_pending"
	CodeReleaseEventLossTargetChanged = "rollback_deployment_changed"
)

var ErrReleaseEventLossAwaitingSample = errors.New("event loss rollback is waiting for a fresh, fully checked sample")

// ReleaseEventLossRollbackRefusal describes a guard that refused automation.
type ReleaseEventLossRollbackRefusal struct{ Code string }

func (e *ReleaseEventLossRollbackRefusal) Error() string { return e.Code }

type releaseEventWatchRollbackKey struct{}

type releaseEventWatchRollback struct {
	windowID string
	trigger  string
}

// WithReleaseEventWatchRollback binds checked rollback preparation to its watch.
func WithReleaseEventWatchRollback(ctx context.Context, windowID, trigger string) context.Context {
	return context.WithValue(ctx, releaseEventWatchRollbackKey{}, releaseEventWatchRollback{windowID: windowID, trigger: trigger})
}

type ReleaseEventWatchRollbackCandidate struct {
	WindowID, AccountID, AppID, DeploymentID, PredecessorID, Trigger string
	Expired                                                          bool
}

type ReleaseEventWatchRollbackStore interface {
	DueReleaseEventWatchRollbacks(context.Context, int) ([]ReleaseEventWatchRollbackCandidate, error)
	BlockReleaseEventWatchRollback(context.Context, ReleaseEventWatchRollbackCandidate, string) error
}

func (s *PgStore) DueReleaseEventWatchRollbacks(ctx context.Context, limit int) ([]ReleaseEventWatchRollbackCandidate, error) {
	rows, err := sqlc.New().DueReleaseEventWatchRollbacks(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, err
	}
	out := make([]ReleaseEventWatchRollbackCandidate, 0, len(rows))
	for _, row := range rows {
		out = append(out, ReleaseEventWatchRollbackCandidate{
			WindowID: pgUUIDString(row.WindowID), AccountID: pgUUIDString(row.AccountID), AppID: pgUUIDString(row.AppID),
			DeploymentID: pgUUIDString(row.DeploymentID), PredecessorID: pgUUIDString(row.PreviousDeploymentID),
			Trigger: row.Trigger, Expired: row.Expired,
		})
	}
	return out, nil
}

func (s *PgStore) BlockReleaseEventWatchRollback(ctx context.Context, row ReleaseEventWatchRollbackCandidate, code string) error {
	if _, err := uuid.Parse(row.WindowID); err != nil || code == "" || len(code) > 128 {
		return ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q, id := sqlc.New(), mustPgUUID(row.WindowID)
	// Serialize against a checked rollback from either watch before deciding
	// whether this refusal still describes the window's outcome.
	if _, err := q.LockSnapshotPublicationApp(ctx, tx, sqlc.LockSnapshotPublicationAppParams{
		AppID: mustPgUUID(row.AppID), AccountID: mustPgUUID(row.AccountID),
	}); errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	switch row.Trigger {
	case api.ReleaseEventLossRollbackTrigger:
		err = q.BlockReleaseEventLossRollback(ctx, tx, sqlc.BlockReleaseEventLossRollbackParams{WindowID: id, Code: code})
	case api.ReleaseEventExecutionRollbackTrigger:
		err = q.BlockReleaseEventExecutionRollback(ctx, tx, sqlc.BlockReleaseEventExecutionRollbackParams{WindowID: id, Code: code})
	default:
		return ErrInvalidArgument
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PgStore) createReleaseEventWatchRollbackTx(ctx context.Context, tx pgx.Tx, acct, app, target, current, reason string, watch releaseEventWatchRollback) (api.RollbackOperation, error) {
	if _, err := uuid.Parse(watch.windowID); err != nil {
		return api.RollbackOperation{}, ErrInvalidArgument
	}
	if _, err := sqlc.New().LockCheckedRollbackApp(ctx, tx, sqlc.LockCheckedRollbackAppParams{AppID: mustPgUUID(app), AccountID: mustPgUUID(acct)}); err != nil {
		return api.RollbackOperation{}, mapErr(err)
	}
	switch watch.trigger {
	case api.ReleaseEventLossRollbackTrigger:
		return s.createReleaseEventLossRollbackTx(ctx, tx, acct, app, target, current, reason, watch.windowID)
	case api.ReleaseEventExecutionRollbackTrigger:
		return s.createReleaseEventExecutionRollbackTx(ctx, tx, acct, app, target, current, reason, watch.windowID)
	default:
		return api.RollbackOperation{}, ErrInvalidArgument
	}
}

func (s *PgStore) createReleaseEventLossRollbackTx(ctx context.Context, tx pgx.Tx, acct, app, target, current, reason, windowID string) (api.RollbackOperation, error) {
	q, window := sqlc.New(), mustPgUUID(windowID)
	row, err := q.LockReleaseEventLossRollback(ctx, tx, sqlc.LockReleaseEventLossRollbackParams{WindowID: window, AppID: mustPgUUID(app)})
	if err != nil {
		return api.RollbackOperation{}, mapErr(err)
	}
	if pgUUIDString(row.PreviousDeploymentID) != target || pgUUIDString(row.DeploymentID) != current {
		return api.RollbackOperation{}, ErrCheckedRollbackChanged
	}
	if !row.RollbackDueAt.Valid || row.RollbackBlockedCode != "" {
		return api.RollbackOperation{}, ErrCheckedRollbackChanged
	}
	op, err := existingReleaseEventWatchRollback(ctx, tx, acct, app, target, current, windowID)
	if err != nil {
		return op, err
	}
	if op.ID == "" {
		if err := checkReleaseEventLossRollbackEvidence(ctx, tx, row); err != nil {
			return api.RollbackOperation{}, err
		}
		op, err = s.prepareReleaseEventWatchRollbackTx(ctx, tx, acct, app, target, current, reason, windowID, api.ReleaseEventLossRollbackTrigger)
		if err != nil {
			return op, err
		}
	}
	return op, q.AttachReleaseEventLossRollback(ctx, tx, window)
}

// Both event watches use the release window ID. The caller holds the app lock,
// so it can reuse a checked operation without racing another watch's creation.
func existingReleaseEventWatchRollback(ctx context.Context, tx pgx.Tx, acct, app, target, current, windowID string) (api.RollbackOperation, error) {
	raw, err := sqlc.New().ReadCheckedRollback(ctx, tx, sqlc.ReadCheckedRollbackParams{
		ID: mustPgUUID(windowID), AppID: mustPgUUID(app), AccountID: mustPgUUID(acct),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return api.RollbackOperation{}, nil
	}
	op, err := decodeCheckedRollback(raw, err)
	if err != nil {
		return op, err
	}
	if op.TargetDeploymentID != target || op.CurrentDeploymentID != current ||
		(op.Trigger != api.ReleaseEventLossRollbackTrigger && op.Trigger != api.ReleaseEventExecutionRollbackTrigger) {
		return api.RollbackOperation{}, ErrCheckedRollbackChanged
	}
	return op, nil
}

func (s *PgStore) prepareReleaseEventWatchRollbackTx(ctx context.Context, tx pgx.Tx, acct, app, target, current, reason, windowID, trigger string) (api.RollbackOperation, error) {
	scope, err := checkReleaseEventLossRollbackTarget(ctx, tx, app, windowID, target, current)
	if err != nil {
		return api.RollbackOperation{}, err
	}
	managed, err := environmentGitOpsManagedForScopeTx(ctx, tx, app, scope)
	if err != nil {
		return api.RollbackOperation{}, err
	}
	if managed {
		return api.RollbackOperation{}, &ReleaseEventLossRollbackRefusal{Code: "rollback_environment_managed"}
	}
	op, err := s.createCheckedRollbackTx(ctx, tx, acct, app, target, current, reason, windowID)
	if err != nil {
		return op, err
	}
	op.Trigger = trigger
	return op, saveCheckedRollback(ctx, tx, op)
}

func checkReleaseEventLossRollbackEvidence(ctx context.Context, tx pgx.Tx, row sqlc.LockReleaseEventLossRollbackRow) error {
	clock, err := sqlc.New().RouteHealthClock(ctx, tx)
	if err != nil {
		return err
	}
	if row.FinishedAt.Valid || !clock.Time.Before(row.DeadlineAt.Time) {
		return &ReleaseEventLossRollbackRefusal{Code: CodeReleaseEventLossWatchExpired}
	}
	report, err := readReleaseEventLossReport(row.Progress, row.DeploymentID, row.PreviousDeploymentID, pgtype.Timestamptz{}, row.DeadlineAt, 0, 0)
	if err != nil {
		return err
	}
	freshness := 2 * api.PostReleaseWatchCheckIntervalSeconds * time.Second
	if !canScheduleReleaseEventLossRollback(report, row.CursorAt, row.CursorID) ||
		clock.Time.Sub(*report.ObservedAt) > freshness {
		return ErrReleaseEventLossAwaitingSample
	}
	return nil
}

func canScheduleReleaseEventLossRollback(report *api.ReleaseEventLossWatch, cursorAt pgtype.Timestamptz, cursorID int64) bool {
	return report.Status == api.ReleaseEventLossWatchExceeded && !report.Incomplete &&
		report.FinishedAt == nil && report.ObservedAt != nil && report.ObservedAt.Before(report.DeadlineAt) &&
		cursorID == 0 && cursorAt.Valid && cursorAt.Time.Equal(*report.ObservedAt)
}

// The app row is locked before these checks. A newly admitted release task
// takes a key-share lock on the same app through its foreign key. Existing
// queued, restoring and running commands also block so their eventual start
// cannot race the check for already-crossed commands.
func checkReleaseEventLossRollbackTarget(ctx context.Context, tx pgx.Tx, app, windowID, target, current string) (string, error) {
	q := sqlc.New()
	row, err := q.ReleaseEventLossRollbackServing(ctx, tx, sqlc.ReleaseEventLossRollbackServingParams{
		WindowID: mustPgUUID(windowID), CurrentID: mustPgUUID(current), TargetID: mustPgUUID(target),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrCheckedRollbackChanged
	}
	if err != nil {
		return "", err
	}
	if !row.Serving {
		return "", ErrCheckedRollbackChanged
	}
	d, err := rollbackFacts(ctx, tx, app, target)
	if err != nil {
		return "", err
	}
	scope := normalizedDeploymentScope(d.Scope)
	if scope != normalizedDeploymentScope(row.Scope) || !IsProductionScope(scope) || d.EnvironmentWorkloadHeld() || d.EnvironmentWorkloadManaged() {
		return "", ErrCheckedRollbackChanged
	}
	return scope, checkReleaseEventLossRollbackCommands(ctx, q, tx, app, target, scope)
}

func checkReleaseEventLossRollbackCommands(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, app, target, scope string) error {
	undone, err := q.ListReleasesUndoneByDatabaseSwitches(ctx, tx, sqlc.ListReleasesUndoneByDatabaseSwitchesParams{AppID: mustPgUUID(app), Scope: scope})
	if err != nil {
		return err
	}
	if slices.Contains(undone, target) {
		return &ReleaseEventLossRollbackRefusal{Code: api.CodeRollbackTargetDatabaseRestored}
	}
	runs, err := q.ReleaseRunsCrossedBy(ctx, tx, sqlc.ReleaseRunsCrossedByParams{AppID: app, TargetID: target})
	if err != nil {
		return err
	}
	for _, run := range runs {
		if !slices.Contains(undone, run.DeploymentID) {
			return &ReleaseEventLossRollbackRefusal{Code: api.CodeRollbackCrossesRelease}
		}
	}
	pending, err := q.HasPendingReleaseCommandForEventLossRollback(ctx, tx, sqlc.HasPendingReleaseCommandForEventLossRollbackParams{AppID: mustPgUUID(app), Scope: scope})
	if err != nil {
		return fmt.Errorf("check pending release command: %w", err)
	}
	if pending {
		return &ReleaseEventLossRollbackRefusal{Code: CodeReleaseEventLossTaskPending}
	}
	return nil
}

func nextReleaseEventLossRollback(watch sqlc.LockReleaseEventLossWatchRow, boundary sqlc.ReleaseEventLossWatchBoundaryRow, report *api.ReleaseEventLossWatch) (due, blockedAt pgtype.Timestamptz, code string) {
	if !watch.RollbackEnabled || watch.RollbackOperationID.Valid || watch.RollbackBlockedAt.Valid ||
		report.Status != api.ReleaseEventLossWatchExceeded {
		return
	}
	switch {
	case boundary.ClosedAt.Valid || !boundary.Serving.Bool:
		code = CodeReleaseEventLossTargetChanged
	case report.Incomplete:
		code = CodeReleaseEventLossIncomplete
	case report.FinishedAt != nil:
		code = CodeReleaseEventLossWatchExpired
	case canScheduleReleaseEventLossRollback(report, watch.CursorAt, watch.CursorID):
		due = pgtypeFromTime(*report.ObservedAt)
	}
	if code != "" {
		blockedAt = pgtypeFromTime(*report.ObservedAt)
	}
	return
}

func projectReleaseEventLossRollback(report *api.ReleaseEventLossWatch, row sqlc.ReadReleaseEventLossWatchRow) error {
	if !row.RollbackEnabled {
		return nil
	}
	report.OnBreach = api.ReleaseEventLossOnBreachRollback
	var err error
	report.Rollback, err = projectReleaseEventWatchRollback(report.PredecessorID, row.RollbackReceipt, row.RollbackOperationID,
		row.RollbackDueAt, row.RollbackBlockedAt, row.RollbackBlockedCode)
	return err
}

func projectReleaseEventWatchRollback(target string, receipt []byte, operation pgtype.UUID, due, blockedAt pgtype.Timestamptz, blockedCode string) (*api.ReleaseEventLossRollback, error) {
	rollback := &api.ReleaseEventLossRollback{TargetID: target}
	switch {
	case receipt != nil:
		op, err := decodeCheckedRollback(receipt, nil)
		if err != nil {
			return nil, err
		}
		projectReleaseEventLossOperation(rollback, op)
	case operation.Valid:
		rollback.Status, rollback.Code = api.ReleaseEventLossRollbackFailed, "rollback_operation_unavailable"
		rollback.OperationID = pgUUIDString(operation)
	case blockedAt.Valid:
		rollback.Status, rollback.Code = api.ReleaseEventLossRollbackBlocked, blockedCode
		blocked := blockedAt.Time.UTC()
		rollback.ResolvedAt = &blocked
	case due.Valid:
		rollback.Status = api.ReleaseEventLossRollbackPending
	default:
		return nil, nil
	}
	return rollback, nil
}

func projectReleaseEventLossOperation(r *api.ReleaseEventLossRollback, op api.RollbackOperation) {
	r.OperationID, r.RequestedAt, r.Code, r.Trigger = op.ID, &op.CreatedAt, op.Code, op.Trigger
	switch op.Status {
	case "complete":
		r.Status, r.ResolvedAt = api.ReleaseEventLossRollbackVerified, op.CompletedAt
	case "blocked":
		r.Status, r.ResolvedAt = api.ReleaseEventLossRollbackBlocked, &op.UpdatedAt
	case "failed":
		r.Status, r.ResolvedAt = api.ReleaseEventLossRollbackFailed, &op.UpdatedAt
		switch op.Code {
		case CodeReleaseEventLossTargetChanged, CodeReleaseEventLossTaskPending, api.CodeRollbackCrossesRelease, api.CodeRollbackTargetDatabaseRestored,
			CodeReleaseEventExecutionWatchExpired, CodeReleaseEventExecutionEvidenceIncomplete:
			r.Status = api.ReleaseEventLossRollbackBlocked
		}
	default:
		r.Status = api.ReleaseEventLossRollbackRequested
	}
}
