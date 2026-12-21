// adr: 465 — the cutover probe accepts the logins Ensure makes.
package neon

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/managedpostgres/credentialprobe"
	probesql "github.com/onebox-faas/faas/pkg/managedpostgres/credentialprobe/sqlc"
	"github.com/onebox-faas/faas/pkg/managedpostgres/pgerrors"
)

// cutoverProbe runs the cutover probe's checks on a connection open as the
// login, as VerifyCredentialSQL does over its TLS connection (the fixture
// has none).
func cutoverProbe(t *testing.T, conn *pgx.Conn, access credentialprobe.Access) error {
	t.Helper()
	ctx := context.Background()
	var major int
	if err := conn.QueryRow(ctx, `SELECT current_setting('server_version_num')::int / 10000`).Scan(&major); err != nil {
		t.Fatal(err)
	}
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	row, err := probesql.New().ProbeManagedPostgresCredential(ctx, tx, credentialprobe.QueryParams(access))
	if err != nil {
		t.Fatal(err)
	}
	return credentialprobe.CheckProbe(row, conn.Config().User, conn.Config().Database, access, major)
}

// The probe's capture tables are the ones Ensure revokes.
func TestCutoverProbeCaptureTablesMatchEnsure(t *testing.T) {
	if !slices.Equal(credentialprobe.CaptureTables, captureTables) {
		t.Fatalf("probe capture tables %v differ from Ensure's %v", credentialprobe.CaptureTables, captureTables)
	}
}

// A database switch verifies every staged login of the target with the
// cutover probe. The probe and Ensure were tested apart, so a migration login
// holding its schema owner's TEMPORARY (ADR-20261116213000 amendment 1)
// failed every switch on production (2026-12-17). This runs the probe on the
// logins Ensure itself makes.
func TestEnsuredLoginsPassTheCutoverProbe(t *testing.T) {
	f := newCredentialFixture(t)
	ctx := context.Background()
	if err := f.manager.Ensure(ctx, f.material, f.migration); err != nil {
		t.Fatal(err)
	}
	migration := f.connect(t, f.migration.name)
	// A migration that uses a pg_temp helper, as Windmill's do, and leaves a
	// table and a sequence behind for the probe's privilege checks.
	executeSQL(t, migration, `CREATE FUNCTION pg_temp.cutover_probe_helper() RETURNS integer LANGUAGE sql AS 'SELECT 1';
 CREATE TABLE public.cutover_probe (id bigint GENERATED ALWAYS AS IDENTITY, value text)`)
	if err := f.manager.Ensure(ctx, f.material, f.runtime); err != nil {
		t.Fatal(err)
	}
	if err := cutoverProbe(t, migration, credentialprobe.Migration); err != nil {
		t.Fatalf("the migration login Ensure made failed the cutover probe: %v", err)
	}
	runtime := f.connect(t, f.runtime.name)
	if err := cutoverProbe(t, runtime, credentialprobe.ReadWrite); err != nil {
		t.Fatalf("the runtime login Ensure made failed the cutover probe: %v", err)
	}
	// TEMPORARY stays the migration login's alone.
	executeSQL(t, f.admin, "GRANT TEMPORARY ON DATABASE "+roleIdentifier(f.config.Database)+" TO "+roleIdentifier(f.runtime.name))
	if err := cutoverProbe(t, runtime, credentialprobe.ReadWrite); !errors.Is(err, pgerrors.ErrConflict) {
		t.Fatalf("runtime login with TEMPORARY passed the cutover probe: %v", err)
	}
	// A membership beyond the schema owner still fails a migration login.
	executeSQL(t, f.admin, "GRANT "+roleIdentifier(f.runtime.name)+" TO "+roleIdentifier(f.migration.name))
	if err := cutoverProbe(t, migration, credentialprobe.Migration); !errors.Is(err, pgerrors.ErrConflict) {
		t.Fatalf("migration login with an extra membership passed the cutover probe: %v", err)
	}
}

// The change outbox's capture tables are revoked from every app login
// (commit.CaptureTables, revokeCaptureTablesStatement). The probe must not
// demand access to them, and must refuse a runtime login that has it.
func TestCutoverProbeLeavesCaptureTablesToTheirOwner(t *testing.T) {
	f := newCredentialFixture(t)
	ctx := context.Background()
	if err := f.manager.Ensure(ctx, f.material, f.migration); err != nil {
		t.Fatal(err)
	}
	migration := f.connect(t, f.migration.name)
	executeSQL(t, migration, `CREATE TABLE public.orders (id bigint PRIMARY KEY);
 CREATE TABLE public.gregale_outbox (event_id uuid PRIMARY KEY)`)
	for _, role := range []credentialRole{f.runtime, f.readonly} {
		if err := f.manager.Ensure(ctx, f.material, role); err != nil {
			t.Fatal(err)
		}
	}
	runtime := f.connect(t, f.runtime.name)
	if err := cutoverProbe(t, runtime, credentialprobe.ReadWrite); err != nil {
		t.Fatalf("runtime login without capture-table access failed the cutover probe: %v", err)
	}
	if err := cutoverProbe(t, f.connect(t, f.readonly.name), credentialprobe.ReadOnly); err != nil {
		t.Fatalf("read-only login without capture-table access failed the cutover probe: %v", err)
	}
	if err := cutoverProbe(t, migration, credentialprobe.Migration); err != nil {
		t.Fatalf("migration login failed the cutover probe beside capture tables: %v", err)
	}
	executeSQL(t, f.admin, "GRANT SELECT ON public.gregale_outbox TO "+roleIdentifier(f.runtime.name))
	if err := cutoverProbe(t, runtime, credentialprobe.ReadWrite); !errors.Is(err, pgerrors.ErrConflict) {
		t.Fatalf("runtime login that can read the outbox passed the cutover probe: %v", err)
	}
}

