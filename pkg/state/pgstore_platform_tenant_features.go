package state

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// pgFeaturesKnown reports keys missing from the account's catalog, and holds
// the present ones until the transaction ends so none is deleted meanwhile.
func pgFeaturesKnown(ctx context.Context, tx pgx.Tx, accountID string, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	known, err := sqlc.New().SharePlatformTenantFeatures(ctx, tx, sqlc.SharePlatformTenantFeaturesParams{
		AccountID: issueUUID(accountID), Keys: keys})
	if err != nil {
		return fmt.Errorf("check plan features: %w", err)
	}
	var missing []string
	for _, key := range keys {
		if !slices.Contains(known, key) {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return unknownFeatures(missing...)
	}
	return nil
}

// foreignKeyViolated names the foreign key err breaks, or "".
func foreignKeyViolated(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgerrcode.ForeignKeyViolation {
		return pgErr.ConstraintName
	}
	return ""
}

func featureFromRow(r sqlc.PlatformTenantFeature) PlatformTenantFeature {
	return PlatformTenantFeature{AccountID: issueID(r.AccountID), Key: r.Key, Name: r.Name,
		CreatedAt: r.CreatedAt.Time.UTC(), UpdatedAt: r.UpdatedAt.Time.UTC()}
}

func featureRouteFromRow(r sqlc.PlatformTenantFeatureRoute) PlatformTenantFeatureRoute {
	return PlatformTenantFeatureRoute{ID: issueID(r.ID), AccountID: issueID(r.AccountID), AppID: issueID(r.AppID),
		Method: r.Method, Path: r.Path, FeatureKey: r.FeatureKey, CreatedAt: r.CreatedAt.Time.UTC()}
}

func featureGrantFromRow(r sqlc.PlatformTenantFeatureGrant) PlatformTenantFeatureGrant {
	g := PlatformTenantFeatureGrant{AccountID: issueID(r.AccountID), TenantID: issueID(r.TenantID), FeatureKey: r.FeatureKey,
		GrantedBy: r.GrantedBy, CreatedAt: r.CreatedAt.Time.UTC()}
	if r.ExpiresAt.Valid {
		end := r.ExpiresAt.Time.UTC()
		g.ExpiresAt = &end
	}
	return g
}

func (s *PgStore) CreatePlatformTenantFeature(ctx context.Context, f PlatformTenantFeature) (PlatformTenantFeature, error) {
	if err := errors.Join(validateFeatureKey(f.Key), validateFeatureName(f.Name)); err != nil {
		return PlatformTenantFeature{}, err
	}
	var out PlatformTenantFeature
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q, account := sqlc.New(), issueUUID(f.AccountID)
		if _, err := q.LockAccountPlatformTenantFeatures(ctx, tx, account); err != nil {
			return err
		}
		count, err := q.CountPlatformTenantFeatures(ctx, tx, account)
		if err != nil {
			return err
		}
		row, err := q.InsertPlatformTenantFeature(ctx, tx, sqlc.InsertPlatformTenantFeatureParams{AccountID: account, Key: f.Key, Name: f.Name})
		if err != nil {
			return err
		}
		if count >= api.PlatformTenantFeaturesMax {
			return ErrPlatformTenantFeatureLimit
		}
		out = featureFromRow(row)
		return nil
	})
	return out, featureStoreError("create tenant feature", err)
}

// featureStoreError maps what the feature queries can fail with to the store
// errors, and wraps the rest.
func featureStoreError(op string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case uniqueViolation(err):
		return ErrConflict
	case errors.Is(err, ErrPlatformTenantFeatureLimit), errors.Is(err, ErrPlatformTenantFeatureRouteLimit),
		errors.Is(err, ErrPlatformTenantFeatureInUse), errors.Is(err, ErrPlatformTenantFeatureUnknown), errors.Is(err, ErrNotFound):
		return err
	}
	return fmt.Errorf("%s: %w", op, err)
}

