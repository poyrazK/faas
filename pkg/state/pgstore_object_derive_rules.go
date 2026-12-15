package state

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// The derive rule queries live on pgCore so the public edge's EdgeStore
// reads them without the whole PgStore (ADR-20261021092138). The SQL is in
// object_derive_rule_queries.sql.
var _ ObjectDeriveRuleStore = (*pgCore)(nil)
var _ ObjectDeriveReceiptReader = (*pgCore)(nil)

func objectDeriveRuleFromRow(row sqlc.ListObjectDeriveRulesRow) (ObjectDeriveRule, error) {
	r := ObjectDeriveRule{
		ID: row.ID, AccountID: row.AccountID, AppID: row.AppID, BucketID: row.BucketID, Name: row.Name, Pattern: row.Pattern,
		Route: row.Route, Source: row.Source, MaxBytes: row.MaxBytes, ManagedBy: row.ManagedBy, Enabled: row.Enabled,
		CreatedAt: timeFromPgtype(row.CreatedAt), UpdatedAt: timeFromPgtype(row.UpdatedAt),
	}
	if len(row.AllowedValues) > 0 {
		if err := json.Unmarshal(row.AllowedValues, &r.Values); err != nil {
			return r, err
		}
		if len(r.Values) == 0 {
			r.Values = nil
		}
	}
	return r, nil
}

func listObjectDeriveRules(ctx context.Context, db sqlc.DBTX, accountID, appID, bucketID string) ([]ObjectDeriveRule, error) {
	rows, err := sqlc.New().ListObjectDeriveRules(ctx, db, sqlc.ListObjectDeriveRulesParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), BucketID: mustPgUUID(bucketID),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ObjectDeriveRule, 0, len(rows))
	for _, row := range rows {
		r, err := objectDeriveRuleFromRow(row)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (s *pgCore) ListObjectDeriveRules(ctx context.Context, accountID, appID, bucketID string) ([]ObjectDeriveRule, error) {
	return listObjectDeriveRules(ctx, s.pool, accountID, appID, bucketID)
}

func (s *pgCore) ReplaceObjectDeriveRules(ctx context.Context, accountID, appID, bucketID, managedBy string, rules []ObjectDeriveRule) ([]ObjectDeriveRule, error) {
	if !validObjectDeriveOwner(managedBy) {
		return nil, ErrConflict
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := sqlc.New()
	_, err = q.LockObjectBucketForDeriveRules(ctx, tx, sqlc.LockObjectBucketForDeriveRulesParams{
		BucketID: mustPgUUID(bucketID), AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, mapErr(err)
	}
	current, err := listObjectDeriveRules(ctx, tx, accountID, appID, bucketID)
	if err != nil {
		return nil, err
	}
	keep, err := upsertObjectDeriveRules(ctx, tx, q, current, accountID, appID, bucketID, managedBy, rules)
	if err != nil {
		return nil, err
	}
	if err := q.DeleteObjectDeriveRulesNotKept(ctx, tx, sqlc.DeleteObjectDeriveRulesNotKeptParams{
		BucketID: mustPgUUID(bucketID), ManagedBy: managedBy, Keep: keep,
	}); err != nil {
		return nil, mapErr(err)
	}
	out, err := listObjectDeriveRules(ctx, tx, accountID, appID, bucketID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// upsertObjectDeriveRules writes one owner's rules over current, keeping a
// replaced rule's ID, and returns the IDs it kept.
func upsertObjectDeriveRules(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, current []ObjectDeriveRule, accountID, appID, bucketID, managedBy string, rules []ObjectDeriveRule) ([]pgtype.UUID, error) {
	others := map[string]bool{}
	mine := map[string]ObjectDeriveRule{}
	for _, r := range current {
		if r.ManagedBy == managedBy {
			mine[r.Name] = r
		} else {
			others[r.Name] = true
		}
	}
	for _, r := range rules {
		if others[r.Name] {
			return nil, ErrObjectDeriveRuleClash
		}
	}
	if len(others)+len(rules) > api.MaxObjectDeriveRulesPerBucket {
		return nil, ErrObjectDeriveRuleLimit
	}
	keep := make([]pgtype.UUID, 0, len(rules))
	for _, r := range rules {
		if old, ok := mine[r.Name]; ok {
			r.ID = old.ID
		}
		id := mustPgUUID(r.ID)
		if !id.Valid {
			return nil, ErrConflict
		}
		keep = append(keep, id)
		values := []byte("{}")
		if len(r.Values) > 0 {
			var err error
			if values, err = json.Marshal(r.Values); err != nil {
				return nil, err
			}
		}
		if err := q.UpsertObjectDeriveRule(ctx, tx, sqlc.UpsertObjectDeriveRuleParams{
			ID: id, AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), BucketID: mustPgUUID(bucketID), Name: r.Name,
			Pattern: r.Pattern, Route: r.Route, Source: r.Source, AllowedValues: values, MaxBytes: r.MaxBytes, ManagedBy: managedBy, Enabled: r.Enabled,
		}); err != nil {
			return nil, mapErr(err)
		}
	}
	return keep, nil
}

func (s *pgCore) DeleteObjectDeriveRule(ctx context.Context, accountID, appID, bucketID, name string) error {
	n, err := sqlc.New().DeleteObjectDeriveRule(ctx, s.pool, sqlc.DeleteObjectDeriveRuleParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), BucketID: mustPgUUID(bucketID), Name: name,
	})
	if err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *pgCore) ListObjectDeriveReceipts(ctx context.Context, accountID, bucketID, subject, afterKey string, limit int) ([]ObjectDeriveReceipt, error) {
	if limit <= 0 {
		return []ObjectDeriveReceipt{}, nil
	}
	rows, err := sqlc.New().ListObjectDeriveReceipts(ctx, s.pool, sqlc.ListObjectDeriveReceiptsParams{
		BucketID: mustPgUUID(bucketID), AccountID: mustPgUUID(accountID), SubjectID: subject, AfterKey: afterKey, RowLimit: int32(min(limit, 1<<20)),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ObjectDeriveReceipt, 0, len(rows))
	for _, row := range rows {
		out = append(out, ObjectDeriveReceipt{Key: row.ObjectKey, ETag: row.Etag})
	}
	return out, nil
}

var _ ObjectDeriveRenderRuleReader = (*pgCore)(nil)

func (s *pgCore) ListRenderableObjectDeriveRules(ctx context.Context, accountID, appID, bucketID string) ([]ObjectDeriveRule, error) {
	rows, err := sqlc.New().ListRenderableObjectDeriveRules(ctx, s.pool, sqlc.ListRenderableObjectDeriveRulesParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), BucketID: mustPgUUID(bucketID),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ObjectDeriveRule, 0, len(rows))
	for _, row := range rows {
		if !api.Plan(row.AccountPlan).TriggersAllowed() {
			return []ObjectDeriveRule{}, nil
		}
		r, err := objectDeriveRuleFromRow(sqlc.ListObjectDeriveRulesRow{ID: row.ID, AccountID: row.AccountID, AppID: row.AppID, BucketID: row.BucketID,
			Name: row.Name, Pattern: row.Pattern, Route: row.Route, Source: row.Source, AllowedValues: row.AllowedValues, MaxBytes: row.MaxBytes,
			ManagedBy: row.ManagedBy, Enabled: row.Enabled, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt})
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}
