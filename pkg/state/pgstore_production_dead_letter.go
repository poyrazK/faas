package state

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func productionDeadLetterLimit(limit int) int64 {
	if limit <= 0 {
		limit = deadLetterEventsDefaultLimit
	}
	if limit > deadLetterEventsMaxLimit {
		limit = deadLetterEventsMaxLimit
	}
	return int64(limit)
}

// At least one owner is mandatory. Empty app is reserved for account-wide calls.
func productionDeadLetterScope(accountID, appID, eventID string) (sqlc.ReadProductionDeadLetterEventParams, error) {
	var args sqlc.ReadProductionDeadLetterEventParams
	if accountID == "" && appID == "" {
		return args, ErrInvalidArgument
	}
	for _, field := range []struct {
		value  string
		target *pgtype.UUID
	}{{accountID, &args.AccountID}, {appID, &args.AppID}, {eventID, &args.EventID}} {
		if field.value == "" {
			continue
		}
		id, err := productionWorkUUID(field.value)
		if err != nil {
			return args, err
		}
		*field.target = id
	}
	return args, nil
}

func deadLetterEventFromSQLC(row sqlc.DeadLetterEvent) DeadLetterEvent {
	id := func(v pgtype.UUID) string {
		if !v.Valid {
			return ""
		}
		return uuid.UUID(v.Bytes).String()
	}
	ev := DeadLetterEvent{ID: id(row.ID), AccountID: id(row.AccountID), AppID: id(row.AppID), Source: row.Source,
		SourceID: id(row.SourceID), Origin: row.Origin, TriggerID: id(row.TriggerID), Payload: row.EventPayload,
		Headers: row.Headers, ErrorKind: row.ErrorKind, ErrorDetail: row.ErrorDetail, RetryCount: int(row.RetryCount),
		FirstFailedAt: row.FirstFailedAt.Time, LastFailedAt: row.LastFailedAt.Time, CreatedAt: row.CreatedAt.Time}
	if row.ReplayedAt.Valid {
		t := row.ReplayedAt.Time
		ev.ReplayedAt = &t
	}
	return ev
}

func deadLetterEventsFromSQLC(rows []sqlc.DeadLetterEvent) []DeadLetterEvent {
	out := make([]DeadLetterEvent, 0, len(rows))
	for _, row := range rows {
		out = append(out, deadLetterEventFromSQLC(row))
	}
	return out
}

func (s *PgStore) productionDeadLetterPage(ctx context.Context, accountID, appID string, limit int, before string) ([]DeadLetterEvent, error) {
	args, err := productionDeadLetterScope(accountID, appID, before)
	if err != nil {
		return nil, err
	}
	rows, err := sqlc.New().ListProductionDeadLetterEvents(ctx, s.pool, sqlc.ListProductionDeadLetterEventsParams{
		AccountID: args.AccountID, AppID: args.AppID, CursorID: args.EventID, PageLimit: productionDeadLetterLimit(limit)})
	return deadLetterEventsFromSQLC(rows), err
}

func (s *PgStore) productionDeadLetterRead(ctx context.Context, accountID, appID, eventID string) (DeadLetterEvent, error) {
	args, err := productionDeadLetterScope(accountID, appID, eventID)
	if err != nil {
		return DeadLetterEvent{}, err
	}
	row, err := sqlc.New().ReadProductionDeadLetterEvent(ctx, s.pool, args)
	return deadLetterEventFromSQLC(row), mapErr(err)
}

