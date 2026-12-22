package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/productcontrol"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func productKeyFromPG(row sqlc.ProductControlCustomerKey, now time.Time) ProductCustomerKeyRecord {
	k := api.ProductCustomerKey{ID: pgUUIDString(row.ID), Prefix: row.Prefix, Name: row.Name, TenantID: pgUUIDString(row.TenantID),
		Features: row.Features, MonthlyStarts: int8Ptr(row.MonthlyStarts), MonthlyUnits: int8Ptr(row.MonthlyUnits),
		CreatedBy: api.ProductCustomerKeyCreator{ActorID: row.CreatorActorID, Role: row.CreatorRole}, CreatedAt: row.CreatedAt.Time.UTC(),
		ExpiresAt: row.ExpiresAt.Time.UTC(), LastUsedAt: pgTimeUTCPtr(row.LastUsedAt), RevokedAt: pgTimeUTCPtr(row.RevokedAt),
		RevokedBy: row.RevokedBy.String, ReplacesKeyID: pgUUIDStringOrEmpty(row.ReplacesKeyID)}
	for _, p := range row.Permissions {
		k.Permissions = append(k.Permissions, api.ProductPermission(p))
	}
	if len(k.Features) == 0 {
		k.Features = nil
	}
	k.State = k.StateAt(now)
	return ProductCustomerKeyRecord{AccountID: pgUUIDString(row.AccountID), AppID: pgUUIDString(row.AppID), AuthAppID: pgUUIDString(row.AuthAppID), OrganizationID: pgUUIDString(row.AuthOrganizationID), Hash: row.SecretHash, Key: k}
}

