package managedpostgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ LocalLoginStore = (*PostgresStore)(nil)

func postgresTime(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: !t.IsZero()}
}

func localLoginFromRow(row sqlc.ManagedPostgresLocalLogin) LocalLogin {
	return LocalLogin{
		ID: postgresUUIDString(row.ID), AccountID: postgresUUIDString(row.AccountID), DatabaseID: postgresUUIDString(row.DatabaseID),
		AppID: postgresUUIDString(row.AppID), WorkspaceID: row.WorkspaceID, ActorUserID: postgresUUIDString(row.ActorUserID),
		State: LocalLoginState(row.State), ExpiresAt: row.ExpiresAt.Time, RevokedAt: row.RevokedAt.Time,
		RetryAt: row.RetryAt.Time, CreatedAt: row.CreatedAt.Time,
	}
}

func (s *PostgresStore) InsertLocalLogin(ctx context.Context, login LocalLogin, maxLive int) (int, bool, error) {
	var parsed [4]pgtype.UUID
	for i, value := range []string{login.ID, login.AccountID, login.DatabaseID, login.AppID} {
		var err error
		if parsed[i], err = postgresUUID(value); err != nil {
			return 0, false, err
		}
	}
	id, account, database, app := parsed[0], parsed[1], parsed[2], parsed[3]
	var actor pgtype.UUID
	if login.ActorUserID != "" {
		parsedActor, err := postgresUUID(login.ActorUserID)
		if err != nil {
			return 0, false, err
		}
		actor = parsedActor
	}
	tx, err := s.catalog.Begin(ctx)
	if err != nil {
		return 0, false, fmt.Errorf("managed postgres: insert local login: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	// The app row is locked by its own statement, so the count below (a new
	// snapshot under READ COMMITTED) sees every concurrent issue that won.
	if _, err := q.LockAppForManagedPostgresLocalLogin(ctx, tx, sqlc.LockAppForManagedPostgresLocalLoginParams{AppID: app, AccountID: account}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, ErrNotFound
		}
		return 0, false, fmt.Errorf("managed postgres: lock app for local login: %w", err)
	}
	live, err := q.CountLiveManagedPostgresLocalLogins(ctx, tx, sqlc.CountLiveManagedPostgresLocalLoginsParams{AccountID: account, AppID: app, Now: postgresTime(login.CreatedAt)})
	if err != nil {
		return 0, false, fmt.Errorf("managed postgres: count local logins: %w", err)
	}
	if int(live) >= maxLive {
		return int(live), false, nil
	}
	if err := q.InsertManagedPostgresLocalLogin(ctx, tx, sqlc.InsertManagedPostgresLocalLoginParams{
		ID: id, AccountID: account, DatabaseID: database, AppID: app, WorkspaceID: login.WorkspaceID, ActorUserID: actor,
		ExpiresAt: postgresTime(login.ExpiresAt), CreatedAt: postgresTime(login.CreatedAt),
	}); err != nil {
		return 0, false, fmt.Errorf("managed postgres: insert local login: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, false, fmt.Errorf("managed postgres: insert local login: %w", err)
	}
	return int(live), true, nil
}

func (s *PostgresStore) ExtendAppLocalLogins(ctx context.Context, accountID, appID string, leaseEnd, now time.Time, maxTTL time.Duration) error {
	account, err := postgresUUID(accountID)
	if err != nil {
		return err
	}
	app, err := postgresUUID(appID)
	if err != nil {
		return err
	}
	if err := sqlc.New().ExtendAppManagedPostgresLocalLogins(ctx, s.catalog, sqlc.ExtendAppManagedPostgresLocalLoginsParams{
		MaxTtlSeconds: maxTTL.Seconds(), LeaseEnd: postgresTime(leaseEnd), AccountID: account, AppID: app, Now: postgresTime(now),
	}); err != nil {
		return fmt.Errorf("managed postgres: extend local logins: %w", err)
	}
	return nil
}

func (s *PostgresStore) OpenLocalLogin(ctx context.Context, id string) error {
	parsed, err := postgresUUID(id)
	if err != nil {
		return err
	}
	rows, err := sqlc.New().OpenManagedPostgresLocalLogin(ctx, s.catalog, parsed)
	if err != nil {
		return fmt.Errorf("managed postgres: open local login: %w", err)
	}
	if rows != 1 {
		return ErrConflict
	}
	return nil
}

func (s *PostgresStore) GetLocalLogin(ctx context.Context, accountID, id string) (LocalLogin, error) {
	account, err := postgresUUID(accountID)
	if err != nil {
		return LocalLogin{}, ErrNotFound
	}
	parsed, err := postgresUUID(id)
	if err != nil {
		return LocalLogin{}, ErrNotFound
	}
	row, err := sqlc.New().GetManagedPostgresLocalLogin(ctx, s.catalog, sqlc.GetManagedPostgresLocalLoginParams{AccountID: account, ID: parsed})
	if errors.Is(err, pgx.ErrNoRows) {
		return LocalLogin{}, ErrNotFound
	}
	if err != nil {
		return LocalLogin{}, fmt.Errorf("managed postgres: get local login: %w", err)
	}
	return localLoginFromRow(row), nil
}

func (s *PostgresStore) RequestLocalLoginRevoke(ctx context.Context, accountID, id string, now time.Time) (LocalLogin, error) {
	account, err := postgresUUID(accountID)
	if err != nil {
		return LocalLogin{}, ErrNotFound
	}
	parsed, err := postgresUUID(id)
	if err != nil {
		return LocalLogin{}, ErrNotFound
	}
	row, err := sqlc.New().RequestManagedPostgresLocalLoginRevoke(ctx, s.catalog, sqlc.RequestManagedPostgresLocalLoginRevokeParams{
		AccountID: account, ID: parsed, Now: postgresTime(now)})
	if errors.Is(err, pgx.ErrNoRows) {
		return LocalLogin{}, ErrNotFound
	}
	if err != nil {
		return LocalLogin{}, fmt.Errorf("managed postgres: request local login revoke: %w", err)
	}
	return localLoginFromRow(row), nil
}

func (s *PostgresStore) RequestAppLocalLoginRevokes(ctx context.Context, accountID, appID string, now time.Time) error {
	account, err := postgresUUID(accountID)
	if err != nil {
		return err
	}
	app, err := postgresUUID(appID)
	if err != nil {
		return err
	}
	if err := sqlc.New().RequestAppManagedPostgresLocalLoginRevokes(ctx, s.catalog, sqlc.RequestAppManagedPostgresLocalLoginRevokesParams{
		AccountID: account, AppID: app, Now: postgresTime(now)}); err != nil {
		return fmt.Errorf("managed postgres: request app local login revokes: %w", err)
	}
	return nil
}

func (s *PostgresStore) MarkLocalLoginRevoked(ctx context.Context, id string, now time.Time) error {
	parsed, err := postgresUUID(id)
	if err != nil {
		return err
	}
	rows, err := sqlc.New().MarkManagedPostgresLocalLoginRevoked(ctx, s.catalog, sqlc.MarkManagedPostgresLocalLoginRevokedParams{ID: parsed, Now: postgresTime(now)})
	if err != nil {
		return fmt.Errorf("managed postgres: mark local login revoked: %w", err)
	}
	if rows != 1 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DueLocalLogins(ctx context.Context, now, issuingBefore time.Time, limit int) ([]LocalLogin, error) {
	rows, err := sqlc.New().DueManagedPostgresLocalLogins(ctx, s.catalog, sqlc.DueManagedPostgresLocalLoginsParams{
		Now: postgresTime(now), IssuingBefore: postgresTime(issuingBefore), BatchSize: int32(limit), //nolint:gosec // a small batch size
	})
	if err != nil {
		return nil, fmt.Errorf("managed postgres: due local logins: %w", err)
	}
	out := make([]LocalLogin, 0, len(rows))
	for _, row := range rows {
		out = append(out, localLoginFromRow(row))
	}
	return out, nil
}

func (s *PostgresStore) RetryLocalLogin(ctx context.Context, id string, at time.Time) error {
	parsed, err := postgresUUID(id)
	if err != nil {
		return err
	}
	if err := sqlc.New().RetryManagedPostgresLocalLogin(ctx, s.catalog, sqlc.RetryManagedPostgresLocalLoginParams{ID: parsed, RetryAt: postgresTime(at)}); err != nil {
		return fmt.Errorf("managed postgres: retry local login: %w", err)
	}
	return nil
}
