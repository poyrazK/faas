package commit

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// QualifySchema checks the supported table contract before the managed relay
// writes delivery metadata. Views and tables without stable unique event IDs
// cannot provide the recovery boundary. This never installs or repairs DDL.
func QualifySchema(ctx context.Context, pool *pgxpool.Pool) error {
	return QualifySchemaVersion(ctx, pool, 1)
}

// QualifySchemaVersion requires the explicit routing upgrade for version 2 sources.
func QualifySchemaVersion(ctx context.Context, pool *pgxpool.Pool, version int) error {
	if version == 0 {
		version = 1
	}
	if version != 1 && version != 2 && version != 3 {
		return errors.New("commit: unsupported source contract")
	}
	if pool == nil {
		return errors.New("commit: outbox schema unavailable")
	}
	required := map[string]string{
		"event_id": "uuid", "event_type": "text", "payload": "jsonb", "created_at": "timestamptz",
		"accepted_at": "timestamptz", "receipt_id": "uuid", "invocation_id": "uuid", "operation_id": "uuid",
		"lease_token": "uuid", "lease_until": "timestamptz", "next_attempt_at": "timestamptz",
		"attempts": "int4", "blocked_code": "text",
	}
	if version == 3 {
		required["schema_version"] = "text"
		required["publication_acceptance_id"] = "int8"
	}
	if version == 2 {
		required["routing"] = "jsonb"
	}
	return qualifyOutboxTable(ctx, pool, "public.gregale_outbox", required)
}

const realtimeOutboxTable = "public.gregale_realtime_outbox"

// RealtimeOutboxInstalled checks for the optional sidecar before qualification.
func RealtimeOutboxInstalled(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	var installed bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, realtimeOutboxTable).Scan(&installed); err != nil {
		return false, qualificationQueryError(err, "commit: realtime outbox availability unknown")
	}
	return installed, nil
}

func QualifyRealtimeSchema(ctx context.Context, pool *pgxpool.Pool) error {
	return qualifyOutboxTable(ctx, pool, realtimeOutboxTable, map[string]string{
		"event_id": "uuid", "endpoint_id": "text", "channel": "text", "data": "bytea", "metadata": "jsonb",
		"created_at": "timestamptz", "published_at": "timestamptz", "sequence": "int8",
		"lease_token": "uuid", "lease_until": "timestamptz", "next_attempt_at": "timestamptz",
		"attempts": "int4", "blocked_code": "text",
	})
}

func qualifyOutboxTable(ctx context.Context, pool *pgxpool.Pool, table string, required map[string]string) error {
	if pool == nil {
		return errors.New("commit: outbox schema unavailable")
	}
	rows, err := pool.Query(ctx, `SELECT a.attname,t.typname FROM pg_attribute a
 JOIN pg_class c ON c.oid=a.attrelid JOIN pg_type t ON t.oid=a.atttypid
 WHERE c.oid=to_regclass($1) AND c.relkind='r' AND a.attnum>0 AND NOT a.attisdropped`, table)
	if err != nil {
		return qualificationQueryError(err, "commit: outbox schema unavailable")
	}
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			rows.Close()
			return qualificationQueryError(err, "commit: outbox schema unavailable")
		}
		if expected, ok := required[name]; ok {
			if expected != kind {
				rows.Close()
				return errors.New("commit: incompatible outbox column")
			}
			delete(required, name)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(required) > 0 {
		return qualificationQueryError(err, "commit: outbox schema incomplete")
	}
	var unique bool
	err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_constraint c JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attname='event_id'
 WHERE c.conrelid=to_regclass($1) AND c.contype='p' AND c.conkey=ARRAY[a.attnum]::smallint[])`, table).Scan(&unique)
	if err != nil || !unique {
		return qualificationQueryError(err, "commit: event ID primary key is required")
	}
	return nil
}

// QualifySource requires the database owner's fixed source binding. Another
// source, even using another credential or hostname for this database, must
// not claim its events. Installing and binding the schema is an owner action.
func QualifySource(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, sourceID string, captureID ...*string) error {
	var capture *string
	if len(captureID) > 0 {
		capture = captureID[0]
	}
	var matches bool
	err := db.QueryRow(ctx, `SELECT count(*)=1 AND COALESCE(bool_and(singleton AND source_id=$1::uuid
 AND ($2::text IS NULL OR COALESCE(to_jsonb(b)->>'changes_capture_id','')=$2)),false)
 FROM public.gregale_commit_binding b`, sourceID, capture).Scan(&matches)
	if err != nil || !matches {
		return qualificationQueryError(err, "commit: database source binding is not qualified")
	}
	return nil
}

func qualificationQueryError(err error, message string) error {
	if err != nil && errors.Is(connectionFailure(err), ErrConnectionTransport) {
		return ErrConnectionTransport
	}
	return errors.New(message)
}
