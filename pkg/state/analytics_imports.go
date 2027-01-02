package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Imports of event history from another analytics tool (ADR-20270101182500).

// Import statuses. A deleting import takes no more events; deleting it goes
// on until its last event is gone.
const (
	AnalyticsImportRunning  = "running"
	AnalyticsImportComplete = "complete"
	AnalyticsImportDeleting = "deleting"
)

var (
	// ErrAnalyticsImportLimit: the environment holds as many imports as it may.
	ErrAnalyticsImportLimit = errors.New("state: analytics import limit reached")
	// ErrAnalyticsImportSettings: the same files were already imported with
	// other settings.
	ErrAnalyticsImportSettings = errors.New("state: analytics import exists with other settings")
	// ErrAnalyticsImportState: the import is complete or being deleted.
	ErrAnalyticsImportState = errors.New("state: analytics import takes no more events")
	// ErrAnalyticsImportSequence: the batch is not the import's next one.
	ErrAnalyticsImportSequence = errors.New("state: analytics import batch out of order")
	// ErrAnalyticsImportQuota: the batch does not fit the month's import
	// allowance; none of it was stored.
	ErrAnalyticsImportQuota = errors.New("state: analytics import allowance used up")
)

// AnalyticsImport is one import of event history into an environment.
// Fingerprint identifies its files and Settings how they are read, both as
// SHA-256 hex. NextSeq is the batch it expects next.
type AnalyticsImport struct {
	ID, AccountID, EnvironmentID        string
	Fingerprint, Settings, Name, Status string
	From, Until                         time.Time
	NextSeq, Accepted, Dropped          int64
	CreatedAt                           time.Time
	CompletedAt                         *time.Time
}

// AnalyticsImportStart starts an import. Imports created before
// ForgetBefore are forgotten first: their events are past retention.
type AnalyticsImportStart struct {
	Scope                       FeatureFlagScope
	Fingerprint, Settings, Name string
	From, Until                 time.Time
	Now, ForgetBefore           time.Time
	MaxImports                  int
}

// AnalyticsImportBatch is batch Seq of an import. Invalid counts events the
// caller already dropped from it; Last completes the import.
type AnalyticsImportBatch struct {
	Scope                     FeatureFlagScope
	ImportID                  string
	Seq                       int64
	Events                    []FlagConversionEvent
	Invalid                   int
	Last                      bool
	Quota                     int64
	MaxNames, MaxPropertyKeys int
	Now                       time.Time
}

// AnalyticsImportBatchResult is a stored batch. Replayed means the import
// already held it and nothing was added.
type AnalyticsImportBatchResult struct {
	Import                                             AnalyticsImport
	Accepted, DroppedUnknownCustomer, DroppedNameLimit int
	Replayed                                           bool
}

// AnalyticsImportStore stores imports and their events.
type AnalyticsImportStore interface {
	// StartAnalyticsImport starts an import, or returns the one the
	// environment already has for the same files.
	StartAnalyticsImport(ctx context.Context, in AnalyticsImportStart) (AnalyticsImport, error)
	ListAnalyticsImports(ctx context.Context, environmentID string) ([]AnalyticsImport, error)
	AddAnalyticsImportBatch(ctx context.Context, in AnalyticsImportBatch) (AnalyticsImportBatchResult, error)
	// AnalyticsImportUsage is how many events the account imported in now's
	// month.
	AnalyticsImportUsage(ctx context.Context, accountID string, now time.Time) (int64, error)
	// AnalyticsRegisteredNames lists the event names and property keys the
	// environment holds.
	AnalyticsRegisteredNames(ctx context.Context, environmentID string) (events, properties []string, err error)
	// DeleteAnalyticsImport deletes up to batch of an import's events and,
	// once none is left, the import: its events go back to the allowance of
	// the months they were taken from, and event names only imports added are
	// free again.
	DeleteAnalyticsImport(ctx context.Context, environmentID, id string, batch int) (deleted int64, done bool, err error)
}

