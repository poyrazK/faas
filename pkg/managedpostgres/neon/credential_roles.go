package neon

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/pipelineread"
)

const ownerLogin = "gregale_owner"

type credentialRole struct {
	connectionLimit                                                          int64
	name, schemaOwner, authOwner, marker, scope, database, legacy, bindingID string
	access                                                                   managedpostgres.CredentialAccess
	liveLegacyScope                                                          string
	// session marks a session login, whose connection limit is enforced on
	// an existing role too (ADR-20261110120000).
	session bool
	// customRoles are the declared custom roles the login receives
	// (ADR-20261116213000).
	customRoles []string
	// defaultCustomRole, one of customRoles, is the role the login starts
	// every session as; "" for none (amendment 2).
	defaultCustomRole string
}

type credentialRoleManager interface {
	Ensure(context.Context, managedpostgres.CredentialMaterial, credentialRole) error
	Revoke(context.Context, managedpostgres.CredentialMaterial, credentialRole) error
	RestrictInherited(context.Context, managedpostgres.CredentialMaterial, string) error
}

type sqlCredentialRoles struct {
	// Production always uses pgx.Connect. Tests supply an isolated database.
	connect func(context.Context, string) (*pgx.Conn, error)
}

func (p *Provider) credentialRole(request managedpostgres.CredentialRequest) credentialRole {
	ref, _ := parseResourceRef(request.ProviderResourceID)
	scope := sha256.Sum256([]byte(p.organizationID + "\x00" + request.ProviderResourceID + "\x00" + p.databaseName))
	owner := sha256.Sum256([]byte(p.organizationID + "\x00" + ref.projectID + "\x00" + p.databaseName))
	identity := sha256.Sum256([]byte("sql-v1\x00" + p.organizationID + "\x00" + request.ProviderResourceID + "\x00" + request.IdentityKey + "\x00" + string(request.Access)))
	prefix := "gregale_rt_"
	switch request.Access {
	case managedpostgres.CredentialReadOnly:
		prefix = "gregale_ro_"
	case managedpostgres.CredentialDataAPI:
		prefix = "gregale_api_"
	case managedpostgres.CredentialMigration:
		prefix = "gregale_mig_"
	case managedpostgres.CredentialAuth:
		prefix = "gregale_auth_"
	}
	connectionLimit := request.ConnectionLimit
	if request.Access == managedpostgres.CredentialSession && connectionLimit == 0 {
		// Session logins hold server connections directly; the role limit
		// keeps one binding from exhausting the compute (ADR-20261110120000).
		connectionLimit = api.SessionBindingConnectionLimit
	}
	return credentialRole{name: prefix + hex.EncodeToString(identity[:20]), schemaOwner: "gregale_schema_" + hex.EncodeToString(owner[:16]),
		connectionLimit: connectionLimit, session: request.Access == managedpostgres.CredentialSession,
		authOwner: "gregale_authowner_" + hex.EncodeToString(owner[:16]), scope: hex.EncodeToString(scope[:20]),
		marker:   "gregale:credential:v1:" + hex.EncodeToString(scope[:20]) + ":" + string(request.Access),
		database: p.databaseName, access: request.Access.Privileges(), legacy: p.roleName(request.ProviderResourceID, request.IdentityKey), bindingID: request.BindingID,
		customRoles: request.CustomRoles.Names(), defaultCustomRole: request.CustomRoleDefault}
}

func (m *sqlCredentialRoles) connection(ctx context.Context, material managedpostgres.CredentialMaterial) (*pgx.Conn, error) {
	dsn, err := ownerDSN(material)
	if err != nil {
		return nil, err
	}
	connect := m.connect
	if connect == nil {
		connect = pgx.Connect
	}
	return connect(ctx, dsn)
}

func credentialSQLError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, managedpostgres.ErrConflict):
		return managedpostgres.ErrConflict
	case errors.Is(err, managedpostgres.ErrInvalid):
		return managedpostgres.ErrInvalid
	default:
		return managedpostgres.ErrUnavailable
	}
}

