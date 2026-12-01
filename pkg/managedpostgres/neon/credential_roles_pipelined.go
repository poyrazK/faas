package neon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

// The SQL below is shared by Ensure's two paths, so the pipelined one cannot
// drift from the statement-by-statement one.

const schemaOwnerMarker = "gregale:schema-owner:v1"

// unsafeFunctionSQL: a SECURITY DEFINER function in public that PUBLIC may
// execute would bypass the runtime boundary.
const unsafeFunctionSQL = `SELECT EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace,
 LATERAL aclexplode(COALESCE(p.proacl, acldefault('f', p.proowner))) a
 WHERE n.nspname = 'public' AND p.prosecdef AND a.grantee = 0 AND a.privilege_type = 'EXECUTE')`

// unsafePrivilegesSQL: a runtime or read-only login ($1) must not create in
// the database ($2) or schema public, nor own objects.
const unsafePrivilegesSQL = `SELECT has_database_privilege($1, $2, 'CREATE') OR has_database_privilege($1, $2, 'TEMPORARY')
 OR has_schema_privilege($1, 'public', 'CREATE') OR EXISTS (SELECT 1 FROM pg_shdepend WHERE refclassid='pg_authid'::regclass
 AND refobjid=(SELECT oid FROM pg_roles WHERE rolname=$1) AND deptype='o')`

// missingPrivilegesSQL: GRANT may only warn when an older object's owner
// differs; a login ($1, read-only when $2) must never silently lack its
// promised access to public's objects other than the capture tables ($3).
const missingPrivilegesSQL = `SELECT EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='public' AND NOT (c.relname = ANY($3)) AND
 ((c.relkind IN ('r','p','v','m','f') AND (NOT has_table_privilege($1,c.oid,'SELECT') OR
 (NOT $2 AND (NOT has_table_privilege($1,c.oid,'INSERT') OR NOT has_table_privilege($1,c.oid,'UPDATE') OR NOT has_table_privilege($1,c.oid,'DELETE')))))
 OR (c.relkind='S' AND (NOT has_sequence_privilege($1,c.oid,'SELECT') OR (NOT $2 AND NOT has_sequence_privilege($1,c.oid,'USAGE'))))))`

const connectionLimitSQL = `SELECT rolconnlimit::bigint FROM pg_roles WHERE rolname=$1`

const advisoryLockSQL = `SELECT pg_catalog.pg_advisory_xact_lock(pg_catalog.hashtextextended($1, 0))`

func (i sqlRoleInfo) isSchemaOwner() bool {
	return !i.login && !i.superuser && !i.createDB && !i.createRole && !i.replication && !i.bypassRLS && !i.inherit &&
		len(i.memberships) == 0 && len(i.configuration) == 0 && i.marker == schemaOwnerMarker
}

func createSchemaOwnerStatements(role credentialRole) []string {
	owner := roleIdentifier(role.schemaOwner)
	return []string{
		"CREATE ROLE " + owner + " NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS",
		"COMMENT ON ROLE " + owner + " IS '" + schemaOwnerMarker + "'",
	}
}

func schemaStatements(role credentialRole) []string {
	owner := roleIdentifier(role.schemaOwner)
	return []string{
		"GRANT " + owner + " TO CURRENT_USER",
		// TEMPORARY lets migrations use pg_temp helpers (Windmill's
		// migrations define pg_temp functions). Only the migration login is a
		// member of the owner; runtime logins stay without it
		// (ADR-20261116213000, amendment 1).
		"GRANT CONNECT, CREATE, TEMPORARY ON DATABASE " + roleIdentifier(role.database) + " TO " + owner,
		"ALTER SCHEMA public OWNER TO " + owner,
		"REVOKE CREATE ON SCHEMA public FROM PUBLIC",
		"REVOKE CREATE, TEMPORARY ON DATABASE " + roleIdentifier(role.database) + " FROM PUBLIC",
		"ALTER DEFAULT PRIVILEGES FOR ROLE " + owner + " REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC",
		"ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC",
	}
}

// createLoginStatements creates the login with a fresh password; a migration
// login also becomes a member of the schema owner and starts every session as
// it.
func createLoginStatements(role credentialRole) ([]string, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return nil, err
	}
	password := "Ga!" + hex.EncodeToString(entropy[:])
	limit := int64(-1)
	if role.connectionLimit > 0 {
		limit = role.connectionLimit
	}
	name := roleIdentifier(role.name)
	statements := []string{
		"CREATE ROLE " + name + " LOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS CONNECTION LIMIT " + strconv.FormatInt(limit, 10) + " PASSWORD '" + password + "'",
		"COMMENT ON ROLE " + name + " IS '" + role.marker + "'",
	}
	if role.access == managedpostgres.CredentialMigration {
		statements = append(statements,
			"GRANT "+roleIdentifier(role.schemaOwner)+" TO "+name,
			"ALTER ROLE "+name+" SET role TO "+roleIdentifier(role.schemaOwner))
	}
	return statements, nil
}

func sessionLimitStatement(role credentialRole) string {
	return "ALTER ROLE " + roleIdentifier(role.name) + " CONNECTION LIMIT " + strconv.FormatInt(role.connectionLimit, 10)
}