func analyticsImportMonth(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func analyticsImportFromRow(r sqlc.AnalyticsImport) AnalyticsImport {
	out := AnalyticsImport{ID: pgUUIDString(r.ID), AccountID: pgUUIDString(r.AccountID), EnvironmentID: pgUUIDString(r.EnvironmentID),
		Fingerprint: r.Fingerprint, Settings: r.Settings, Name: r.Name, Status: r.Status, From: r.FromAt.Time.UTC(), Until: r.UntilAt.Time.UTC(),
		NextSeq: r.NextSeq, Accepted: r.Accepted, Dropped: r.Dropped, CreatedAt: r.CreatedAt.Time.UTC()}
	if r.CompletedAt.Valid {
		t := r.CompletedAt.Time.UTC()
		out.CompletedAt = &t
	}
	return out
}

// resumable returns the import a start found, when the start may go on with it.
func (i AnalyticsImport) resumable(in AnalyticsImportStart) (AnalyticsImport, error) {
	switch {
	case i.Status == AnalyticsImportDeleting:
		return i, ErrAnalyticsImportState
	case i.Settings != in.Settings:
		return i, ErrAnalyticsImportSettings
	}
	return i, nil
}

// next checks that an import can take batch seq, and reports whether it
// already holds it.
func (i AnalyticsImport) next(seq int64) (replayed bool, err error) {
	switch {
	case i.Status == AnalyticsImportDeleting:
		return false, ErrAnalyticsImportState
	case seq < i.NextSeq:
		return true, nil
	case i.Status != AnalyticsImportRunning:
		return false, ErrAnalyticsImportState
	case seq > i.NextSeq:
		return false, ErrAnalyticsImportSequence
	}
	return false, nil
}

// ingest is the batch as an event ingest, which decides its customers,
// names and property keys.
func (in AnalyticsImportBatch) ingest() FlagEventIngest {
	return FlagEventIngest{Scope: in.Scope, Events: in.Events, MaxNames: in.MaxNames, MaxPropertyKeys: in.MaxPropertyKeys, Now: in.Now,
		Analytics: true, Source: AnalyticsSourceImport, ImportID: in.ImportID}
}

// StartAnalyticsImport implements AnalyticsImportStore.
func (s *PgStore) StartAnalyticsImport(ctx context.Context, in AnalyticsImportStart) (AnalyticsImport, error) {
	env := uuidToPgtype(in.Scope.EnvironmentID)
	var out AnalyticsImport
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		if err := q.PruneAnalyticsImports(ctx, tx, sqlc.PruneAnalyticsImportsParams{EnvironmentID: env, CreatedBefore: pgTimestamptzUTC(in.ForgetBefore)}); err != nil {
			return fmt.Errorf("analytics import: forget: %w", err)
		}
		if _, err := q.CreateAnalyticsImport(ctx, tx, sqlc.CreateAnalyticsImportParams{AccountID: uuidToPgtype(in.Scope.AccountID), EnvironmentID: env,
			Fingerprint: in.Fingerprint, Settings: in.Settings, Name: in.Name, FromAt: pgTimestamptzUTC(in.From), UntilAt: pgTimestamptzUTC(in.Until),
			CreatedAt: pgTimestamptzUTC(in.Now), MaxImports: int64(in.MaxImports)}); err != nil {
			return fmt.Errorf("analytics import: start: %w", err)
		}
		row, err := q.AnalyticsImportByFingerprint(ctx, tx, sqlc.AnalyticsImportByFingerprintParams{EnvironmentID: env, Fingerprint: in.Fingerprint})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAnalyticsImportLimit
		}
		if err != nil {
			return fmt.Errorf("analytics import: read: %w", err)
		}
		out = analyticsImportFromRow(row)
		return nil
	})
	if err != nil {
		return AnalyticsImport{}, err
	}
	return out.resumable(in)
}

// ListAnalyticsImports implements AnalyticsImportStore.
func (s *PgStore) ListAnalyticsImports(ctx context.Context, environmentID string) ([]AnalyticsImport, error) {
	rows, err := sqlc.New().ListAnalyticsImports(ctx, s.pool, uuidToPgtype(environmentID))
	if err != nil {
		return nil, fmt.Errorf("analytics imports: %w", err)
	}
	out := make([]AnalyticsImport, 0, len(rows))
	for _, r := range rows {
		out = append(out, analyticsImportFromRow(r))
	}
	return out, nil
}

// AnalyticsImportUsage implements AnalyticsImportStore.
func (s *PgStore) AnalyticsImportUsage(ctx context.Context, accountID string, now time.Time) (int64, error) {
	n, err := sqlc.New().AnalyticsImportUsage(ctx, s.pool, sqlc.AnalyticsImportUsageParams{AccountID: uuidToPgtype(accountID),
		Month: pgtype.Date{Time: analyticsImportMonth(now), Valid: true}})
	if err != nil {
		return 0, fmt.Errorf("analytics import usage: %w", err)
	}
	return n, nil
}

// AnalyticsRegisteredNames implements AnalyticsImportStore.
func (s *PgStore) AnalyticsRegisteredNames(ctx context.Context, environmentID string) (events, properties []string, err error) {
	q, env := sqlc.New(), uuidToPgtype(environmentID)
	if events, err = q.RegisteredEventNames(ctx, s.pool, env); err != nil {
		return nil, nil, fmt.Errorf("analytics names: events: %w", err)
	}
	if properties, err = q.RegisteredPropertyKeys(ctx, s.pool, env); err != nil {
		return nil, nil, fmt.Errorf("analytics names: property keys: %w", err)
	}
	return events, properties, nil
}

func lockAnalyticsImport(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, environmentID, id string) (AnalyticsImport, error) {
	row, err := q.LockAnalyticsImport(ctx, tx, sqlc.LockAnalyticsImportParams{EnvironmentID: uuidToPgtype(environmentID), ID: uuidToPgtype(id)})
	if errors.Is(err, pgx.ErrNoRows) {
		return AnalyticsImport{}, ErrNotFound
	}
	if err != nil {
		return AnalyticsImport{}, fmt.Errorf("analytics import: lock: %w", err)
	}
	return analyticsImportFromRow(row), nil
}