// ownerSearchPath is the search_path of every session that runs control-plane
// SQL as a database's owner login. The tenant's migration login owns schema
// public, so with the default "$user", public an unqualified call such as
// hashtextextended($1, 0) resolves to a better-matching overload the tenant
// planted in public and runs it as the owner. pg_temp is listed last so the
// session's own temporary objects are not searched first either.
const ownerSearchPath = "pg_catalog,pg_temp"

// ownerQueryExecMode is pgx.QueryExecModeExec as a connection string value.
const ownerQueryExecMode = "exec"

// execStatements runs statements that take no parameters in one round trip
// (the simple protocol accepts several). Inside the caller's transaction the
// first failure aborts the rest, as running them one by one did.
func execStatements(ctx context.Context, tx pgx.Tx, statements ...string) error {
	if len(statements) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, strings.Join(statements, ";\n"))
	return err
}

// ownerDSN is probeDSN for an owner session, with search_path pinned to
// ownerSearchPath as a startup parameter (owner material always carries the
// direct endpoint, which accepts it). The session runs each statement in one
// round trip, without a prepare: an owner session is short and runs every
// statement about once, and on the platform's path to Neon each round trip
// costs ~19 ms (2026-11-29, bhs-1 to us-east-2).
func ownerDSN(material managedpostgres.CredentialMaterial) (string, error) {
	dsn, err := probeDSN(material)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return "", managedpostgres.ErrInvalid
	}
	query := u.Query()
	query.Set("search_path", ownerSearchPath)
	query.Set("default_query_exec_mode", ownerQueryExecMode)
	u.RawQuery = query.Encode()
	return u.String(), nil
}

// External PostgreSQL DDL cannot bind identifiers. All names are derived by
// this adapter and quoted with pgx.Identifier; passwords contain hex only.
func roleIdentifier(name string) string { return pgx.Identifier{name}.Sanitize() }

