// adr: 465 — the cutover probe accepts the logins Ensure makes.
package neon

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/managedpostgres/credentialprobe"
	"github.com/onebox-faas/faas/pkg/managedpostgres/pgerrors"
)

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
	var major int
	if err := migration.QueryRow(ctx, `SELECT current_setting('server_version_num')::int / 10000`).Scan(&major); err != nil {
		t.Fatal(err)
	}
	if err := credentialprobe.VerifyCredentialConn(ctx, migration, credentialprobe.Migration, major); err != nil {
		t.Fatalf("the migration login Ensure made failed the cutover probe: %v", err)
	}
	runtime := f.connect(t, f.runtime.name)
	if err := credentialprobe.VerifyCredentialConn(ctx, runtime, credentialprobe.ReadWrite, major); err != nil {
		t.Fatalf("the runtime login Ensure made failed the cutover probe: %v", err)
	}
	// TEMPORARY stays the migration login's alone.
	executeSQL(t, f.admin, "GRANT TEMPORARY ON DATABASE "+roleIdentifier(f.config.Database)+" TO "+roleIdentifier(f.runtime.name))
	if err := credentialprobe.VerifyCredentialConn(ctx, runtime, credentialprobe.ReadWrite, major); !errors.Is(err, pgerrors.ErrConflict) {
		t.Fatalf("runtime login with TEMPORARY passed the cutover probe: %v", err)
	}
	// A membership beyond the schema owner still fails a migration login.
	executeSQL(t, f.admin, "GRANT "+roleIdentifier(f.runtime.name)+" TO "+roleIdentifier(f.migration.name))
	if err := credentialprobe.VerifyCredentialConn(ctx, migration, credentialprobe.Migration, major); !errors.Is(err, pgerrors.ErrConflict) {
		t.Fatalf("migration login with an extra membership passed the cutover probe: %v", err)
	}
}
