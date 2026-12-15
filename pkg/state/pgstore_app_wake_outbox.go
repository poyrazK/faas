package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const appWakeTransitionBatchMax = 32

func (s *PgStore) BeginAppWakeTransition(ctx context.Context, appID string) (AppWakeTransition, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AppWakeTransition{}, false, fmt.Errorf("state: begin app wake transition: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var status AppStatus
	var currentTransition string
	err = tx.QueryRow(ctx, `
		select status, coalesce(wake_transition_id::text, '')
		  from apps
		 where id = $1::uuid
		 for update
	`, appID).Scan(&status, &currentTransition)
	if errors.Is(err, pgx.ErrNoRows) {
		return AppWakeTransition{}, false, ErrNotFound
	}
	if err != nil {
		return AppWakeTransition{}, false, fmt.Errorf("state: read app wake transition: %w", err)
	}
	if status == AppActive && currentTransition != "" {
		var pending bool
		if err := tx.QueryRow(ctx, `
			select exists (
				select 1 from app_wake_transitions
				 where id = $1::uuid and completed_at is null and superseded_at is null
			)
		`, currentTransition).Scan(&pending); err != nil {
			return AppWakeTransition{}, false, fmt.Errorf("state: read current app wake transition: %w", err)
		}
		if pending {
			return AppWakeTransition{ID: currentTransition, AppID: appID}, false, nil
		}
	}
	if status != AppEvictedCold {
		return AppWakeTransition{}, false, nil
	}

	id := uuid.NewString()
	if err := writeAppWakeTransition(ctx, tx, appID, id); err != nil {
		return AppWakeTransition{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AppWakeTransition{}, false, fmt.Errorf("state: commit app wake transition: %w", err)
	}
	return AppWakeTransition{ID: id, AppID: appID}, true, nil
}

// The caller holds the app lock. Send all three writes together and read
// their results in order before allowing the transaction to commit.
func writeAppWakeTransition(ctx context.Context, tx pgx.Tx, appID, id string) error {
	var batch pgx.Batch
	writes := [...]struct {
		operation string
		query     *pgx.QueuedQuery
	}{
		{"supersede app park transition for wake", batch.Queue(`
			update app_park_transitions
			   set superseded_at = now()
			 where id = (select park_transition_id from apps where id = $1::uuid)
			   and completed_at is null and superseded_at is null
		`, appID)},
		{"record app wake transition", batch.Queue(`
			insert into app_wake_transitions (id, app_id) values ($1::uuid, $2::uuid)
		`, id, appID)},
		{"activate app for wake transition", batch.Queue(`
			update apps
			   set status = $2, park_transition_id = null, wake_transition_id = $3::uuid
			 where id = $1::uuid
		`, appID, string(AppActive), id)},
	}

	results := tx.SendBatch(ctx, &batch)
	for _, write := range writes {
		if _, err := results.Exec(); err != nil {
			_ = results.Close()
			// A prepare or encoding failure for any statement can surface
			// on the first Exec. Match its SQL without logging it.
			var prep pgx.ErrPreprocessingBatch
			if errors.As(err, &prep) {
				for _, candidate := range writes {
					if candidate.query.SQL == prep.SQL() {
						return fmt.Errorf("state: %s: %w", candidate.operation, err)
					}
				}
				return fmt.Errorf("state: prepare app wake transition: %w", err)
			}
			return fmt.Errorf("state: %s: %w", write.operation, err)
		}
	}
	if err := results.Close(); err != nil {
		return fmt.Errorf("state: close app wake transition batch: %w", err)
	}
	return nil
}

// AbortAppWakeTransition rolls a failed initial wake back to evicted_cold only
// while its transition still owns the app. A newer park already supersedes it.
func (s *PgStore) AbortAppWakeTransition(ctx context.Context, transitionID string) (bool, error) {
	if transitionID == "" {
		return false, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("state: begin app wake abort: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var appID, currentTransition string
	var status AppStatus
	err = tx.QueryRow(ctx, `
		select id::text, status, coalesce(wake_transition_id::text, '')
		  from apps
		 where id = (select app_id from app_wake_transitions where id = $1::uuid)
		 for update
	`, transitionID).Scan(&appID, &status, &currentTransition)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("state: read app for wake abort: %w", err)
	}
	var pendingTransition string
	err = tx.QueryRow(ctx, `
		select id::text from app_wake_transitions
		 where id = $1::uuid and completed_at is null and superseded_at is null
	 for update
	`, transitionID).Scan(&pendingTransition)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := tx.Commit(ctx); err != nil {
			return false, fmt.Errorf("state: commit completed app wake abort: %w", err)
		}
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("state: lock app wake for abort: %w", err)
	}
	if currentTransition != transitionID || status != AppActive {
		if _, err := tx.Exec(ctx, `
			update app_wake_transitions set superseded_at = now() where id = $1::uuid
		`, transitionID); err != nil {
			return false, fmt.Errorf("state: supersede stale app wake transition: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return false, fmt.Errorf("state: commit stale app wake abort: %w", err)
		}
		return false, nil
	}
	if _, err := tx.Exec(ctx, `
		update app_wake_transitions set superseded_at = now() where id = $1::uuid
	`, transitionID); err != nil {
		return false, fmt.Errorf("state: supersede failed app wake: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		update apps set status = $2, wake_transition_id = null
		 where id = $1::uuid and status = $3 and wake_transition_id = $4::uuid
	`, appID, string(AppEvictedCold), string(AppActive), transitionID); err != nil {
		return false, fmt.Errorf("state: restore app after failed wake: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("state: commit failed app wake: %w", err)
	}
	return true, nil
}

func (s *PgStore) CompleteReadyAppWakeTransition(ctx context.Context, transitionID, instanceID, wakeID string) (bool, error) {
	result, err := s.CompleteReadyAppWakeTransitionWithResult(ctx, transitionID, instanceID, wakeID)
	return result.Completed, err
}

func (s *PgStore) CompleteReadyAppWakeTransitionWithResult(ctx context.Context, transitionID, instanceID, wakeID string) (AppWakeCompletion, error) {
	if transitionID == "" || instanceID == "" || wakeID == "" {
		return AppWakeCompletion{}, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AppWakeCompletion{}, fmt.Errorf("state: begin ready app wake completion: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	completed, err := completeReadyAppWakeTransitionTx(ctx, tx, transitionID, instanceID, wakeID)
	if err != nil {
		return AppWakeCompletion{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AppWakeCompletion{}, fmt.Errorf("state: commit ready app wake completion: %w", err)
	}
	return completed, nil
}

func (s *PgStore) DrainReadyAppWakeTransitions(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		return 0, nil
	}
	limit = min(limit, appWakeTransitionBatchMax)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("state: begin ready app wake reconciliation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		update app_wake_transitions t
		   set superseded_at = now()
		 where t.id in (
		       select stale.id
		         from app_wake_transitions stale
		         left join apps a on a.id = stale.app_id
		         left join accounts ac on ac.id = a.account_id
		        where stale.completed_at is null and stale.superseded_at is null
		          and (a.id is null or a.status <> $1 or a.wake_transition_id is distinct from stale.id
		               or ac.status not in ('active', 'past_due') or ac.abuse_hold_at is not null)
	        order by stale.requested_at, stale.id
	        for update of stale skip locked
	        limit $2
	         )
	`, string(AppActive), limit); err != nil {
		return 0, fmt.Errorf("state: supersede stale app wake transitions: %w", err)
	}
	rows, err := tx.Query(ctx, `
		select t.id::text, i.id::text, i.wake_id::text
		  from app_wake_transitions t
		  join apps a on a.id = t.app_id
		  join accounts ac on ac.id = a.account_id and ac.status in ('active', 'past_due') and ac.abuse_hold_at is null
		  join lateral (
		       select ready.id, ready.wake_id
		         from instances ready
		        where ready.app_id = a.id and ready.state = 'running'
		        order by ready.started_at, ready.id
		        limit 1
		  ) i on true
		 where t.completed_at is null and t.superseded_at is null
		   and a.status = $1 and a.wake_transition_id = t.id
		order by t.requested_at, t.id
		for update of a skip locked
		limit $2
	`, string(AppActive), limit)
	if err != nil {
		return 0, fmt.Errorf("state: claim ready app wake transitions: %w", err)
	}
	type readyWake struct{ transitionID, instanceID, wakeID string }
	var ready []readyWake
	for rows.Next() {
		var row readyWake
		if err := rows.Scan(&row.transitionID, &row.instanceID, &row.wakeID); err != nil {
			rows.Close()
			return 0, fmt.Errorf("state: scan ready app wake transition: %w", err)
		}
		ready = append(ready, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("state: read ready app wake transitions: %w", err)
	}
	rows.Close()
	completed := 0
	for _, row := range ready {
		result, err := completeReadyAppWakeTransitionTx(ctx, tx, row.transitionID, row.instanceID, row.wakeID)
		if err != nil {
			return 0, err
		}
		if result.Completed {
			completed++
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("state: commit ready app wake reconciliation: %w", err)
	}
	return completed, nil
}

func completeReadyAppWakeTransitionTx(ctx context.Context, tx pgx.Tx, transitionID, instanceID, wakeID string) (AppWakeCompletion, error) {
	var appID, accountID, slug string
	err := tx.QueryRow(ctx, `
		select a.id::text, a.account_id::text, a.slug
		  from apps a
		  join accounts ac on ac.id = a.account_id and ac.status in ('active', 'past_due') and ac.abuse_hold_at is null
		  join app_wake_transitions t on t.app_id = a.id
		 where t.id = $1::uuid and t.completed_at is null and t.superseded_at is null
		   and a.status = $2 and a.wake_transition_id = t.id
		 for update of a
	`, transitionID, string(AppActive)).Scan(&appID, &accountID, &slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return AppWakeCompletion{}, nil
	}
	if err != nil {
		return AppWakeCompletion{}, fmt.Errorf("state: lock app for ready wake transition: %w", err)
	}
	var lockedTransition pgtype.UUID
	err = tx.QueryRow(ctx, `
		select id from app_wake_transitions
		 where id = $1::uuid and completed_at is null and superseded_at is null
		 for update
	`, transitionID).Scan(&lockedTransition)
	if errors.Is(err, pgx.ErrNoRows) {
		return AppWakeCompletion{}, nil
	}
	if err != nil {
		return AppWakeCompletion{}, fmt.Errorf("state: lock ready app wake transition: %w", err)
	}
	var readyInstance, readyWake pgtype.UUID
	err = tx.QueryRow(ctx, `
		select id, wake_id from instances
		 where id = $1::uuid and app_id = $2::uuid and wake_id = $3::uuid and state = 'running'
		 for update
	`, instanceID, appID, wakeID).Scan(&readyInstance, &readyWake)
	if errors.Is(err, pgx.ErrNoRows) {
		return AppWakeCompletion{}, nil
	}
	if err != nil {
		return AppWakeCompletion{}, fmt.Errorf("state: lock ready app instance: %w", err)
	}
	now := time.Now().UTC()
	payload, err := appWokenWebhookPayload(App{ID: appID, AccountID: accountID, Slug: slug}, instanceID, wakeID, now)
	if err != nil {
		return AppWakeCompletion{}, fmt.Errorf("state: encode app woken webhook payload: %w", err)
	}
	result, err := sqlc.New().CompleteAppWakeAndQueueWebhook(ctx, tx, sqlc.CompleteAppWakeAndQueueWebhookParams{
		TransitionID: lockedTransition, InstanceID: readyInstance, WakeID: readyWake,
		CompletedAt: pgTimestamptzUTC(now), AccountID: mustPgUUID(accountID), Payload: payload,
	})
	if err != nil {
		return AppWakeCompletion{}, fmt.Errorf("state: complete app wake transition and queue webhook: %w", err)
	}
	return AppWakeCompletion{Completed: result.Completed, WebhookQueued: result.WebhookQueued}, nil
}