func (s *PgStore) productionDeadLetterReplay(ctx context.Context, accountID, appID, eventID string, target *DeadLetterInvocationReplayTarget) (DeadLetterEvent, error) {
	args, err := productionDeadLetterScope(accountID, appID, eventID)
	if err != nil {
		return DeadLetterEvent{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return DeadLetterEvent{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := prepareDeadLetterReplayTx(ctx, tx, accountID, appID, eventID, 1); err != nil {
		return DeadLetterEvent{}, err
	}
	row, err := sqlc.New().LockProductionDeadLetterEvent(ctx, tx, sqlc.LockProductionDeadLetterEventParams(args))
	if err != nil {
		return DeadLetterEvent{}, mapErr(err)
	}
	ev := deadLetterEventFromSQLC(row)
	var generation pgtype.Int8
	if target != nil {
		if ev.Source != "invocation" || ev.SourceID != target.InvocationID {
			return DeadLetterEvent{}, ErrConflict
		}
		generation = pgtype.Int8{Int64: target.ReplayGeneration, Valid: true}
	}
	now, err := replayDeadLetterEventTx(ctx, tx, accountID, ev.AppID, ev, generation)
	if err != nil {
		return DeadLetterEvent{}, err
	}
	ev.ReplayedAt = &now
	if err := tx.Commit(ctx); err != nil {
		return DeadLetterEvent{}, err
	}
	return ev, nil
}

func (s *PgStore) productionDeadLetterReplayMany(ctx context.Context, accountID, appID string, limit int) (int, error) {
	args, err := productionDeadLetterScope(accountID, appID, "")
	if err != nil {
		return 0, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ids, err := prepareDeadLetterReplayTx(ctx, tx, accountID, appID, "", int(productionDeadLetterLimit(limit)))
	if err != nil {
		return 0, err
	}
	rows, err := sqlc.New().LockProductionDeadLetterEvents(ctx, tx, sqlc.LockProductionDeadLetterEventsParams{
		AccountID: args.AccountID, AppID: args.AppID, OpenOnly: true, PageLimit: productionDeadLetterLimit(limit), EventIds: ids})
	if err != nil {
		return 0, err
	}
	replayed := 0
	var capped error
	for _, row := range rows {
		ev := deadLetterEventFromSQLC(row)
		// Each event replays under its own savepoint (ADR-20261113180000,
		// R8-3): a skipped event whose refusal came from a failed statement
		// (a guard's exception) aborted the shared transaction, so every
		// later event failed and the whole replay rolled back.
		savepoint, err := tx.Begin(ctx)
		if err != nil {
			return 0, err
		}
		if _, err := replayDeadLetterEventTx(ctx, savepoint, accountID, ev.AppID, ev, pgtype.Int8{}); err != nil {
			if rollbackErr := savepoint.Rollback(ctx); rollbackErr != nil {
				return 0, rollbackErr
			}
			if errors.Is(err, ErrNotFound) || errors.Is(err, ErrKeyedReplayExpired) || errors.Is(err, ErrDeadLetterNotReplayable) || errors.Is(err, ErrConflict) {
				continue
			}
			// A queue message its app or account has no room for stays
			// in the dead letter (ADR-20261101093812).
			if IsQueueCapError(err) {
				if capped == nil {
					capped = err
				}
				continue
			}
			return 0, err
		}
		if err := savepoint.Commit(ctx); err != nil {
			return 0, err
		}
		replayed++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return replayedOrQueueCap(replayed, capped)
}

// replayedOrQueueCap reports a replay of many dead letters. When queue caps
// refused every message it tried, it returns the first refusal, so the caller
// learns why nothing replayed.
func replayedOrQueueCap(replayed int, capped error) (int, error) {
	if replayed == 0 && capped != nil {
		return 0, capped
	}
	return replayed, nil
}

func (s *PgStore) productionDeadLetterDelete(ctx context.Context, accountID, appID, eventID string) error {
	args, err := productionDeadLetterScope(accountID, appID, eventID)
	if err != nil {
		return err
	}
	n, err := sqlc.New().DeleteProductionDeadLetterEvent(ctx, s.pool, sqlc.DeleteProductionDeadLetterEventParams(args))
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) productionDeadLetterDeleteMany(ctx context.Context, accountID, appID string, limit int) (int, error) {
	args, err := productionDeadLetterScope(accountID, appID, "")
	if err != nil {
		return 0, err
	}
	n, err := sqlc.New().DeleteProductionDeadLetterEvents(ctx, s.pool, sqlc.DeleteProductionDeadLetterEventsParams{
		AccountID: args.AccountID, AppID: args.AppID, PageLimit: productionDeadLetterLimit(limit)})
	return int(n), err
}