func (m *sqlCredentialRoles) Ensure(ctx context.Context, material managedpostgres.CredentialMaterial, role credentialRole) (err error) {
	defer func() { err = credentialSQLError(err) }()
	// Connecting starts the branch's compute when it is suspended, so it is
	// timed apart from the SQL.
	connectStarted := time.Now()
	conn, err := m.connection(ctx, material)
	managedpostgres.TimeStage(ctx, "role_connect", connectStarted)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Schema initialization and role creation are serialized across replicas.
	if _, err := tx.Exec(ctx, `SELECT pg_catalog.pg_advisory_xact_lock(pg_catalog.hashtextextended($1, 0))`, role.schemaOwner); err != nil {
		return err
	}
	if err := initializeCredentialSchema(ctx, tx, role); err != nil {
		return err
	}
	if role.access == managedpostgres.CredentialAuth {
		if err := ensureAuthOwner(ctx, tx, role); err != nil {
			return err
		}
	}
	info, err := credentialRoleInfo(ctx, tx, role.name)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		var entropy [32]byte
		if _, err := rand.Read(entropy[:]); err != nil {
			return err
		}
		password := "Ga!" + hex.EncodeToString(entropy[:])
		limit := int64(-1)
		if role.connectionLimit > 0 {
			limit = role.connectionLimit
		}
		if err := execStatements(ctx, tx,
			"CREATE ROLE "+roleIdentifier(role.name)+" LOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS CONNECTION LIMIT "+strconv.FormatInt(limit, 10)+" PASSWORD '"+password+"'",
			"COMMENT ON ROLE "+roleIdentifier(role.name)+" IS '"+role.marker+"'"); err != nil {
			return err
		}
		if role.access == managedpostgres.CredentialMigration {
			if _, err := tx.Exec(ctx, "GRANT "+roleIdentifier(role.schemaOwner)+" TO "+roleIdentifier(role.name)); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "ALTER ROLE "+roleIdentifier(role.name)+" SET role TO "+roleIdentifier(role.schemaOwner)); err != nil {
				return err
			}
		}
		if role.access == managedpostgres.CredentialDataAPI {
			if err := configureDataAPILogin(ctx, tx, role); err != nil {
				return err
			}
		}
		if role.access == managedpostgres.CredentialAuth {
			if err := configureAuthLogin(ctx, tx, role); err != nil {
				return err
			}
		}
		info, err = credentialRoleInfo(ctx, tx, role.name)
		if err != nil {
			return err
		}
	}
	if info.matchesLegacyDataAPI(role) {
		if err := configureDataAPILogin(ctx, tx, role); err != nil {
			return err
		}
		info, err = credentialRoleInfo(ctx, tx, role.name)
		if err != nil {
			return err
		}
	}
	if !info.matches(role) {
		return managedpostgres.ErrConflict
	}
	if role.session {
		if _, err := tx.Exec(ctx, "ALTER ROLE "+roleIdentifier(role.name)+" CONNECTION LIMIT "+strconv.FormatInt(role.connectionLimit, 10)); err != nil {
			return err
		}
	}
	if role.connectionLimit > 0 {
		var limit int64
		if err := tx.QueryRow(ctx, `SELECT rolconnlimit::bigint FROM pg_roles WHERE rolname=$1`, role.name).Scan(&limit); err != nil {
			return err
		}
		if limit != role.connectionLimit {
			return managedpostgres.ErrConflict
		}
	}
	if role.access == managedpostgres.CredentialReadWrite || role.access == managedpostgres.CredentialReadOnly {
		var unsafePrivileges bool
		if err := tx.QueryRow(ctx, `SELECT has_database_privilege($1, $2, 'CREATE') OR has_database_privilege($1, $2, 'TEMPORARY')
 OR has_schema_privilege($1, 'public', 'CREATE') OR EXISTS (SELECT 1 FROM pg_shdepend WHERE refclassid='pg_authid'::regclass
 AND refobjid=(SELECT oid FROM pg_roles WHERE rolname=$1) AND deptype='o')`, role.name, role.database).Scan(&unsafePrivileges); err != nil {
			return err
		}
		if unsafePrivileges {
			return managedpostgres.ErrConflict
		}
		name := roleIdentifier(role.name)
		owner := roleIdentifier(role.schemaOwner)
		queries := []string{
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
		if role.access == managedpostgres.CredentialReadOnly {
			queries = []string{
				"GRANT CONNECT ON DATABASE " + roleIdentifier(role.database) + " TO " + name,
				"GRANT USAGE ON SCHEMA public TO " + name,
				"GRANT SELECT ON ALL TABLES IN SCHEMA public TO " + name,
				"GRANT SELECT ON ALL SEQUENCES IN SCHEMA public TO " + name,
				"ALTER DEFAULT PRIVILEGES FOR ROLE " + owner + " IN SCHEMA public GRANT SELECT ON TABLES TO " + name,
				"ALTER DEFAULT PRIVILEGES FOR ROLE " + owner + " IN SCHEMA public GRANT SELECT ON SEQUENCES TO " + name,
			}
			if err := verifyReadOnlyRole(ctx, tx, role.name); err != nil {
				return err
			}
		}
		if err := execStatements(ctx, tx, queries...); err != nil {
			return err
		}
		if err := revokeCaptureTables(ctx, tx, role.name); err != nil {
			return err
		}
		// GRANT may emit only a warning when an older object's owner differs.
		// Never deliver a credential that silently lacks its promised data access.
		var missingPrivileges bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='public' AND NOT (c.relname = ANY($3)) AND
 ((c.relkind IN ('r','p','v','m','f') AND (NOT has_table_privilege($1,c.oid,'SELECT') OR
 (NOT $2 AND (NOT has_table_privilege($1,c.oid,'INSERT') OR NOT has_table_privilege($1,c.oid,'UPDATE') OR NOT has_table_privilege($1,c.oid,'DELETE')))))
 OR (c.relkind='S' AND (NOT has_sequence_privilege($1,c.oid,'SELECT') OR (NOT $2 AND NOT has_sequence_privilege($1,c.oid,'USAGE'))))))`, role.name, role.access == managedpostgres.CredentialReadOnly, captureTables).Scan(&missingPrivileges); err != nil {
			return err
		}
		if missingPrivileges {
			return managedpostgres.ErrConflict
		}
		if role.access == managedpostgres.CredentialReadOnly {
			if err := pipelineread.Grant(ctx, tx, role.name); err != nil {
				return managedpostgres.ErrConflict
			}
		}
	}
	if role.access == managedpostgres.CredentialDataAPI {
		if err := ensureDataAPICredential(ctx, tx, role); err != nil {
			return err
		}
		if err := prepareRefreshRotationCredential(ctx, tx, role); err != nil {
			return err
		}
		if err := prepareSQLDeadlineCredential(ctx, tx, role); err != nil {
			return err
		}
	}
	if role.access == managedpostgres.CredentialAuth {
		if err := verifyAuthCredential(ctx, tx, role); err != nil {
			return err
		}
	}
	// A database with live queries lets its live login read as this login.
	if err := grantLiveMembership(ctx, tx, role); err != nil {
		return err
	}
	if err := ensureLoginCustomRoles(ctx, tx, role); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Read-only is a privilege contract, not a client-overridable transaction setting.
// Reject observed direct, column, PUBLIC, function, and future-object write grants.
// These statements run against the external customer database, not Gregale's catalog.
// The one exception is an ADR-1190 authorization helper (authHelperSQL).
func verifyReadOnlyRole(ctx context.Context, tx pgx.Tx, name string) error {
	var unsafe bool
	err := tx.QueryRow(ctx, `SELECT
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

type sqlRoleInfo struct {
	login, superuser, createDB, createRole, replication, bypassRLS bool
	inherit, inheritedMembership                                   bool
	marker                                                         string
	memberships, configuration                                     []string
	// customMarkers are the markers of the custom roles (ADR-20261116213000)
	// the role is a member of; memberships leaves those roles out.
	customMarkers []string
	// customNames are those custom roles' names, in the same order.
	customNames []string
}

func credentialRoleInfo(ctx context.Context, tx pgx.Tx, name string) (sqlRoleInfo, error) {
	var info sqlRoleInfo
	err := tx.QueryRow(ctx, `SELECT rolcanlogin, rolsuper, rolcreatedb, rolcreaterole, rolreplication, rolbypassrls, rolinherit,
 COALESCE(shobj_description(r.oid, 'pg_authid'), ''), COALESCE(rolconfig, ARRAY[]::text[]),
 ARRAY(SELECT parent.rolname::text FROM pg_auth_members m JOIN pg_roles parent ON parent.oid = m.roleid WHERE m.member = r.oid
   AND COALESCE(shobj_description(parent.oid, 'pg_authid'), '') NOT LIKE 'gregale:custom-role:v1:%' ORDER BY parent.rolname),
 EXISTS (SELECT 1 FROM pg_auth_members m WHERE m.member=r.oid AND COALESCE((to_jsonb(m)->>'inherit_option')::boolean, false)),
 ARRAY(SELECT COALESCE(shobj_description(parent.oid, 'pg_authid'), '') FROM pg_auth_members m JOIN pg_roles parent ON parent.oid = m.roleid WHERE m.member = r.oid
   AND COALESCE(shobj_description(parent.oid, 'pg_authid'), '') LIKE 'gregale:custom-role:v1:%' ORDER BY parent.rolname),
 ARRAY(SELECT parent.rolname::text FROM pg_auth_members m JOIN pg_roles parent ON parent.oid = m.roleid WHERE m.member = r.oid
   AND COALESCE(shobj_description(parent.oid, 'pg_authid'), '') LIKE 'gregale:custom-role:v1:%' ORDER BY parent.rolname)
 FROM pg_roles r WHERE rolname = $1`, name).Scan(&info.login, &info.superuser, &info.createDB, &info.createRole, &info.replication, &info.bypassRLS,
		&info.inherit, &info.marker, &info.configuration, &info.memberships, &info.inheritedMembership, &info.customMarkers, &info.customNames)
	return info, err
}

func (i sqlRoleInfo) matches(role credentialRole) bool {
	if !i.login || i.superuser || i.createDB || i.createRole || i.replication || i.bypassRLS || i.inherit || i.inheritedMembership || i.marker != role.marker {
		return false
	}
	// Custom roles are SET-only memberships of this database's own roles,
	// and only for the access modes they can be granted to.
	for _, marker := range i.customMarkers {
		if marker != customRoleMarker(role.scope) || (role.access != managedpostgres.CredentialMigration && role.access != managedpostgres.CredentialReadWrite && role.access != managedpostgres.CredentialReadOnly) {
			return false
		}
	}
	if role.access == managedpostgres.CredentialMigration {
		return len(i.memberships) == 1 && i.memberships[0] == role.schemaOwner && len(i.configuration) == 1 && i.configuration[0] == "role="+role.schemaOwner
	}
	if role.access == managedpostgres.CredentialDataAPI {
		return len(i.memberships) == 0 && sameSettings(i.configuration, dataAPILoginSettings())
	}
	if role.access == managedpostgres.CredentialAuth {
		return len(i.memberships) == 1 && i.memberships[0] == role.authOwner && sameSettings(i.configuration, authLoginSettings(role))
	}
	// A runtime or read-only login may start as one of its custom roles
	// (amendment 2); Ensure and the custom-role apply keep that setting.
	return len(i.memberships) == 0 && (len(i.configuration) == 0 ||
		len(i.configuration) == 1 && i.defaultCustomRole() != "")
}

// defaultCustomRole is the custom role a login's only setting starts it as,
// or "" when that setting is not role=<one of its custom roles>.
func (i sqlRoleInfo) defaultCustomRole() string {
	if len(i.configuration) != 1 {
		return ""
	}
	name, ok := strings.CutPrefix(i.configuration[0], "role=")
	if !ok || !slices.Contains(i.customNames, name) {
		return ""
	}
	return name
}

// captureTables mirrors commit.CaptureTables: the Postgres change outbox
// (ADR-20261112140000) is readable and writable only by its owner and its
// relay, so an app login's "every public table" grant leaves it out.
var captureTables = []string{"gregale_outbox", "gregale_commit_binding", "gregale_changes_heads", "gregale_changes_row_lanes"}

func revokeCaptureTables(ctx context.Context, tx pgx.Tx, name string) error {
	for _, table := range captureTables {
		var present bool
		if err := tx.QueryRow(ctx, `SELECT to_regclass('public.' || quote_ident($1)) IS NOT NULL`, table).Scan(&present); err != nil {
			return err
		}
		if !present {
			continue
		}
		if _, err := tx.Exec(ctx, "REVOKE ALL ON public."+roleIdentifier(table)+" FROM "+roleIdentifier(name)); err != nil {
			return err
		}
	}
	return nil
}

func initializeCredentialSchema(ctx context.Context, tx pgx.Tx, role credentialRole) error {
	owner := roleIdentifier(role.schemaOwner)
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, role.schemaOwner).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if err := execStatements(ctx, tx,
			"CREATE ROLE "+owner+" NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS",
			"COMMENT ON ROLE "+owner+" IS 'gregale:schema-owner:v1'"); err != nil {
			return err
		}
	}
	info, err := credentialRoleInfo(ctx, tx, role.schemaOwner)
	if err != nil {
		return err
	}
	if info.login || info.superuser || info.createDB || info.createRole || info.replication || info.bypassRLS || info.inherit || len(info.memberships) != 0 || len(info.configuration) != 0 || info.marker != "gregale:schema-owner:v1" {
		return managedpostgres.ErrConflict
	}
	queries := []string{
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
	if err := execStatements(ctx, tx, queries...); err != nil {
		return err
	}
	// A pre-existing SECURITY DEFINER function exposed to PUBLIC would bypass
	// the intended runtime boundary. Reject it rather than modify customer code.
	var unsafeFunction bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace,
 LATERAL aclexplode(COALESCE(p.proacl, acldefault('f', p.proowner))) a
 WHERE n.nspname = 'public' AND p.prosecdef AND a.grantee = 0 AND a.privilege_type = 'EXECUTE')`).Scan(&unsafeFunction); err != nil {
		return err
	}
	if unsafeFunction {
		return managedpostgres.ErrConflict
	}
	return nil
}

func (m *sqlCredentialRoles) Revoke(ctx context.Context, material managedpostgres.CredentialMaterial, role credentialRole) (err error) {
	defer func() { err = credentialSQLError(err) }()
	conn, err := m.connection(ctx, material)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	if err := revokeCredentialRole(ctx, conn, role); err != nil {
		return err
	}
	if role.legacy != "" {
		legacy := role
		legacy.name = role.legacy
		legacy.marker = ""
		return revokeCredentialRole(ctx, conn, legacy)
	}
	return nil
}

func revokeCredentialRole(ctx context.Context, conn *pgx.Conn, role credentialRole) error {

	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_catalog.pg_advisory_xact_lock(pg_catalog.hashtextextended($1, 0))`, role.schemaOwner); err != nil {
		return err
	}
	info, err := credentialRoleInfo(ctx, tx, role.name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if role.marker != "" && info.marker != role.marker {
		return managedpostgres.ErrConflict
	}
	if _, err := tx.Exec(ctx, "ALTER ROLE "+roleIdentifier(role.name)+" NOLOGIN"); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if err := terminateCredentialSessions(ctx, conn, role.name); err != nil {
		return err
	}
	tx, err = conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_catalog.pg_advisory_xact_lock(pg_catalog.hashtextextended($1, 0))`, role.schemaOwner); err != nil {
		return err
	}
	var ownsObjects bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_shdepend WHERE refclassid = 'pg_authid'::regclass
 AND refobjid = (SELECT oid FROM pg_roles WHERE rolname = $1) AND deptype = 'o')`, role.name).Scan(&ownsObjects); err != nil {
		return err
	}
	if ownsObjects {
		return managedpostgres.ErrConflict
	}
	// PostgreSQL 16+ auto-grants ADMIN but not SET to a non-superuser
	// CREATEROLE owner. DROP OWNED requires SET membership. This grant is
	// confined to the guarded retirement transaction: DROP ROLE removes it,
	// and any failure rolls it back. Plain GRANT also supports PostgreSQL 14/15.
	if err := retireRefreshRotationMember(ctx, tx, role); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "GRANT "+roleIdentifier(role.name)+" TO CURRENT_USER"); err != nil {
		return err
	}
	// With object ownership excluded, DROP OWNED removes grants/default ACL
	// references only. No application table can be removed by credential rotation.
	if _, err := tx.Exec(ctx, "DROP OWNED BY "+roleIdentifier(role.name)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DROP ROLE "+roleIdentifier(role.name)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (m *sqlCredentialRoles) RestrictInherited(ctx context.Context, material managedpostgres.CredentialMaterial, scope string) (err error) {
	defer func() { err = credentialSQLError(err) }()
	conn, err := m.connection(ctx, material)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	// The live-query login (gregale_live_<scope>) is restricted too: a
	// restored or cloned branch must not keep the source's live login.
	rows, err := conn.Query(ctx, `SELECT rolname::text FROM pg_roles WHERE rolcanlogin
 AND rolname ~ '^gregale_(rt_|ro_|mig_|api_|auth_|live_)?[0-9a-f]{40}$'
 AND COALESCE(shobj_description(oid, 'pg_authid'), '') NOT LIKE $1
 AND COALESCE(shobj_description(oid, 'pg_authid'), '') <> $2`, "gregale:credential:v1:"+scope+":%", "gregale:live:v1:"+scope)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, name := range names {
		if !strings.HasPrefix(name, "gregale_") {
			return managedpostgres.ErrInvalid
		}
		if _, err := conn.Exec(ctx, "ALTER ROLE "+roleIdentifier(name)+" NOLOGIN"); err != nil {
			return err
		}
		if err := terminateCredentialSessions(ctx, conn, name); err != nil {
			return err
		}
	}
	return nil
}

func terminateCredentialSessions(ctx context.Context, conn *pgx.Conn, name string) error {
	var terminated bool
	if err := conn.QueryRow(ctx, `SELECT COALESCE(bool_and(pg_terminate_backend(pid)),true) FROM pg_stat_activity WHERE usename=$1 AND pid<>pg_backend_pid()`, name).Scan(&terminated); err != nil {
		return err
	}
	if !terminated {
		return managedpostgres.ErrUnavailable
	}
	return nil
}