func runtimeGrantStatements(role credentialRole) []string {
	name := roleIdentifier(role.name)
	owner := roleIdentifier(role.schemaOwner)
	return []string{
		"GRANT CONNECT ON DATABASE " + roleIdentifier(role.database) + " TO " + name,
		"GRANT USAGE ON SCHEMA public TO " + name,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO " + name,
		"GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO " + name,
		"ALTER DEFAULT PRIVILEGES FOR ROLE " + owner + " IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO " + name,
		"ALTER DEFAULT PRIVILEGES FOR ROLE " + owner + " IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO " + name,
		// PUBLIC has no EXECUTE on the owner's functions (initializeCredentialSchema),
		// so the app's own login gets it on those in public: an app calls the
		// functions its migrations made (ADR-20261123112326).
		"GRANT EXECUTE ON ALL ROUTINES IN SCHEMA public TO " + name,
		"ALTER DEFAULT PRIVILEGES FOR ROLE " + owner + " IN SCHEMA public GRANT EXECUTE ON FUNCTIONS TO " + name,
	}
}

func revokeCaptureTableStatement(table, name string) string {
	return "REVOKE ALL ON public." + roleIdentifier(table) + " FROM " + roleIdentifier(name)
}

// revokeCaptureTablesStatement revokes the login's access to every capture
// table that exists when it runs. The pipelined path runs it after the
// grants in the same batch, so a capture table created after Ensure's first
// round trip is not left granted (commit.InstallChanges does not take the
// schema owner's lock).
func revokeCaptureTablesStatement(name string) string {
	tables := make([]string, len(captureTables))
	for i, table := range captureTables {
		tables[i] = sqlLiteral(table)
	}
	return "DO $gregale$ DECLARE t text; BEGIN FOREACH t IN ARRAY ARRAY[" + strings.Join(tables, ", ") + "]::text[] LOOP " +
		"IF to_regclass('public.' || quote_ident(t)) IS NOT NULL THEN " +
		"EXECUTE format('REVOKE ALL ON public.%I FROM %I', t, " + sqlLiteral(name) + "); END IF; END LOOP; END $gregale$"
}

// sqlLiteral quotes an adapter-derived name as a string literal
// (standard_conforming_strings is on in every supported PostgreSQL).
func sqlLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// pipelinedEnsure reports whether Ensure takes the pipelined path: migration
// and runtime (including session) logins without custom roles, the logins an
// environment branch's database links make. Other logins keep the
// statement-by-statement path.
func pipelinedEnsure(role credentialRole) bool {
	return (role.access == managedpostgres.CredentialMigration || role.access == managedpostgres.CredentialReadWrite) &&
		len(role.customRoles) == 0 && role.defaultCustomRole == ""
}

// ensurePipelined is Ensure for a pipelinedEnsure login in three round trips
// after connecting, not ~20 (each ~19 ms to Neon from the platform, on an
// environment branch's critical path twice). The first reads, under the
// schema owner's lock, everything the writes depend on; the second makes the
// writes and runs every check after them; the third commits. A check that
// fails returns before the commit, and closing the connection rolls the
// transaction back, so the outcome matches checking before each write.
func ensurePipelined(ctx context.Context, conn *pgx.Conn, role credentialRole) error {
	state, err := readEnsureState(ctx, conn, role)
	if err != nil {
		return fmt.Errorf("neon: ensure login: read state: %w", err)
	}
	if err := checkEnsureState(role, state); err != nil {
		return err
	}
	writes, err := ensureWrites(role, state)
	if err != nil {
		return fmt.Errorf("neon: ensure login: prepare writes: %w", err)
	}
	if err := writeAndVerify(ctx, conn, role, writes); err != nil {
		return err
	}
	tag, err := conn.Exec(ctx, "COMMIT")
	if err != nil {
		return fmt.Errorf("neon: ensure login: commit: %w", err)
	}
	// An aborted transaction answers COMMIT with ROLLBACK and no error.
	if tag.String() != "COMMIT" {
		return fmt.Errorf("neon: ensure login: commit answered %q: %w", tag.String(), managedpostgres.ErrUnavailable)
	}
	return nil
}

// ensureState is what the first round trip reads.
type ensureState struct {
	owner, login, live       sqlRoleInfo
	ownerExists, loginExists bool
	liveExists               bool
	serverVersion            int
}

func readEnsureState(ctx context.Context, conn *pgx.Conn, role credentialRole) (ensureState, error) {
	var state ensureState
	batch := &pgx.Batch{}
	batch.Queue("BEGIN")
	// Schema initialization and role creation are serialized across replicas.
	batch.Queue(advisoryLockSQL, role.schemaOwner)
	batch.Queue(credentialRoleInfoSQL, role.schemaOwner)
	batch.Queue(credentialRoleInfoSQL, role.name)
	batch.Queue(credentialRoleInfoSQL, liveLogin(role).name)
	batch.Queue(`SELECT current_setting('server_version_num')::int`)
	results := conn.SendBatch(ctx, batch)
	defer func() { _ = results.Close() }()
	for range 2 {
		if _, err := results.Exec(); err != nil {
			return state, err
		}
	}
	var err error
	for _, read := range []struct {
		info   *sqlRoleInfo
		exists *bool
	}{{&state.owner, &state.ownerExists}, {&state.login, &state.loginExists}, {&state.live, &state.liveExists}} {
		*read.info, err = scanCredentialRoleInfo(results.QueryRow())
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return state, err
		}
		*read.exists = err == nil
	}
	if err := results.QueryRow().Scan(&state.serverVersion); err != nil {
		return state, err
	}
	return state, results.Close()
}

