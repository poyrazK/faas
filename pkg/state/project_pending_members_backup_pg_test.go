//go:build !no_pg

package state_test

// adr: 20261219113705 — amendment 4, databases of pending members.

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state"
)

// A protected production's backup checks cover the databases its workloads
// serve from. A pending app outside the active release may still serve the
// legacy default scope; a released one never does.
func TestPgProtectedBackupsCoverPendingMembers(t *testing.T) {
	s, _, pool := pgWithPool(t)
	ctx := t.Context()
	f := newPendingCloneFixture(t, s)
	if _, err := s.UpdateProjectEnvironmentProtection(ctx, f.account.ID, f.project.ID, "production", true); err != nil {
		t.Fatal(err)
	}
	bind := func(app, scope string) string {
		t.Helper()
		database := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO managed_postgres_databases(id,account_id,name,region,postgres_major,service_class,availability,backend_id,backend_fingerprint)
			VALUES($1,$2,$3,'eu',17,'development','single_zone','test',$4)`, database, f.account.ID, app+"-"+scope, strings.Repeat("a", 64)); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO managed_postgres_bindings(id,account_id,database_id,app_id,scope,environment_key,access)
			VALUES($1,$2,$3,$4,$5,$6,'read_write')`, uuid.NewString(), f.account.ID, database, f.apps[app].ID, scope, "DATABASE_URL_"+strings.ToUpper(scope)); err != nil {
			t.Fatal(err)
		}
		return database
	}
	covered := func(database string) bool {
		t.Helper()
		var found bool
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var err error
			found, err = state.HasUnreviewedProtectedBackupConsumers(ctx, tx, database, []string{})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return found
	}
	legacy := bind("legacy", "default")
	for _, tc := range []struct {
		name, database string
		want           bool
	}{
		{"pending app serving the default scope", legacy, true},
		{"the same app's prepared production binding", bind("legacy", "production"), true},
		{"pending app serving the production scope", bind("web", "production"), true},
		{"default-scope binding of a pending app serving production", bind("web", "default"), false},
		{"released app", bind("api", "production"), true},
		{"default-scope binding of a released app", bind("api", "default"), false},
	} {
		if got := covered(tc.database); got != tc.want {
			t.Errorf("%s: covered = %v, want %v", tc.name, got, tc.want)
		}
	}
}
