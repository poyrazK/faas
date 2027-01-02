package agents

// Batches and schedules of one-call browser runs (ADR-20261226110000) and
// desktop runs (ADR-20261215080439 amendment 10), told apart by their kind.
// apid records them and starts their runs; a started item points at its run.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrBrowserRunItemGone is an item that was started or cancelled while its
// run was being created; nothing was created.
var ErrBrowserRunItemGone = errors.New("agents: the batch item no longer waits for a run")

// BrowserRunItemStarted is the state of an item whose run's record is gone.
const BrowserRunItemStarted = "started"

// Kinds of run a batch or schedule starts.
const (
	RunKindBrowser = "browser"
	RunKindDesktop = "desktop"
)

// ErrRunScheduleKind is a schedule's name that one of the other kind has.
var ErrRunScheduleKind = errors.New("agents: a schedule of another kind of run has this name")

// Limits a LimitError of this file names.
const (
	LimitBrowserRunSchedules    = "SandboxBrowserRunSchedulesMax"
	LimitBrowserRunItemsWaiting = "SandboxBrowserRunItemsWaitingMax"
)

// BrowserRunKey is the API key whose budget and caps runs count against,
// zero for a sign-in.
type BrowserRunKey struct{ AccountID, ID string }

// BrowserRunItem names the batch item a session and run are created for.
type BrowserRunItem struct {
	BatchID string
	N       int
}