// AddAnalyticsImportBatch implements AnalyticsImportStore. The import's row
// lock orders its batches; imports never fold experiment conversions.
func (s *PgStore) AddAnalyticsImportBatch(ctx context.Context, in AnalyticsImportBatch) (AnalyticsImportBatchResult, error) {
	var out AnalyticsImportBatchResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		imp, err := lockAnalyticsImport(ctx, q, tx, in.Scope.EnvironmentID, in.ImportID)
		if err != nil {
			return err
		}
		out.Import = imp
		if out.Replayed, err = imp.next(in.Seq); err != nil || out.Replayed {
			return err
		}
		accepted, res, err := storeAnalyticsImportEvents(ctx, q, tx, in)
		if err != nil {
			return err
		}
		out.Accepted, out.DroppedUnknownCustomer, out.DroppedNameLimit = accepted, res.DroppedUnknownCustomer, res.DroppedNameLimit
		row, err := q.AdvanceAnalyticsImport(ctx, tx, sqlc.AdvanceAnalyticsImportParams{ID: uuidToPgtype(in.ImportID), Accepted: int64(accepted),
			Dropped: int64(in.Invalid + res.DroppedUnknownCustomer + res.DroppedNameLimit), Last: in.Last, Now: pgTimestamptzUTC(in.Now)})
		if err != nil {
			return fmt.Errorf("analytics import: advance: %w", err)
		}
		out.Import = analyticsImportFromRow(row)
		return nil
	})
	if err != nil {
		return AnalyticsImportBatchResult{}, err
	}
	return out, nil
}

func storeAnalyticsImportEvents(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, in AnalyticsImportBatch) (int, FlagEventIngestResult, error) {
	var res FlagEventIngestResult
	acct, env, ingest := uuidToPgtype(in.Scope.AccountID), uuidToPgtype(in.Scope.EnvironmentID), in.ingest()
	events, err := activeTenantEvents(ctx, q, tx, acct, ingest, &res)
	if err != nil || len(events) == 0 {
		return 0, res, err
	}
	if events, err = knownNameEvents(ctx, q, tx, ingest, acct, env, events, &res); err != nil || len(events) == 0 {
		return 0, res, err
	}
	month := pgtype.Date{Time: analyticsImportMonth(in.Now), Valid: true}
	_, err = q.AddAnalyticsImportUsage(ctx, tx, sqlc.AddAnalyticsImportUsageParams{AccountID: acct, Month: month, Accepted: int64(len(events)), Quota: in.Quota})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, res, ErrAnalyticsImportQuota
	}
	if err != nil {
		return 0, res, fmt.Errorf("analytics import: usage: %w", err)
	}
	if err := q.AddAnalyticsImportMonth(ctx, tx, sqlc.AddAnalyticsImportMonthParams{ImportID: uuidToPgtype(in.ImportID), Month: month, Accepted: int64(len(events))}); err != nil {
		return 0, res, fmt.Errorf("analytics import: month: %w", err)
	}
	return len(events), res, insertAnalyticsEvents(ctx, q, tx, ingest, acct, env, events)
}

// DeleteAnalyticsImport implements AnalyticsImportStore.
func (s *PgStore) DeleteAnalyticsImport(ctx context.Context, environmentID, id string, batch int) (int64, bool, error) {
	var deleted int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		imp, err := lockAnalyticsImport(ctx, q, tx, environmentID, id)
		if err != nil {
			return err
		}
		if err := q.MarkAnalyticsImportDeleting(ctx, tx, uuidToPgtype(id)); err != nil {
			return fmt.Errorf("analytics import: mark deleting: %w", err)
		}
		if deleted, err = q.DeleteAnalyticsImportEvents(ctx, tx, sqlc.DeleteAnalyticsImportEventsParams{ImportID: uuidToPgtype(id), MaxRows: int32(batch)}); err != nil {
			return fmt.Errorf("analytics import: delete events: %w", err)
		}
		if deleted == int64(batch) {
			return nil
		}
		if err := q.ReturnAnalyticsImportUsage(ctx, tx, sqlc.ReturnAnalyticsImportUsageParams{AccountID: uuidToPgtype(imp.AccountID), ImportID: uuidToPgtype(id)}); err != nil {
			return fmt.Errorf("analytics import: return usage: %w", err)
		}
		if err := q.FreeImportedEventNames(ctx, tx, uuidToPgtype(environmentID)); err != nil {
			return fmt.Errorf("analytics import: free names: %w", err)
		}
		if err := q.DeleteAnalyticsImport(ctx, tx, uuidToPgtype(id)); err != nil {
			return fmt.Errorf("analytics import: delete: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	return deleted, deleted < int64(batch), nil
}