// checkEnsureState runs the checks the statement-by-statement path makes
// before writing: an existing schema owner, login or live login must be the
// adapter's own.
func checkEnsureState(role credentialRole, state ensureState) error {
	if state.ownerExists && !state.owner.isSchemaOwner() {
		return managedpostgres.ErrConflict
	}
	if state.loginExists && !state.login.matches(role) {
		return managedpostgres.ErrConflict
	}
	if role.access == managedpostgres.CredentialReadWrite && state.liveExists && state.live.marker != liveLogin(role).marker {
		return managedpostgres.ErrConflict
	}
	return nil
}

func ensureWrites(role credentialRole, state ensureState) ([]string, error) {
	var writes []string
	if !state.ownerExists {
		writes = append(writes, createSchemaOwnerStatements(role)...)
	}
	writes = append(writes, schemaStatements(role)...)
	if !state.loginExists {
		create, err := createLoginStatements(role)
		if err != nil {
			return nil, err
		}
		writes = append(writes, create...)
	}
	if role.session {
		writes = append(writes, sessionLimitStatement(role))
	}
	if role.access != managedpostgres.CredentialReadWrite {
		return writes, nil
	}
	writes = append(writes, runtimeGrantStatements(role)...)
	writes = append(writes, revokeCaptureTablesStatement(role.name))
	// A database with live queries lets its live login read as this login.
	if state.liveExists {
		writes = append(writes, liveSetGrantStatement(role.name, liveLogin(role).name, state.serverVersion))
	}
	// A login that started as a custom role no longer declared starts as
	// itself again (ensureLoginCustomRoles with no custom roles).
	if state.loginExists && state.login.defaultCustomRole() != "" {
		writes = append(writes, "ALTER ROLE "+roleIdentifier(role.name)+" RESET role")
	}
	return writes, nil
}

// writeAndVerify sends the writes and then the checks in one round trip.
func writeAndVerify(ctx context.Context, conn *pgx.Conn, role credentialRole, writes []string) error {
	runtime := role.access == managedpostgres.CredentialReadWrite
	batch := &pgx.Batch{}
	for _, statement := range writes {
		batch.Queue(statement)
	}
	batch.Queue(credentialRoleInfoSQL, role.schemaOwner)
	batch.Queue(unsafeFunctionSQL)
	batch.Queue(credentialRoleInfoSQL, role.name)
	if role.connectionLimit > 0 {
		batch.Queue(connectionLimitSQL, role.name)
	}
	if runtime {
		batch.Queue(unsafePrivilegesSQL, role.name, role.database)
		batch.Queue(missingPrivilegesSQL, role.name, false, captureTables)
	}
	results := conn.SendBatch(ctx, batch)
	defer func() { _ = results.Close() }()
	for i := range writes {
		if _, err := results.Exec(); err != nil {
			return fmt.Errorf("neon: ensure login: write %d: %w", i+1, err)
		}
	}
	owner, err := scanCredentialRoleInfo(results.QueryRow())
	if err != nil {
		return fmt.Errorf("neon: ensure login: check schema owner: %w", err)
	}
	var unsafeFunction bool
	if err := results.QueryRow().Scan(&unsafeFunction); err != nil {
		return fmt.Errorf("neon: ensure login: check public definers: %w", err)
	}
	login, err := scanCredentialRoleInfo(results.QueryRow())
	if err != nil {
		return fmt.Errorf("neon: ensure login: check login: %w", err)
	}
	if !owner.isSchemaOwner() || unsafeFunction || !login.matches(role) {
		return managedpostgres.ErrConflict
	}
	if role.connectionLimit > 0 {
		var limit int64
		if err := results.QueryRow().Scan(&limit); err != nil {
			return fmt.Errorf("neon: ensure login: check connection limit: %w", err)
		}
		if limit != role.connectionLimit {
			return managedpostgres.ErrConflict
		}
	}
	if runtime {
		var unsafePrivileges, missingPrivileges bool
		if err := results.QueryRow().Scan(&unsafePrivileges); err != nil {
			return fmt.Errorf("neon: ensure login: check unsafe privileges: %w", err)
		}
		if err := results.QueryRow().Scan(&missingPrivileges); err != nil {
			return fmt.Errorf("neon: ensure login: check missing privileges: %w", err)
		}
		if unsafePrivileges || missingPrivileges {
			return managedpostgres.ErrConflict
		}
	}
	if err := results.Close(); err != nil {
		return fmt.Errorf("neon: ensure login: write and check: %w", err)
	}
	return nil
}
