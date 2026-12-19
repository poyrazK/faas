// adr: 20261116213000 — custom Postgres group roles, amendment 3.
package managedpostgres

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

// A copy inherits its source's live declarations as pending rows, in both
// stores, and a deleted copy's rows are never due.
func TestCustomRoleDeclarationsFollowCopies(t *testing.T) {
	for _, kind := range []string{"memory", "postgres"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
			store, _, _, root := retirementFixture(t, kind, now.Add(-3*time.Hour))
			roles, ok := store.(CustomRoleStore)
			if !ok {
				t.Fatalf("%T has no custom roles", store)
			}
			declare := func(role CustomRole) {
				t.Helper()
				role.AccountID, role.DatabaseID = root.AccountID, root.ID
				if _, err := roles.SaveCustomRole(ctx, role, CustomRolesMax, now.Add(-2*time.Hour)); err != nil {
					t.Fatalf("declare %s: %v", role.Name, err)
				}
			}
			declare(CustomRole{Name: "windmill_user", GrantedTo: []CredentialAccess{CredentialReadWrite}})
			declare(CustomRole{Name: "windmill_admin", BypassRLS: true, GrantedTo: []CredentialAccess{CredentialReadWrite},
				MemberOf: []string{"windmill_user"}, DefaultFor: []CredentialAccess{CredentialReadWrite}})
			declare(CustomRole{Name: "retired", GrantedTo: []CredentialAccess{CredentialReadOnly}})
			if _, err := roles.DeleteCustomRole(ctx, root.AccountID, root.ID, "retired", now.Add(-2*time.Hour)); err != nil {
				t.Fatal(err)
			}
			source, err := roles.ListCustomRoles(ctx, root.AccountID, root.ID)
			if err != nil {
				t.Fatal(err)
			}

			input := postgresTestDatabase(root.AccountID, "restored", now.Add(-time.Hour))
			input.BackendID, input.BackendFingerprint = root.BackendID, root.BackendFingerprint
			input.RestoreSourceDatabaseID, input.RestoreSourceResourceID, input.RestorePointInTime = root.ID, root.ProviderResourceID, input.CreatedAt
			copied, _, err := store.Reserve(ctx, input, 100)
			if err != nil {
				t.Fatal(err)
			}
			inherited, err := roles.ListCustomRoles(ctx, copied.AccountID, copied.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(inherited) != 2 {
				t.Fatalf("copy inherited %+v, want the two live declarations", inherited)
			}
			for _, role := range inherited {
				i := slices.IndexFunc(source, func(r CustomRole) bool { return r.Name == role.Name })
				if i < 0 || role.State != CustomRolePending || role.Revision != 1 || role.AttemptCount != 0 || role.LastError != "" ||
					role.BypassRLS != source[i].BypassRLS || !slices.Equal(role.GrantedTo, source[i].GrantedTo) ||
					!slices.Equal(role.MemberOf, source[i].MemberOf) || !slices.Equal(role.DefaultFor, source[i].DefaultFor) {
					t.Fatalf("inherited %+v from %+v", role, source)
				}
			}
			if got := customRolesDueFor(t, roles, copied.ID); !got {
				t.Fatal("the copy's declarations are not due for the sweep")
			}

			// A database without a restore source starts with none.
			fresh, _, err := store.Reserve(ctx, postgresTestDatabaseOn(root, "fresh", now), 100)
			if err != nil {
				t.Fatal(err)
			}
			if none, err := roles.ListCustomRoles(ctx, fresh.AccountID, fresh.ID); err != nil || len(none) != 0 {
				t.Fatalf("new database inherited %+v %v", none, err)
			}

			// A deleted copy keeps its rows, but they are never due.
			ready := retirementReadyDatabase(t, store, postgresTestDatabaseOn(root, "branch", now.Add(-time.Hour), root))
			retirementDelete(t, store, ready, now.Add(-30*time.Minute), true)
			if customRolesDueFor(t, roles, ready.ID) {
				t.Fatal("a deleted copy's declarations are due")
			}
		})
	}
}

// postgresTestDatabaseOn is a database on root's backend, restored from
// source when one is given.
func postgresTestDatabaseOn(root Database, name string, at time.Time, source ...Database) Database {
	input := postgresTestDatabase(root.AccountID, name, at)
	input.BackendID, input.BackendFingerprint = root.BackendID, root.BackendFingerprint
	if len(source) > 0 {
		input.RestoreSourceDatabaseID, input.RestoreSourceResourceID, input.RestorePointInTime = source[0].ID, source[0].ProviderResourceID, at
	}
	return input
}

// customRolesDueFor asks after the wall clock: the catalog trigger stamps
// retry_at with the database's clock.
func customRolesDueFor(t *testing.T, roles CustomRoleStore, databaseID string) bool {
	t.Helper()
	due, err := roles.DueCustomRoleDatabases(context.Background(), 1000, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(due, func(item CustomRoleDatabase) bool { return item.DatabaseID == databaseID })
}

// The sweep settles a copy the customer view hides, such as a restore drill's
// copy: its inherited rows would otherwise stay due on every sweep.
func TestCustomRoleSweepSettlesHiddenCopies(t *testing.T) {
	f := newCustomRoleServiceFixture(t)
	ctx := context.Background()
	if _, err := f.save("windmill_user", false, []CredentialAccess{CredentialReadWrite}); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte("drill-copy")).String()
	input := postgresTestDatabaseOn(f.database, restoreDrillCopyName(id), f.now, f.database)
	input.ID, input.AccountID = id, f.database.AccountID
	drill := retirementReadyDatabase(t, f.store, input)
	if !isRestoreDrillDatabase(drill) {
		t.Fatalf("not a drill copy: %+v", drill)
	}
	if _, err := customerDatabase(ctx, f.store, drill.AccountID, drill.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("drill copy is customer visible: %v", err)
	}
	calls := len(f.provider.applied)
	f.now = f.now.Add(time.Hour)
	if err := f.roles.Sweep(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if len(f.provider.applied) != calls+1 || len(f.provider.applied[calls]) != 1 || f.provider.applied[calls][0].Name != "windmill_user" {
		t.Fatalf("sweep applied %+v", f.provider.applied[calls:])
	}
	roles, err := f.store.ListCustomRoles(ctx, drill.AccountID, drill.ID)
	if err != nil || len(roles) != 1 || roles[0].State != CustomRoleReady {
		t.Fatalf("drill copy's declaration did not settle: %+v %v", roles, err)
	}
}