// Custom roles (ADR-20261116213000) are SET-only memberships of the
// database's own marked roles, and a read_write login may start as one
// (amendment 2), BYPASSRLS included. Ensure accepts these logins, so the
// cutover probe must too; a role of another scope still fails.
func TestCutoverProbeAcceptsCustomRoleLogins(t *testing.T) {
	f := newCustomRoleFixture(t)
	ctx := context.Background()
	for _, role := range []credentialRole{f.migration, f.runtime, f.readonly} {
		if err := f.manager.Ensure(ctx, f.material, role); err != nil {
			t.Fatal(err)
		}
	}
	roles := f.windmillRoles()
	roles[1].DefaultFor = []managedpostgres.CredentialAccess{managedpostgres.CredentialReadWrite}
	if err := f.apply(t, roles); err != nil {
		t.Fatal(err)
	}
	migration := f.connect(t, f.migration.name)
	executeSQL(t, migration, `CREATE TABLE audit (id bigserial PRIMARY KEY, username text NOT NULL)`)
	executeSQL(t, migration, `ALTER TABLE audit ENABLE ROW LEVEL SECURITY`)
	executeSQL(t, migration, `GRANT ALL ON audit TO `+f.wmUser+`, `+f.wmAdmin)
	executeSQL(t, migration, `GRANT ALL ON SEQUENCE audit_id_seq TO `+f.wmUser+`, `+f.wmAdmin)
	// Re-issue, as a switch's staged login is issued after the roles exist.
	f.runtime.customRoles = []string{f.wmAdmin, f.wmUser}
	f.runtime.defaultCustomRole = f.wmAdmin
	if err := f.manager.Ensure(ctx, f.material, f.runtime); err != nil {
		t.Fatal(err)
	}
	runtime := f.connect(t, f.runtime.name)
	if got := sessionRole(t, runtime); got != f.wmAdmin {
		t.Fatalf("read_write login starts as %q, want %q", got, f.wmAdmin)
	}
	for _, tc := range []struct {
		name   string
		conn   *pgx.Conn
		access credentialprobe.Access
	}{
		{"migration", migration, credentialprobe.Migration},
		{"read_write as its default role", runtime, credentialprobe.ReadWrite},
		{"read_only", f.connect(t, f.readonly.name), credentialprobe.ReadOnly},
	} {
		if err := cutoverProbe(t, tc.conn, tc.access); err != nil {
			t.Fatalf("%s login with custom roles failed the cutover probe: %v", tc.name, err)
		}
	}
	// The allowance is narrow: an inherited or ADMIN membership, or an
	// effective role with a cluster attribute, still fails.
	name := roleIdentifier(f.runtime.name)
	for _, drift := range []struct{ name, grant, revoke string }{
		{"inherited membership", "REVOKE " + f.wmUser + " FROM " + name + "; GRANT " + f.wmUser + " TO " + name + " WITH INHERIT TRUE",
			"REVOKE " + f.wmUser + " FROM " + name + "; GRANT " + f.wmUser + " TO " + name + " WITH INHERIT FALSE, SET TRUE"},
		{"admin membership", "GRANT " + f.wmUser + " TO " + name + " WITH ADMIN OPTION", "REVOKE ADMIN OPTION FOR " + f.wmUser + " FROM " + name},
		{"effective role CREATEDB", "ALTER ROLE " + f.wmAdmin + " CREATEDB", "ALTER ROLE " + f.wmAdmin + " NOCREATEDB"},
	} {
		executeSQL(t, f.admin, drift.grant)
		if err := cutoverProbe(t, runtime, credentialprobe.ReadWrite); !errors.Is(err, pgerrors.ErrConflict) {
			t.Fatalf("%s passed the cutover probe: %v", drift.name, err)
		}
		executeSQL(t, f.admin, drift.revoke)
		if err := cutoverProbe(t, runtime, credentialprobe.ReadWrite); err != nil {
			t.Fatalf("after undoing %s the cutover probe failed: %v", drift.name, err)
		}
	}
	// A role marked for another database is not this login's to hold.
	executeSQL(t, f.admin, `CREATE ROLE `+f.wmExtra+` NOLOGIN; COMMENT ON ROLE `+f.wmExtra+` IS '`+customRoleMarker("0000000000000000000000000000000000000000")+`'; GRANT `+f.wmExtra+` TO `+roleIdentifier(f.runtime.name))
	if err := cutoverProbe(t, runtime, credentialprobe.ReadWrite); !errors.Is(err, pgerrors.ErrConflict) {
		t.Fatalf("login holding another database's custom role passed the cutover probe: %v", err)
	}
}