// BrowserRunSchedule is a saved schedule. Request is the body of its kind's
// one-call run. NextAt is nil while it is paused.
type BrowserRunSchedule struct {
	AccountID, Name string
	Kind            string
	Cron, Timezone  string
	Paused          bool
	Request         json.RawMessage
	Key             BrowserRunKey
	NextAt          *time.Time
	LastError       string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// SaveBrowserRunSchedule saves over the schedule of that name, or adds one
// while the account has fewer than maxSchedules.
func (s *Store) SaveBrowserRunSchedule(ctx context.Context, sc BrowserRunSchedule, maxSchedules int) (BrowserRunSchedule, error) {
	next := pgtype.Timestamptz{}
	if !sc.Paused && sc.NextAt != nil {
		next = pgTime(*sc.NextAt)
	}
	var out BrowserRunSchedule
	err := s.locked(ctx, sc.AccountID, func(tx pgx.Tx) error {
		saved, err := s.q.UpsertBrowserRunSchedule(ctx, tx, sqlc.UpsertBrowserRunScheduleParams{AccountID: sc.AccountID, Name: sc.Name, Kind: sc.Kind,
			Cron: sc.Cron, Timezone: sc.Timezone, Paused: sc.Paused, Request: sc.Request, KeyAccountID: sc.Key.AccountID, KeyID: sc.Key.ID, NextAt: next})
		if err != nil {
			return fmt.Errorf("save browser run schedule: %w", err)
		}
		if saved == 0 {
			return ErrRunScheduleKind
		}
		n, err := s.q.CountBrowserRunSchedules(ctx, tx, sc.AccountID)
		if err != nil {
			return fmt.Errorf("count browser run schedules: %w", err)
		}
		// Saving over one while past the cap, after a downgrade, is refused
		// too: a customer deletes down to the plan first.
		if int(n) > maxSchedules {
			return &LimitError{Limit: LimitBrowserRunSchedules, Max: maxSchedules, Observed: int(n)}
		}
		list, err := s.browserRunSchedules(ctx, tx, sc.AccountID, sc.Kind, sc.Name, 1)
		if err == nil && len(list) == 1 {
			out = list[0]
		}
		return err
	})
	return out, err
}

// BrowserRunSchedules is the account's schedules of a kind by name; with a name, that
// one, or ErrNotFound.
func (s *Store) BrowserRunSchedules(ctx context.Context, accountID, kind, name string, limit int) ([]BrowserRunSchedule, error) {
	list, err := s.browserRunSchedules(ctx, s.pool, accountID, kind, name, limit)
	if err == nil && name != "" && len(list) == 0 {
		return nil, ErrNotFound
	}
	return list, err
}

func (s *Store) browserRunSchedules(ctx context.Context, db sqlc.DBTX, accountID, kind, name string, limit int) ([]BrowserRunSchedule, error) {
	rows, err := s.q.ListBrowserRunSchedules(ctx, db, sqlc.ListBrowserRunSchedulesParams{AccountID: accountID, Kind: kind, Name: name,
		RowLimit: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("list browser run schedules: %w", err)
	}
	out := make([]BrowserRunSchedule, 0, len(rows))
	for _, r := range rows {
		out = append(out, BrowserRunSchedule{AccountID: accountID, Name: r.Name, Kind: kind, Cron: r.Cron, Timezone: r.Timezone, Paused: r.Paused,
			Request: r.Request, NextAt: optTime(r.NextAt), LastError: r.LastError, CreatedAt: r.CreatedAt.Time.UTC(), UpdatedAt: r.UpdatedAt.Time.UTC()})
	}
	return out, nil
}

// DeleteBrowserRunSchedule deletes a schedule. Runs it started go on.
func (s *Store) DeleteBrowserRunSchedule(ctx context.Context, accountID, kind, name string) error {
	n, err := s.q.DeleteBrowserRunSchedule(ctx, s.pool, sqlc.DeleteBrowserRunScheduleParams{AccountID: accountID, Kind: kind, Name: name})
	if err != nil {
		return fmt.Errorf("delete browser run schedule: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// BrowserRunDue is a schedule's claimed slot.
type BrowserRunDue struct {
	AccountID, Name string
	Kind            string
	Cron, Timezone  string
	LastError       string
	Request         json.RawMessage
	Key             BrowserRunKey
	Due             time.Time
	Late            time.Duration
}

// ClaimBrowserRunSchedule leases the next due slot of the kinds, or returns ErrNotFound.
func (s *Store) ClaimBrowserRunSchedule(ctx context.Context, lease time.Duration, kinds []string) (BrowserRunDue, error) {
	r, err := s.q.ClaimBrowserRunSchedule(ctx, s.pool, sqlc.ClaimBrowserRunScheduleParams{Kinds: kinds, ClaimSeconds: int32(lease / time.Second)})
	if errors.Is(err, pgx.ErrNoRows) {
		return BrowserRunDue{}, ErrNotFound
	}
	if err != nil {
		return BrowserRunDue{}, fmt.Errorf("claim browser run schedule: %w", err)
	}
	return BrowserRunDue{AccountID: r.AccountID, Name: r.Name, Kind: r.Kind, Cron: r.Cron, Timezone: r.Timezone, LastError: r.LastError,
		Request: r.Request, Key: BrowserRunKey{AccountID: r.KeyAccountID, ID: r.KeyID}, Due: r.NextAt.Time, Late: time.Duration(r.LateSeconds) * time.Second}, nil
}

// FireBrowserRunSchedule records the slot's batch of one run and moves the
// schedule to next. While a run it started before is not over, it records
// none and notes busy. It returns a LimitError past maxWaiting waiting items
// of the counted kinds.
func (s *Store) FireBrowserRunSchedule(ctx context.Context, due BrowserRunDue, next time.Time, busy string, maxWaiting int,
	counted []string) error {
	return s.locked(ctx, due.AccountID, func(tx pgx.Tx) error {
		active, err := s.q.BrowserRunScheduleBusy(ctx, tx, sqlc.BrowserRunScheduleBusyParams{AccountID: due.AccountID, Schedule: due.Name})
		if err != nil {
			return fmt.Errorf("read a schedule's active runs: %w", err)
		}
		if active {
			return s.advanceBrowserRunSchedule(ctx, tx, due, next, busy)
		}
		if err := s.advanceBrowserRunSchedule(ctx, tx, due, next, ""); err != nil {
			return err
		}
		id, err := s.q.InsertBrowserRunBatchOfSchedule(ctx, tx, sqlc.InsertBrowserRunBatchOfScheduleParams{AccountID: due.AccountID, Name: due.Name})
		if err != nil {
			return fmt.Errorf("record a schedule's browser run: %w", err)
		}
		return s.insertBrowserRunItems(ctx, tx, due.AccountID, id, json.RawMessage(`[{}]`), maxWaiting, counted)
	})
}

// SkipBrowserRunSchedule moves the schedule to next without a run.
func (s *Store) SkipBrowserRunSchedule(ctx context.Context, due BrowserRunDue, next time.Time, reason string) error {
	return s.advanceBrowserRunSchedule(ctx, s.pool, due, next, reason)
}

func (s *Store) advanceBrowserRunSchedule(ctx context.Context, db sqlc.DBTX, due BrowserRunDue, next time.Time, reason string) error {
	n, err := s.q.AdvanceBrowserRunSchedule(ctx, db, sqlc.AdvanceBrowserRunScheduleParams{NextAt: pgTime(next), Error: reason,
		AccountID: due.AccountID, Name: due.Name, DueAt: pgTime(due.Due)})
	if err != nil {
		return fmt.Errorf("move browser run schedule: %w", err)
	}
	if n == 0 { // Replaced, paused, deleted, or another worker's.
		return ErrNotFound
	}
	return nil
}

// DelayBrowserRunSchedule tries the same slot again later.
func (s *Store) DelayBrowserRunSchedule(ctx context.Context, due BrowserRunDue, delay time.Duration, reason string) error {
	return s.q.DelayBrowserRunSchedule(ctx, s.pool, sqlc.DelayBrowserRunScheduleParams{DelaySeconds: int32(delay / time.Second), Error: reason,
		AccountID: due.AccountID, Name: due.Name, DueAt: pgTime(due.Due)})
}

// PauseBrowserRunSchedule stops a schedule that can no longer run.
func (s *Store) PauseBrowserRunSchedule(ctx context.Context, due BrowserRunDue, reason string) error {
	return s.q.PauseBrowserRunSchedule(ctx, s.pool, sqlc.PauseBrowserRunScheduleParams{Error: reason, AccountID: due.AccountID, Name: due.Name,
		DueAt: pgTime(due.Due)})
}

// CreateBrowserRunBatch records a run per inputs, a JSON array of objects,
// while the account has at most maxWaiting items of the counted kinds waiting.
func (s *Store) CreateBrowserRunBatch(ctx context.Context, accountID, kind string, key BrowserRunKey, request, inputs json.RawMessage,
	maxWaiting int, counted []string) (id string, err error) {
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		id, err = s.q.InsertBrowserRunBatch(ctx, tx, sqlc.InsertBrowserRunBatchParams{AccountID: accountID, Kind: kind, Request: request,
			KeyAccountID: key.AccountID, KeyID: key.ID})
		if err != nil {
			return fmt.Errorf("record browser run batch: %w", err)
		}
		return s.insertBrowserRunItems(ctx, tx, accountID, id, inputs, maxWaiting, counted)
	})
	return id, err
}

func (s *Store) insertBrowserRunItems(ctx context.Context, tx pgx.Tx, accountID, batchID string, inputs json.RawMessage, maxWaiting int,
	counted []string) error {
	if err := s.q.InsertBrowserRunBatchItems(ctx, tx, sqlc.InsertBrowserRunBatchItemsParams{BatchID: batchID, Inputs: inputs}); err != nil {
		return fmt.Errorf("record browser run items: %w", err)
	}
	n, err := s.q.CountWaitingBrowserRunItems(ctx, tx, sqlc.CountWaitingBrowserRunItemsParams{AccountID: accountID, Kinds: counted})
	if err != nil {
		return fmt.Errorf("count waiting browser runs: %w", err)
	}
	if int(n) > maxWaiting {
		return &LimitError{Limit: LimitBrowserRunItemsWaiting, Max: maxWaiting, Observed: int(n)}
	}
	return nil
}

// BrowserRunBatchClaim is a batch leased to start its waiting items.
type BrowserRunBatchClaim struct {
	ID, AccountID string
	Kind          string
	Request       json.RawMessage
	Key           BrowserRunKey
	Age           time.Duration
}

// ClaimBrowserRunBatch leases a batch of the kinds with items waiting, or one
// of any kind that waited SandboxBrowserRunBatchWaitMaxSec, or returns
// ErrNotFound.
func (s *Store) ClaimBrowserRunBatch(ctx context.Context, lease time.Duration, kinds []string) (BrowserRunBatchClaim, error) {
	r, err := s.q.ClaimBrowserRunBatch(ctx, s.pool, sqlc.ClaimBrowserRunBatchParams{Kinds: kinds,
		WaitMaxSeconds: api.SandboxBrowserRunBatchWaitMaxSec, ClaimSeconds: int32(lease / time.Second)})
	if errors.Is(err, pgx.ErrNoRows) {
		return BrowserRunBatchClaim{}, ErrNotFound
	}
	if err != nil {
		return BrowserRunBatchClaim{}, fmt.Errorf("claim browser run batch: %w", err)
	}
	return BrowserRunBatchClaim{ID: r.ID, AccountID: r.AccountID, Kind: r.Kind, Request: r.Request, Key: BrowserRunKey{AccountID: r.KeyAccountID, ID: r.KeyID},
		Age: time.Duration(r.AgeSeconds) * time.Second}, nil
}

// WaitingBrowserRunItem is an item to start.
type WaitingBrowserRunItem struct {
	N      int
	Inputs json.RawMessage
}

// WaitingBrowserRunItems is the batch's next items to start, in order.
func (s *Store) WaitingBrowserRunItems(ctx context.Context, batchID string, limit int) ([]WaitingBrowserRunItem, error) {
	rows, err := s.q.WaitingBrowserRunItems(ctx, s.pool, sqlc.WaitingBrowserRunItemsParams{BatchID: batchID, RowLimit: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("list waiting browser runs: %w", err)
	}
	out := make([]WaitingBrowserRunItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, WaitingBrowserRunItem{N: int(r.N), Inputs: r.Inputs})
	}
	return out, nil
}

// ReleaseBrowserRunBatch ends a claim: the batch is looked at again after
// delay while it has items waiting.
func (s *Store) ReleaseBrowserRunBatch(ctx context.Context, batchID string, delay time.Duration) error {
	return s.q.ReleaseBrowserRunBatch(ctx, s.pool, sqlc.ReleaseBrowserRunBatchParams{DelaySeconds: int32(delay / time.Second), BatchID: batchID})
}

// startBrowserRunItem ties item to the session and run tx creates.
func (s *Store) startBrowserRunItem(ctx context.Context, tx pgx.Tx, item *BrowserRunItem, sessionID, runID string) error {
	if item == nil {
		return nil
	}
	n, err := s.q.StartBrowserRunItem(ctx, tx, sqlc.StartBrowserRunItemParams{SessionID: sessionID, RunID: runID, BatchID: item.BatchID,
		N: int32(item.N)}) //nolint:gosec // ≤ SandboxBrowserRunItemsWaitingMax
	if err != nil {
		return fmt.Errorf("start browser run item: %w", err)
	}
	if n == 0 {
		return ErrBrowserRunItemGone
	}
	return nil
}

// FailBrowserRunItems fails the batch's waiting item n, or with n 0 every
// waiting one.
func (s *Store) FailBrowserRunItems(ctx context.Context, batchID string, n int, code, detail string) error {
	return s.q.FailBrowserRunItems(ctx, s.pool, sqlc.FailBrowserRunItemsParams{BatchID: batchID, N: int32(n), //nolint:gosec // ≤ SandboxBrowserRunItemsWaitingMax
		ErrorCode: code, ErrorDetail: detail})
}

// CancelBrowserRunBatch cancels the items that wait and returns the started
// ones whose runs are active, for the caller to cancel.
func (s *Store) CancelBrowserRunBatch(ctx context.Context, accountID, kind, batchID string) (active []SandboxDesktopRun, err error) {
	if !isUUID(batchID) {
		return nil, ErrNotFound
	}
	// Under the account's lock, so an item is either cancelled or its run is
	// already in the list.
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		n, err := s.q.CancelBrowserRunBatch(ctx, tx, sqlc.CancelBrowserRunBatchParams{AccountID: accountID, Kind: kind, BatchID: batchID})
		if err != nil {
			return fmt.Errorf("cancel browser run batch: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		if err := s.q.CancelWaitingBrowserRunItems(ctx, tx, batchID); err != nil {
			return fmt.Errorf("cancel waiting browser runs: %w", err)
		}
		rows, err := s.q.ActiveBrowserRunItems(ctx, tx, batchID)
		if err != nil {
			return fmt.Errorf("list a batch's active browser runs: %w", err)
		}
		for _, r := range rows {
			active = append(active, SandboxDesktopRun{ID: r.RunID, SessionID: r.SessionID})
		}
		return nil
	})
	return active, err
}

// BrowserRunBatch is a batch with its items counted by how they went.
type BrowserRunBatch struct {
	ID          string
	Schedule    string
	Request     json.RawMessage
	Counts      api.SandboxBrowserRunBatchCounts
	CreatedAt   time.Time
	CancelledAt *time.Time
}

// BrowserRunBatches is the account's batches of a kind, newest first: with an ID that
// one, or ErrNotFound; with a schedule that schedule's.
func (s *Store) BrowserRunBatches(ctx context.Context, accountID, kind, batchID, schedule string, limit int) ([]BrowserRunBatch, error) {
	if batchID != "" && !isUUID(batchID) {
		return nil, ErrNotFound
	}
	rows, err := s.q.ListBrowserRunBatches(ctx, s.pool, sqlc.ListBrowserRunBatchesParams{AccountID: accountID, Kind: kind, BatchID: batchID, Schedule: schedule,
		RowLimit: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("list browser run batches: %w", err)
	}
	if batchID != "" && len(rows) == 0 {
		return nil, ErrNotFound
	}
	out := make([]BrowserRunBatch, 0, len(rows))
	for _, r := range rows {
		out = append(out, BrowserRunBatch{ID: r.ID, Schedule: r.Schedule, Request: r.Request, CreatedAt: r.CreatedAt.Time.UTC(),
			CancelledAt: optTime(r.CancelledAt), Counts: api.SandboxBrowserRunBatchCounts{Waiting: int(r.Waiting), Active: int(r.Active),
				Succeeded: int(r.Succeeded), Failed: int(r.Failed), Cancelled: int(r.Cancelled),
				GoalNotReached: int(r.GoalNotReached)}})
	}
	return out, nil
}

// BrowserRunBatchItem is an item with its run's result. State is waiting,
// cancelled, failed, or the run's.
type BrowserRunBatchItem struct {
	N                      int
	Inputs                 json.RawMessage
	State                  string
	SessionID, RunID       string
	Answer                 *string
	Data                   json.RawMessage
	GoalReached            *bool
	GoalProblem            string
	ErrorCode, ErrorDetail string
	FinishedAt             *time.Time
}

// BrowserRunItems is a batch's items after number after, in order. The
// caller checked that the batch is the account's.
func (s *Store) BrowserRunItems(ctx context.Context, batchID string, after, limit int) ([]BrowserRunBatchItem, error) {
	rows, err := s.q.ListBrowserRunItems(ctx, s.pool, sqlc.ListBrowserRunItemsParams{BatchID: batchID, After: int32(after), //nolint:gosec // the handler bounds it
		RowLimit: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("list browser run items: %w", err)
	}
	out := make([]BrowserRunBatchItem, 0, len(rows))
	for _, r := range rows {
		it := BrowserRunBatchItem{N: int(r.N), Inputs: r.Inputs, State: r.State, SessionID: r.SessionID, RunID: r.RunID, Data: r.Data,
			ErrorCode: r.ErrorCode, ErrorDetail: r.ErrorDetail, FinishedAt: optTime(r.FinishedAt)}
		if r.Answer.Valid {
			it.Answer = &r.Answer.String
		}
		if r.GoalReached.Valid {
			it.GoalReached, it.GoalProblem = &r.GoalReached.Bool, r.GoalProblem
		}
		out = append(out, it)
	}
	return out, nil
}

// PruneBrowserRunBatches deletes batches older than keepDays that wait for
// nothing.
func (s *Store) PruneBrowserRunBatches(ctx context.Context, keepDays int) error {
	return s.q.PruneBrowserRunBatches(ctx, s.pool, int32(keepDays)) //nolint:gosec // a constant
}
