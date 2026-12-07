package state

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

// The derive rule queries live on pgCore so the public edge's EdgeStore
// reads them without the whole PgStore (ADR-20261021092138).
var _ ObjectDeriveRuleStore = (*pgCore)(nil)
var _ ObjectDeriveReceiptReader = (*pgCore)(nil)

const objectDeriveRuleColumns = `id::text, account_id::text, app_id::text, bucket_id::text, name, pattern, route, source, allowed_values, max_bytes, managed_by, enabled, created_at, updated_at`

func scanObjectDeriveRule(row pgx.Row) (ObjectDeriveRule, error) {
	var r ObjectDeriveRule
	var values []byte
	if err := row.Scan(&r.ID, &r.AccountID, &r.AppID, &r.BucketID, &r.Name, &r.Pattern, &r.Route, &r.Source, &values, &r.MaxBytes, &r.ManagedBy, &r.Enabled, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return r, err
	}
	if len(values) > 0 {
		if err := json.Unmarshal(values, &r.Values); err != nil {
			return r, err
		}
		if len(r.Values) == 0 {
			r.Values = nil
		}
	}
	return r, nil
}

func listObjectDeriveRulesQ(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, accountID, appID, bucketID string) ([]ObjectDeriveRule, error) {
	rows, err := q.Query(ctx, `SELECT `+objectDeriveRuleColumns+` FROM object_derive_rules
WHERE account_id = $1 AND app_id = $2 AND bucket_id = $3 ORDER BY name`, mustPgUUID(accountID), mustPgUUID(appID), mustPgUUID(bucketID))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []ObjectDeriveRule{}
	for rows.Next() {
		r, err := scanObjectDeriveRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, mapErr(rows.Err())
}

func (s *pgCore) ListObjectDeriveRules(ctx context.Context, accountID, appID, bucketID string) ([]ObjectDeriveRule, error) {
	return listObjectDeriveRulesQ(ctx, s.pool, accountID, appID, bucketID)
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
	// The bucket row serializes replacements of one bucket's rules.
	var one int
	err = tx.QueryRow(ctx, `SELECT 1 FROM object_buckets WHERE id = $1 AND account_id = $2 AND app_id = $3 FOR UPDATE`,
		mustPgUUID(bucketID), mustPgUUID(accountID), mustPgUUID(appID)).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, mapErr(err)
	}
	current, err := listObjectDeriveRulesQ(ctx, tx, accountID, appID, bucketID)
	if err != nil {
		return nil, err
	}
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
		return nil, ErrConflict
	}
	keep := make([]string, 0, len(rules))
	for _, r := range rules {
		if old, ok := mine[r.Name]; ok {
			r.ID = old.ID
		}
		if r.ID == "" {
			return nil, ErrConflict
		}
		keep = append(keep, r.ID)
		values := []byte("{}")
		if len(r.Values) > 0 {
			if values, err = json.Marshal(r.Values); err != nil {
				return nil, err
			}
		}
		// Keep a replaced rule's ID: purge finds its renders by the ID in
		// their receipts.
		if _, err = tx.Exec(ctx, `INSERT INTO object_derive_rules
  (id, account_id, app_id, bucket_id, name, pattern, route, source, allowed_values, max_bytes, managed_by, enabled)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT (id) DO UPDATE SET pattern = EXCLUDED.pattern, route = EXCLUDED.route, source = EXCLUDED.source,
  allowed_values = EXCLUDED.allowed_values, max_bytes = EXCLUDED.max_bytes, enabled = EXCLUDED.enabled, updated_at = now()`,
			mustPgUUID(r.ID), mustPgUUID(accountID), mustPgUUID(appID), mustPgUUID(bucketID), r.Name, r.Pattern, r.Route, r.Source, values, r.MaxBytes, managedBy, r.Enabled); err != nil {
			return nil, mapErr(err)
		}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM object_derive_rules WHERE bucket_id = $1 AND managed_by = $2 AND NOT (id::text = ANY($3::text[]))`,
		mustPgUUID(bucketID), managedBy, keep); err != nil {
		return nil, mapErr(err)
	}
	out, err := listObjectDeriveRulesQ(ctx, tx, accountID, appID, bucketID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

func (s *pgCore) DeleteObjectDeriveRule(ctx context.Context, accountID, appID, bucketID, name string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM object_derive_rules WHERE account_id = $1 AND app_id = $2 AND bucket_id = $3 AND name = $4`,
		mustPgUUID(accountID), mustPgUUID(appID), mustPgUUID(bucketID), name)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *pgCore) ListObjectDeriveReceiptKeys(ctx context.Context, accountID, bucketID, subject string, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT object_key FROM object_upload_completions
WHERE bucket_id = $1 AND account_id = $2 AND subject_id = $3 AND status = 'completed' AND write_phase <> 'untracked'
GROUP BY object_key ORDER BY max(created_at) DESC, object_key LIMIT $4`, mustPgUUID(bucketID), mustPgUUID(accountID), subject, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, mapErr(rows.Err())
}
