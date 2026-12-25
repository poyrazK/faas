// Package readonlyrole checks the privilege contract of read-only database
// logins, the same on every managed PostgreSQL backend.
package readonlyrole

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/pipelineread"
)

// Querier is a connection or transaction on the customer database.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// AuthOwnerMarker is the role comment of the gregale_auth schema's owner.
const AuthOwnerMarker = "gregale:auth-owner:v1"

// authHelperSQL matches an ADR-1190 authorization helper for pg_proc p and
// pg_namespace n: a SECURITY DEFINER function that RLS policies and Data API
// logins call to read the caller's memberships and session. It must live in
// gregale_auth, be owned by that schema's marked auth owner, carry the helper
// marker, and be STABLE or IMMUTABLE SQL or PL/pgSQL. PostgreSQL runs such
// functions read-only (it rejects data-modifying statements in non-volatile
// SQL and PL/pgSQL), so executing one cannot give a read-only login writes.
const authHelperSQL = `(n.nspname = 'gregale_auth' AND p.proowner = n.nspowner
 AND COALESCE(shobj_description(n.nspowner, 'pg_authid'), '') = '` + AuthOwnerMarker + `'
 AND COALESCE(obj_description(p.oid, 'pg_proc'), '') = 'gregale:auth-helper:v1'
 AND p.provolatile IN ('s', 'i')
 AND p.prolang IN (SELECT oid FROM pg_language WHERE lanname IN ('sql', 'plpgsql')))`

// Verify returns ErrConflict unless the login role name can only read.
// Read-only is a privilege contract, not a client-overridable transaction setting.
// Reject observed direct, column, PUBLIC, function, and future-object write grants.
// These statements run against the external customer database, not Gregale's catalog.
// The one exception is an ADR-1190 authorization helper (authHelperSQL).
func Verify(ctx context.Context, db Querier, name string) error {
	var unsafe bool
	err := db.QueryRow(ctx, `SELECT
 EXISTS (SELECT 1 FROM pg_namespace n WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
 AND has_schema_privilege($1,n.oid,'CREATE'))
 OR EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema' AND
 ((c.relkind IN ('r','p','v','m','f') AND (has_table_privilege($1,c.oid,'INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
 OR has_any_column_privilege($1,c.oid,'INSERT,UPDATE,REFERENCES')))
 OR (c.relkind='S' AND has_sequence_privilege($1,c.oid,'USAGE,UPDATE'))))
 OR EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
 WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema' AND p.prosecdef AND has_function_privilege($1,p.oid,'EXECUTE')
 AND NOT (`+authHelperSQL+` OR `+pipelineread.TrustedReaderSQL+`))
 OR EXISTS (SELECT 1 FROM pg_default_acl d, LATERAL aclexplode(d.defaclacl) a
 WHERE a.grantee IN (0,(SELECT oid FROM pg_roles WHERE rolname=$1))
 AND ((d.defaclobjtype='r' AND a.privilege_type IN ('INSERT','UPDATE','DELETE','TRUNCATE','REFERENCES','TRIGGER'))
 OR (d.defaclobjtype='S' AND a.privilege_type IN ('USAGE','UPDATE'))))`, name, pipelineread.ReaderBodySHA256).Scan(&unsafe)
	if err != nil {
		return err
	}
	if unsafe {
		return managedpostgres.ErrConflict
	}
	return nil
}
