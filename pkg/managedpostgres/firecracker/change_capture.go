package firecracker

import (
	"context"
	"crypto/rand"
	"fmt"
	"regexp"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/pgscram"
)

// Row-change capture (ADR-20261112140000) on native databases. No customer or
// platform SQL session may create roles here, so the relay's login goes
// through schedd's admin batches and its verifier to pgproxyd; everything
// else is installed as the schema owner over an ordinary session.

var _ managedpostgres.ChangeCaptureProvider = (*Provider)(nil)

// captureIdentity starts the identity of the migration login a capture
// session runs with. Each session has a login of its own, so ending one never
// ends another on the same database.
const captureIdentity = "gregale-change-capture/"

// captureConnectionLimit is what the relay's login may hold, as on Neon.
const captureConnectionLimit = 4

var captureRolePattern = regexp.MustCompile(`^gregale_changes_[0-9a-f]{32}$`)

// captureTables mirrors commit.CaptureTables: the change outbox, which only
// its owner and the relay may use.
var captureTables = []string{"gregale_outbox", "gregale_commit_binding", "gregale_changes_heads", "gregale_changes_row_lanes"}

// WithChangeCapture implements managedpostgres.ChangeCaptureProvider.
func (p *Provider) WithChangeCapture(ctx context.Context, d managedpostgres.Database, run func(managedpostgres.CaptureSession) error) error {
	observed, err := p.Inspect(ctx, d.ProviderResourceID)
	if err != nil {
		return err
	}
	if observed.Status != managedpostgres.ProviderStatusReady || observed.DataResourceID != d.DataResourceID {
		return managedpostgres.ErrConflict
	}
	login := managedpostgres.CredentialRequest{ProviderResourceID: d.ProviderResourceID, IdentityKey: captureIdentity + uuid.NewString(), Access: managedpostgres.CredentialMigration}
	defer p.dropCaptureSession(context.WithoutCancel(ctx), login)
	material, err := p.IssueCredentials(ctx, login)
	if err != nil {
		return err
	}
	conn, err := p.connect(ctx, material)
	if err != nil {
		return managedpostgres.ErrUnavailable
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, `SELECT set_config('application_name', 'gregale-change-capture', false), set_config('search_path', 'pg_catalog', false),
 set_config('statement_timeout', '15000', false), set_config('lock_timeout', '2000', false), set_config('TimeZone', 'UTC', false)`); err != nil {
		return managedpostgres.ErrUnavailable
	}
	return run(managedpostgres.CaptureSession{Conn: conn, SchemaOwner: schemaOwner, Logins: captureLogins{provider: p, databaseID: d.ProviderResourceID}})
}

// dropCaptureSession ends a capture session's login and drops its role, which
// nothing else uses. When the drop fails, the login is already refused.
func (p *Provider) dropCaptureSession(ctx context.Context, login managedpostgres.CredentialRequest) {
	if p.RevokeCredentials(ctx, login) != nil {
		return
	}
	batch, err := dropLoginSQL(p.cfg.Database, credentialRoleName(login.ProviderResourceID, login.IdentityKey, login.Access))
	if err == nil {
		_ = p.admin(ctx, login.ProviderResourceID, batch)
	}
}

type captureLogins struct {
	provider   *Provider
	databaseID string
}

// SetCaptureLogin implements managedpostgres.CaptureLogins.
func (l captureLogins) SetCaptureLogin(ctx context.Context, role, password string) error {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	verifier, err := pgscram.NewVerifierWithSalt(password, salt, pgscram.DefaultIterations)
	if err != nil {
		return managedpostgres.ErrInvalid
	}
	batch, err := captureLoginSQL(l.provider.cfg.Database, role, verifier.String())
	if err != nil {
		return managedpostgres.ErrInvalid
	}
	if err := l.provider.admin(ctx, l.databaseID, batch); err != nil {
		return err
	}
	return l.provider.verifiers.Put(ctx, l.databaseID, role, verifier)
}

// DropCaptureLogin implements managedpostgres.CaptureLogins. The verifier
// goes first, so the proxy refuses the login before the role is gone.
func (l captureLogins) DropCaptureLogin(ctx context.Context, role string) error {
	batch, err := dropCaptureLoginSQL(l.provider.cfg.Database, role)
	if err != nil {
		return managedpostgres.ErrInvalid
	}
	if err := l.provider.verifiers.Delete(ctx, l.databaseID, role); err != nil {
		return err
	}
	return l.provider.admin(ctx, l.databaseID, batch)
}

// captureLoginSQL creates or re-keys the relay's login. A role of its name
// that can do more than log in is not the platform's and fails the batch.
func captureLoginSQL(database, role, verifier string) (string, error) {
	if !identifierPattern.MatchString(database) || !captureRolePattern.MatchString(role) || !verifierPattern.MatchString(verifier) {
		return "", fmt.Errorf("firecracker: invalid capture login parameters")
	}
	return fmt.Sprintf(`BEGIN;
SELECT pg_advisory_xact_lock(hashtextextended('gregale-credentials', 0));
DO $gregale$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%[1]s' AND (rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication OR rolbypassrls)) THEN
    RAISE EXCEPTION 'capture login has elevated attributes';
  ELSIF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%[1]s') THEN
    ALTER ROLE %[1]s WITH LOGIN NOINHERIT CONNECTION LIMIT %[4]d PASSWORD '%[2]s';
  ELSE
    CREATE ROLE %[1]s LOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS CONNECTION LIMIT %[4]d PASSWORD '%[2]s';
  END IF;
END $gregale$;
COMMIT;
\connect %[3]s
BEGIN;
SELECT pg_advisory_xact_lock(hashtextextended('gregale-credentials', 0));
GRANT CONNECT ON DATABASE %[3]s TO %[1]s;
COMMIT;
`, role, verifier, database, captureConnectionLimit), nil
}

// dropCaptureLoginSQL ends the relay's sessions and drops its login.
func dropCaptureLoginSQL(database, role string) (string, error) {
	if !identifierPattern.MatchString(database) || !captureRolePattern.MatchString(role) {
		return "", fmt.Errorf("firecracker: invalid capture login parameters")
	}
	return dropLoginSQL(database, role)
}

// dropLoginSQL ends a login's sessions and drops it. Anything it owns goes to
// the schema owner first, so DROP OWNED only removes its grants.
func dropLoginSQL(database, role string) (string, error) {
	if !identifierPattern.MatchString(database) || !captureRolePattern.MatchString(role) && !rolePattern.MatchString(role) {
		return "", fmt.Errorf("firecracker: invalid login to drop")
	}
	return fmt.Sprintf(`\connect %[2]s
BEGIN;
SELECT pg_advisory_xact_lock(hashtextextended('gregale-credentials', 0));
DO $gregale$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%[1]s') THEN
    ALTER ROLE %[1]s NOLOGIN;
    PERFORM pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = '%[1]s';
    REASSIGN OWNED BY %[1]s TO %[3]s;
    DROP OWNED BY %[1]s;
    DROP ROLE %[1]s;
  END IF;
END $gregale$;
COMMIT;
`, role, database, schemaOwner), nil
}

// revokeCaptureTablesSQL takes the change outbox back from a login that was
// just granted every table in public, so no app can read, forge or delete
// change events.
func revokeCaptureTablesSQL(role string) string {
	return fmt.Sprintf(`DO $gregale$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY %[2]s LOOP
    IF to_regclass('public.' || t) IS NOT NULL THEN
      EXECUTE format('REVOKE ALL ON public.%%I FROM %[1]s', t);
    END IF;
  END LOOP;
END $gregale$;
`, role, sqlTextArray(captureTables))
}
