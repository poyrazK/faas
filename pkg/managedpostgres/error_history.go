package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbqueryerrors"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *Service) errorHistoryDatabase(ctx context.Context, account, id string) (*PostgresStore, Database, error) {
	d, err := customerDatabase(ctx, s.store, account, id)
	if err != nil {
		return nil, Database{}, err
	}
	w, ok := s.store.(*PostgresStore)
	if !ok {
		return nil, Database{}, ErrUnsupported
	}
	backend, err := s.registry.Resolve(d.BackendID, d.BackendFingerprint)
	if err != nil {
		return nil, Database{}, err
	}
	if backend.Driver != "firecracker" {
		return nil, Database{}, ErrUnsupported
	}
	return w, d, nil
}

func (s *Service) SetErrorHistory(ctx context.Context, account, id string, enabled bool) (api.ManagedPostgresErrorHistory, error) {
	store, d, err := s.errorHistoryDatabase(ctx, account, id)
	if err != nil {
		return api.ManagedPostgresErrorHistory{}, err
	}
	if enabled && (d.State != StateReady || databaseDataResource(d) == "") {
		return api.ManagedPostgresErrorHistory{}, ErrConflict
	}
	dbID, err := postgresUUID(d.ID)
	if err != nil {
		return api.ManagedPostgresErrorHistory{}, err
	}
	if err := sqlc.New().SetNativePostgresErrorHistory(ctx, store.catalog, sqlc.SetNativePostgresErrorHistoryParams{
		DatabaseID: dbID, Epoch: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Enabled: enabled,
	}); err != nil {
		return api.ManagedPostgresErrorHistory{}, mapPostgresError(err)
	}
	out := api.ManagedPostgresErrorHistory{DatabaseID: d.ID, Since: s.now().UTC().Add(-time.Hour)}
	return s.readErrorHistory(ctx, store, out, "", "", dbqueryerrors.DefaultResultLimit)
}

func (s *Service) ErrorHistory(ctx context.Context, account, id string, since time.Duration, sqlstate string, limit int) (api.ManagedPostgresErrorHistory, error) {
	if since < time.Second || since > dbqueryerrors.Retention ||
		limit < 1 || limit > dbqueryerrors.MaxResultLimit || sqlstate != "" && !dbqueryerrors.ValidSQLState(sqlstate) {
		return api.ManagedPostgresErrorHistory{}, ErrInvalid
	}
	store, d, err := s.errorHistoryDatabase(ctx, account, id)
	if err != nil {
		return api.ManagedPostgresErrorHistory{}, err
	}
	out := api.ManagedPostgresErrorHistory{DatabaseID: d.ID, Since: s.now().UTC().Add(-since)}
	return s.readErrorHistory(ctx, store, out, "", sqlstate, limit)
}

func (s *Service) ErrorHistoryBetween(ctx context.Context, account string, window api.ManagedPostgresErrorHistoryWindow, sqlstate string, limit int) (api.ManagedPostgresErrorHistory, error) {
	if window.From.IsZero() || !window.From.Before(window.Until) || window.Until.Sub(window.From) > dbqueryerrors.Retention ||
		limit < 1 || limit > dbqueryerrors.MaxResultLimit || sqlstate != "" && !dbqueryerrors.ValidSQLState(sqlstate) ||
		(window.Binding != "" && window.Binding != api.PostgresUnattributedBinding && !dbqueryerrors.ValidID(window.Binding)) {
		return api.ManagedPostgresErrorHistory{}, ErrInvalid
	}
	store, d, err := s.errorHistoryDatabase(ctx, account, window.DatabaseID)
	if err != nil {
		return api.ManagedPostgresErrorHistory{}, err
	}
	out := retainedErrorHistoryWindow(d.ID, window.From.UTC(), window.Until.UTC(), s.now().UTC())
	return s.readErrorHistory(ctx, store, out, window.Binding, sqlstate, limit)
}

func retainedErrorHistoryWindow(database string, from, until, now time.Time) api.ManagedPostgresErrorHistory {
	status := "retained"
	floor := now.Add(-dbqueryerrors.Retention)
	switch {
	case !until.After(floor):
		from, status = until, "expired"
	case !from.Before(now):
		until, status = from, "pending"
	default:
		if from.Before(floor) {
			from, status = floor, "partial"
		}
		if until.After(now) {
			until, status = now, "partial"
		}
	}
	return api.ManagedPostgresErrorHistory{DatabaseID: database, Since: from, Until: &until, RetentionStatus: status}
}

func (s *Service) readErrorHistory(ctx context.Context, store *PostgresStore, out api.ManagedPostgresErrorHistory, binding, code string, limit int) (api.ManagedPostgresErrorHistory, error) {
	out.Events = []api.ManagedPostgresQueryError{}
	dbID, err := postgresUUID(out.DatabaseID)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err = pgx.BeginTxFunc(ctx, store.catalog, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New()
		enabled, err := q.GetNativePostgresErrorHistory(ctx, tx, dbID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		out.Enabled = enabled
		if out.Until != nil && !out.Since.Before(*out.Until) {
			return nil
		}
		// Callers validate the limit to 1–100 before requesting one extra row.
		params := sqlc.ListNativePostgresErrorEventsParams{
			DatabaseID: dbID, Since: pgtype.Timestamptz{Time: out.Since, Valid: true}, FilterSqlstate: code, ResultLimit: int32(limit + 1),
		}
		if out.Until != nil {
			params.UntilAt = pgtype.Timestamptz{Time: *out.Until, Valid: true}
		}
		switch binding {
		case api.PostgresUnattributedBinding:
			params.Unattributed = true
		case "":
		default:
			params.FilterBindingID, err = postgresUUID(binding)
			if err != nil {
				return err
			}
		}
		rows, err := q.ListNativePostgresErrorEvents(ctx, tx, params)
		if err != nil {
			return err
		}
		out.HasMore = len(rows) > limit
		for _, row := range rows[:min(len(rows), limit)] {
			out.Events = append(out.Events, api.ManagedPostgresQueryError{
				ObservedAt: row.ObservedAt.Time, Severity: row.Severity, SQLState: row.Sqlstate, BindingID: databaseUUID(row.BindingID),
			})
		}
		return nil
	})
	return out, mapPostgresError(err)
}