func (s *PgStore) ListPlatformTenantFeatures(ctx context.Context, accountID string) ([]PlatformTenantFeature, error) {
	rows, err := sqlc.New().ListPlatformTenantFeatures(ctx, s.pool, issueUUID(accountID))
	if err != nil {
		return nil, fmt.Errorf("list tenant features: %w", err)
	}
	out := make([]PlatformTenantFeature, 0, len(rows))
	for _, r := range rows {
		out = append(out, featureFromRow(r))
	}
	return out, nil
}

func (s *PgStore) RenamePlatformTenantFeature(ctx context.Context, accountID, key, name string) (PlatformTenantFeature, error) {
	if err := validateFeatureName(name); err != nil {
		return PlatformTenantFeature{}, err
	}
	row, err := sqlc.New().RenamePlatformTenantFeature(ctx, s.pool, sqlc.RenamePlatformTenantFeatureParams{
		AccountID: issueUUID(accountID), Key: key, Name: name})
	if err != nil {
		return PlatformTenantFeature{}, featureStoreError("rename tenant feature", err)
	}
	return featureFromRow(row), nil
}

func (s *PgStore) DeletePlatformTenantFeature(ctx context.Context, accountID, key string) error {
	account := issueUUID(accountID)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		if _, err := q.LockPlatformTenantFeature(ctx, tx, sqlc.LockPlatformTenantFeatureParams{AccountID: account, Key: key}); err != nil {
			return err
		}
		// Its own statement: the lock may have waited for a plan or a route
		// that names the feature, and the lock's snapshot predates it.
		used, err := q.PlatformTenantFeatureInUse(ctx, tx, sqlc.PlatformTenantFeatureInUseParams{AccountID: account, Key: key})
		if err != nil {
			return err
		}
		if used {
			return ErrPlatformTenantFeatureInUse
		}
		return q.DeletePlatformTenantFeature(ctx, tx, sqlc.DeletePlatformTenantFeatureParams{AccountID: account, Key: key})
	})
	return featureStoreError("delete tenant feature", err)
}

func (s *PgStore) CreatePlatformTenantFeatureRoute(ctx context.Context, r PlatformTenantFeatureRoute) (PlatformTenantFeatureRoute, error) {
	if err := ValidatePlatformTenantFeatureRoute(r); err != nil {
		return PlatformTenantFeatureRoute{}, err
	}
	var out PlatformTenantFeatureRoute
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q, account, app := sqlc.New(), issueUUID(r.AccountID), issueUUID(r.AppID)
		if _, err := q.LockAppPlatformTenantFeatureRoutes(ctx, tx, sqlc.LockAppPlatformTenantFeatureRoutesParams{AppID: app, AccountID: account}); err != nil {
			return err
		}
		count, err := q.CountPlatformTenantFeatureRoutes(ctx, tx, app)
		if err != nil {
			return err
		}
		row, err := q.InsertPlatformTenantFeatureRoute(ctx, tx, sqlc.InsertPlatformTenantFeatureRouteParams{
			AccountID: account, AppID: app, Method: r.Method, Path: r.Path, FeatureKey: r.FeatureKey})
		if foreignKeyViolated(err) == "platform_tenant_feature_routes_feature_fkey" {
			return unknownFeatures(r.FeatureKey)
		}
		if err != nil {
			return err
		}
		if count >= api.PlatformTenantFeatureRoutesPerAppMax {
			return ErrPlatformTenantFeatureRouteLimit
		}
		out = featureRouteFromRow(row)
		return nil
	})
	return out, featureStoreError("create tenant feature route", err)
}

func (s *PgStore) ListPlatformTenantFeatureRoutes(ctx context.Context, appID string) ([]PlatformTenantFeatureRoute, error) {
	rows, err := sqlc.New().ListPlatformTenantFeatureRoutes(ctx, s.pool, issueUUID(appID))
	if err != nil {
		return nil, fmt.Errorf("list tenant feature routes: %w", err)
	}
	out := make([]PlatformTenantFeatureRoute, 0, len(rows))
	for _, r := range rows {
		out = append(out, featureRouteFromRow(r))
	}
	return out, nil
}

