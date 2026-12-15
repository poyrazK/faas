package datamove

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/jackc/pgx/v5"
)

// usersSQL reads Supabase Auth users with their sign-in identities as JSON
// Lines, the shape `gregale auth import --from supabase` reads. Columns are
// picked out of to_jsonb so older and newer GoTrue schemas both work, and
// tokens and other secrets in auth.users are never read out.
const usersSQL = `
SELECT jsonb_build_object(
  'id', u->'id', 'email', u->'email', 'encrypted_password', u->'encrypted_password',
  'email_confirmed_at', u->'email_confirmed_at', 'phone', u->'phone', 'phone_confirmed_at', u->'phone_confirmed_at',
  'raw_user_meta_data', u->'raw_user_meta_data', 'raw_app_meta_data', u->'raw_app_meta_data',
  'is_anonymous', coalesce(u->'is_anonymous', 'false'::jsonb), 'deleted_at', u->'deleted_at', 'banned_until', u->'banned_until',
  'identities', %s
)::text
FROM (SELECT to_jsonb(x) u FROM auth.users x) s
ORDER BY u->>'created_at' NULLS LAST, u->>'id'`

// identitiesSQL lists a user's sign-in identities; provider_id replaced id
// as the provider's own key in 2023.
const identitiesSQL = `(
    SELECT coalesce(jsonb_agg(jsonb_build_object('provider', i->>'provider', 'provider_id', coalesce(i->>'provider_id', i->>'id'), 'email', i->'identity_data'->>'email')), '[]')
    FROM (SELECT to_jsonb(x) i FROM auth.identities x WHERE x.user_id::text = u->>'id') ids)`

// ExportUsers writes the source's Supabase Auth users to path (readable
// only by the user: it holds password hashes) and returns how many. A
// source without auth.users writes nothing and returns 0.
func ExportUsers(ctx context.Context, tx pgx.Tx, path string) (int, error) {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass('auth.users') IS NOT NULL`).Scan(&exists); err != nil || !exists {
		return 0, err
	}
	// A source without auth.identities exports users without them: the
	// table name must resolve when the query is planned.
	var identities bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass('auth.identities') IS NOT NULL`).Scan(&identities); err != nil {
		return 0, err
	}
	query := fmt.Sprintf(usersSQL, "'[]'::jsonb")
	if identities {
		query = fmt.Sprintf(usersSQL, identitiesSQL)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, fmt.Errorf("write the users file: %w", err)
	}
	n, err := writeUsers(ctx, tx, query, f)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return 0, err
	}
	return n, nil
}

func writeUsers(ctx context.Context, tx pgx.Tx, query string, w io.Writer) (int, error) {
	rows, err := tx.Query(ctx, query)
	if err != nil {
		return 0, fmt.Errorf("read auth.users: %w", err)
	}
	n := 0
	var line string
	_, err = pgx.ForEachRow(rows, []any{&line}, func() error {
		n++
		_, err := io.WriteString(w, line+"\n")
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("read auth.users: %w", err)
	}
	return n, nil
}
