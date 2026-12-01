package neon

import (
	"context"
	"testing"
)

// A runtime login that started as a custom role no longer declared starts as
// itself again after Ensure, on the pipelined path as on the
// statement-by-statement one (ensureLoginCustomRoles with no custom roles).
func TestPipelinedEnsureResetsAnUndeclaredDefaultCustomRole(t *testing.T) {
	f := newCredentialFixture(t)
	ctx := context.Background()
	if !pipelinedEnsure(f.runtime) {
		t.Fatal("a runtime login without custom roles should take the pipelined path")
	}
	if err := f.manager.Ensure(ctx, f.material, f.runtime); err != nil {
		t.Fatal(err)
	}
	custom := "wm_reader"
	f.extraRoles = append(f.extraRoles, custom)
	executeSQL(t, f.admin, "CREATE ROLE "+roleIdentifier(custom)+" NOLOGIN")
	executeSQL(t, f.admin, "COMMENT ON ROLE "+roleIdentifier(custom)+" IS '"+customRoleMarker(f.runtime.scope)+"'")
	executeSQL(t, f.admin, "GRANT "+roleIdentifier(custom)+" TO "+roleIdentifier(f.runtime.name)+" WITH INHERIT FALSE, SET TRUE")
	executeSQL(t, f.admin, "ALTER ROLE "+roleIdentifier(f.runtime.name)+" SET role TO "+roleIdentifier(custom))
	if got := sessionRole(t, f.connect(t, f.runtime.name)); got != custom {
		t.Fatalf("setup: login starts as %q, want %q", got, custom)
	}
	if err := f.manager.Ensure(ctx, f.material, f.runtime); err != nil {
		t.Fatalf("re-ensure: %v", err)
	}
	if got := sessionRole(t, f.connect(t, f.runtime.name)); got != f.runtime.name {
		t.Fatalf("after Ensure the login starts as %q, want itself", got)
	}
}

// The pipelined path revokes the capture tables after the grants, in the
// same batch: a runtime login never keeps access to the change outbox, while
// the database's other tables stay granted.
func TestPipelinedEnsureRevokesCaptureTablesAfterGranting(t *testing.T) {
	f := newCredentialFixture(t)
	ctx := context.Background()
	if err := f.manager.Ensure(ctx, f.material, f.migration); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Ensure(ctx, f.material, f.runtime); err != nil {
		t.Fatal(err)
	}
	owner := roleIdentifier(f.runtime.schemaOwner)
	executeSQL(t, f.admin, "CREATE TABLE public.gregale_outbox (id bigint)")
	executeSQL(t, f.admin, "CREATE TABLE public.orders (id bigint)")
	executeSQL(t, f.admin, "ALTER TABLE public.gregale_outbox OWNER TO "+owner)
	executeSQL(t, f.admin, "ALTER TABLE public.orders OWNER TO "+owner)
	if err := f.manager.Ensure(ctx, f.material, f.runtime); err != nil {
		t.Fatalf("re-ensure: %v", err)
	}
	for table, want := range map[string]bool{"public.gregale_outbox": false, "public.orders": true} {
		var granted bool
		if err := f.admin.QueryRow(ctx, `SELECT has_table_privilege($1, $2, 'SELECT') OR has_table_privilege($1, $2, 'INSERT')`, f.runtime.name, table).Scan(&granted); err != nil {
			t.Fatal(err)
		}
		if granted != want {
			t.Errorf("%s: runtime login access %v, want %v", table, granted, want)
		}
	}
}