func (s *PgStore) DeletePlatformTenantFeatureRoute(ctx context.Context, accountID, appID, routeID string) error {
	n, err := sqlc.New().DeletePlatformTenantFeatureRoute(ctx, s.pool, sqlc.DeletePlatformTenantFeatureRouteParams{
		AccountID: issueUUID(accountID), AppID: issueUUID(appID), ID: issueUUID(routeID)})
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return featureStoreError("delete tenant feature route", err)
}

func (s *PgStore) GrantPlatformTenantFeature(ctx context.Context, g PlatformTenantFeatureGrant) (PlatformTenantFeatureGrant, error) {
	if err := validateFeatureGrant(g); err != nil {
		return PlatformTenantFeatureGrant{}, err
	}
	if !issueUUID(g.AccountID).Valid || !issueUUID(g.TenantID).Valid {
		return PlatformTenantFeatureGrant{}, ErrNotFound
	}
	row, err := sqlc.New().UpsertPlatformTenantFeatureGrant(ctx, s.pool, sqlc.UpsertPlatformTenantFeatureGrantParams{
		TenantID: issueUUID(g.TenantID), FeatureKey: g.FeatureKey, AccountID: issueUUID(g.AccountID),
		GrantedBy: g.GrantedBy, ExpiresAt: issueNullableTime(g.ExpiresAt)})
	switch foreignKeyViolated(err) {
	case "platform_tenant_feature_grants_tenant_fkey":
		return PlatformTenantFeatureGrant{}, ErrNotFound
	case "platform_tenant_feature_grants_feature_fkey":
		return PlatformTenantFeatureGrant{}, unknownFeatures(g.FeatureKey)
	}
	if err != nil {
		return PlatformTenantFeatureGrant{}, featureStoreError("grant tenant feature", err)
	}
	return featureGrantFromRow(row), nil
}

func (s *PgStore) ListPlatformTenantFeatureGrants(ctx context.Context, accountID, tenantID string) ([]PlatformTenantFeatureGrant, error) {
	rows, err := sqlc.New().ListPlatformTenantFeatureGrants(ctx, s.pool, sqlc.ListPlatformTenantFeatureGrantsParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID)})
	if err != nil {
		return nil, fmt.Errorf("list tenant feature grants: %w", err)
	}
	out := make([]PlatformTenantFeatureGrant, 0, len(rows))
	for _, r := range rows {
		out = append(out, featureGrantFromRow(r))
	}
	return out, nil
}

func (s *PgStore) RevokePlatformTenantFeature(ctx context.Context, accountID, tenantID, key string) error {
	n, err := sqlc.New().DeletePlatformTenantFeatureGrant(ctx, s.pool, sqlc.DeletePlatformTenantFeatureGrantParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID), FeatureKey: key})
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return featureStoreError("revoke tenant feature", err)
}

func (s *PgStore) PlatformTenantFeaturesAt(ctx context.Context, tenantID string, at time.Time) (PlatformTenantEffectiveFeatures, error) {
	row, err := sqlc.New().PlatformTenantEffectiveFeatures(ctx, s.pool, sqlc.PlatformTenantEffectiveFeaturesParams{
		At: issueTime(at), TenantID: issueUUID(tenantID)})
	if err != nil {
		return PlatformTenantEffectiveFeatures{}, featureStoreError("tenant features", err)
	}
	out := PlatformTenantEffectiveFeatures{AccountID: issueID(row.AccountID), Restricted: row.Restricted,
		Plan: row.PlanFeatures, Granted: row.Granted}
	if row.NextChange.Valid {
		next := row.NextChange.Time.UTC()
		out.NextChange = &next
	}
	return out, nil
}
