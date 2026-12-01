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