func (s *PgStore) CreateProductCustomerKey(ctx context.Context, rec ProductCustomerKeyRecord) (api.ProductCustomerKey, error) {
	if err := validProductCustomerKeyRecord(rec); err != nil {
		return api.ProductCustomerKey{}, err
	}
	k, q := rec.Key, sqlc.New()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return api.ProductCustomerKey{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The account lock is the one admission takes, so the live-key count
	// cannot race another create in the workspace.
	if _, err = q.LockCustomerOperationAccount(ctx, tx, mustPgUUID(rec.AccountID)); err != nil {
		return api.ProductCustomerKey{}, mapErr(err)
	}
	if _, err = q.ProductControlOwnedApp(ctx, tx, sqlc.ProductControlOwnedAppParams{AccountID: mustPgUUID(rec.AccountID), ID: mustPgUUID(rec.AppID)}); err != nil {
		return api.ProductCustomerKey{}, mapErr(err)
	}
	live, err := q.ProductCustomerKeyCountLive(ctx, tx, sqlc.ProductCustomerKeyCountLiveParams{AccountID: mustPgUUID(rec.AccountID), AppID: mustPgUUID(rec.AppID), TenantID: mustPgUUID(k.TenantID), ObservedAt: pgTime(k.CreatedAt)})
	if err != nil {
		return api.ProductCustomerKey{}, err
	}
	if live >= api.ProductControlMaxKeysPerWorkspace {
		return api.ProductCustomerKey{}, ErrProductKeyLimit
	}
	var replaces pgtype.UUID
	if k.ReplacesKeyID != "" {
		old, err := q.ProductCustomerKeyGet(ctx, tx, sqlc.ProductCustomerKeyGetParams{AccountID: mustPgUUID(rec.AccountID), AppID: mustPgUUID(rec.AppID), TenantID: mustPgUUID(k.TenantID), ID: mustPgUUID(k.ReplacesKeyID)})
		if err != nil {
			return api.ProductCustomerKey{}, mapErr(err)
		}
		if productKeyFromPG(old, k.CreatedAt).Key.State != api.ProductCustomerKeyActive {
			return api.ProductCustomerKey{}, ErrNotFound
		}
		replaces = mustPgUUID(k.ReplacesKeyID)
	}
	permissions := make([]string, 0, len(k.Permissions))
	for _, p := range k.Permissions {
		permissions = append(permissions, string(p))
	}
	features := k.Features
	if features == nil {
		features = []string{}
	}
	err = q.ProductCustomerKeyInsert(ctx, tx, sqlc.ProductCustomerKeyInsertParams{ID: mustPgUUID(k.ID), AccountID: mustPgUUID(rec.AccountID), AppID: mustPgUUID(rec.AppID), TenantID: mustPgUUID(k.TenantID),
		AuthAppID: mustPgUUID(rec.AuthAppID), AuthOrganizationID: mustPgUUID(rec.OrganizationID), Prefix: k.Prefix, SecretHash: rec.Hash, Name: k.Name, Permissions: permissions, Features: features,
		MonthlyStarts: pgInt8Ptr(k.MonthlyStarts), MonthlyUnits: pgInt8Ptr(k.MonthlyUnits), CreatorActorID: k.CreatedBy.ActorID, CreatorRole: k.CreatedBy.Role, ReplacesKeyID: replaces,
		CreatedAt: pgTime(k.CreatedAt), ExpiresAt: pgTime(k.ExpiresAt)})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "23505" || pgErr.Code == "23503") {
		return api.ProductCustomerKey{}, ErrConflict
	}
	if err != nil {
		return api.ProductCustomerKey{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return api.ProductCustomerKey{}, err
	}
	k.CreatedAt, k.ExpiresAt, k.State = k.CreatedAt.UTC(), k.ExpiresAt.UTC(), api.ProductCustomerKeyActive
	return k, nil
}

func (s *PgStore) ListProductCustomerKeys(ctx context.Context, account, app, tenant string, now time.Time) ([]api.ProductCustomerKey, error) {
	if !validProductCustomerKeyScope(account, app, tenant) {
		return nil, ErrInvalidArgument
	}
	// One snapshot: a key's state and its totals describe the same moment.
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := sqlc.New().ProductCustomerKeyList(ctx, tx, sqlc.ProductCustomerKeyListParams{AccountID: mustPgUUID(account), AppID: mustPgUUID(app), TenantID: mustPgUUID(tenant), PageLimit: api.ProductControlKeyListMax})
	if err != nil {
		return nil, err
	}
	period := productcontrol.Period(now)
	usage := make(map[string]api.ProductCustomerKeyUsage, len(rows))
	if len(rows) > 0 {
		ids := make([]pgtype.UUID, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		totals, err := sqlc.New().ProductCustomerKeyUsageTotals(ctx, tx, sqlc.ProductCustomerKeyUsageTotalsParams{KeyIds: ids, Period: period, AccountID: mustPgUUID(account), AppID: mustPgUUID(app), TenantID: mustPgUUID(tenant)})
		if err != nil {
			return nil, err
		}
		for _, t := range totals {
			amount := t.AmountMillicents
			usage[pgUUIDString(t.CustomerKeyID)] = api.ProductCustomerKeyUsage{Period: period, Starts: t.Starts, Succeeded: t.Succeeded, Units: t.Units, AmountMillicents: &amount}
		}
	}
	out := make([]api.ProductCustomerKey, 0, len(rows))
	for _, row := range rows {
		k := productKeyFromPG(row, now).Key
		k.Usage = productKeyUsage(usage, k.ID, period)
		out = append(out, k)
	}
	return out, nil
}

func (s *PgStore) GetProductCustomerKey(ctx context.Context, account, app, tenant, id string, now time.Time) (ProductCustomerKeyRecord, error) {
	if !validProductCustomerKeyScope(account, app, tenant) || !validProductUUID(id) {
		return ProductCustomerKeyRecord{}, ErrNotFound
	}
	row, err := sqlc.New().ProductCustomerKeyGet(ctx, s.pool, sqlc.ProductCustomerKeyGetParams{AccountID: mustPgUUID(account), AppID: mustPgUUID(app), TenantID: mustPgUUID(tenant), ID: mustPgUUID(id)})
	if err != nil {
		return ProductCustomerKeyRecord{}, mapErr(err)
	}
	return productKeyFromPG(row, now), nil
}

func (s *PgStore) RevokeProductCustomerKey(ctx context.Context, account, app, tenant, id, by string, now time.Time) (bool, error) {
	if !productCustomerKeyRevoker(by) {
		return false, ErrInvalidArgument
	}
	if _, err := s.GetProductCustomerKey(ctx, account, app, tenant, id, now); err != nil {
		return false, err
	}
	n, err := sqlc.New().ProductCustomerKeyRevoke(ctx, s.pool, sqlc.ProductCustomerKeyRevokeParams{AccountID: mustPgUUID(account), AppID: mustPgUUID(app), TenantID: mustPgUUID(tenant), ID: mustPgUUID(id),
		RevokedAt: pgTime(now.Truncate(time.Microsecond)), RevokedBy: pgtype.Text{String: by, Valid: true}})
	return n == 1, err
}

func (s *PgStore) ProductCustomerKeyByPrefix(ctx context.Context, prefix string, now time.Time) (ProductCustomerKeyRecord, error) {
	row, err := sqlc.New().ProductCustomerKeyByPrefix(ctx, s.pool, prefix)
	if err != nil {
		return ProductCustomerKeyRecord{}, mapErr(err)
	}
	return productKeyFromPG(row, now), nil
}

func (s *PgStore) TouchProductCustomerKey(ctx context.Context, id string, now time.Time) error {
	if !validProductUUID(id) {
		return ErrInvalidArgument
	}
	return sqlc.New().ProductCustomerKeyTouch(ctx, s.pool, sqlc.ProductCustomerKeyTouchParams{ID: mustPgUUID(id), UsedAt: pgTime(now.Truncate(time.Microsecond)), TouchBefore: pgTime(now.Add(-api.ProductControlKeyLastUsedEverySecond * time.Second))})
}
