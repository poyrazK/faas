// adr: 20261116213000 — custom Postgres group roles, amendment 3.
package managedpostgres

import (
	"context"
	"errors"
	"slices"
	"strings"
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

// copyFixture declares windmill_user on the fixture's database and returns a
// ready copy of it that inherited the declaration as pending.
func copyFixture(t *testing.T, f *customRoleFixture, name string) Database {
	t.Helper()
	if _, err := f.roles.Save(context.Background(), SaveCustomRoleRequest{AccountID: f.database.AccountID, DatabaseID: f.database.ID, Name: "windmill_user",
		GrantedTo: []CredentialAccess{CredentialReadWrite}, DefaultFor: &[]CredentialAccess{CredentialReadWrite}}); err != nil && !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	input := postgresTestDatabaseOn(f.database, name, f.now, f.database)
	input.AccountID = f.database.AccountID
	copied := retirementReadyDatabase(t, f.store, input)
	roles, err := f.store.ListCustomRoles(context.Background(), copied.AccountID, copied.ID)
	if err != nil || len(roles) != 1 || roles[0].State != CustomRolePending {
		t.Fatalf("copy did not inherit: %+v %v", roles, err)
	}
	return copied
}

// A credential issued on a copy before the sweep runs still gets its custom
// roles: the copy's declaration is applied (adopting the carried-over roles)
// first. A failed apply leaves the credential path as before.
func TestCustomRoleGrantsAdoptACopyBeforeIssue(t *testing.T) {
	f := newCustomRoleServiceFixture(t)
	ctx := context.Background()
	copied := copyFixture(t, f, "restored")
	backend, err := f.roles.registry.Resolve(copied.BackendID, copied.BackendFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	calls := len(f.provider.applied)
	grants, defaultRole, err := customRoleGrants(ctx, f.store, backend, copied, CredentialReadWrite, time.Second)
	if err != nil || !slices.Equal(grants.Names(), []string{"windmill_user"}) || defaultRole != "windmill_user" {
		t.Fatalf("grants %q default %q: %v", grants, defaultRole, err)
	}
	if len(f.provider.applied) != calls+1 {
		t.Fatalf("issue applied %d times, want 1", len(f.provider.applied)-calls)
	}
	if roles, err := f.store.ListCustomRoles(ctx, copied.AccountID, copied.ID); err != nil || roles[0].State != CustomRoleReady {
		t.Fatalf("copy's declaration not settled: %+v %v", roles, err)
	}
	// Settled: no further apply.
	if _, _, err := customRoleGrants(ctx, f.store, backend, copied, CredentialReadWrite, time.Second); err != nil || len(f.provider.applied) != calls+1 {
		t.Fatalf("settled copy applied again: %v", err)
	}

	failing := copyFixture(t, f, "restored-two")
	f.provider.applyErr = ErrUnavailable
	grants, _, err = customRoleGrants(ctx, f.store, backend, failing, CredentialReadWrite, time.Second)
	if err != nil || !slices.Equal(grants.Names(), []string{"windmill_user"}) {
		t.Fatalf("failed adoption blocked the credential: %q %v", grants, err)
	}
	if roles, err := f.store.ListCustomRoles(ctx, failing.AccountID, failing.ID); err != nil || roles[0].State != CustomRolePending ||
		roles[0].LastError != "unavailable" || roles[0].AttemptCount != 1 || !roles[0].RetryAt.After(time.Now()) {
		t.Fatalf("failed adoption not recorded with the sweep's code and backoff: %+v %v", roles, err)
	}
	// Once tried, the declaration is the sweep's: credential issue no longer
	// waits on the provider for it.
	calls = len(f.provider.applied)
	if _, _, err := customRoleGrants(ctx, f.store, backend, failing, CredentialReadWrite, time.Second); err != nil || len(f.provider.applied) != calls {
		t.Fatalf("credential issue retried a backed-off declaration: %v", err)
	}
	if got := customRoleAdoptTimeout(20 * time.Second); got != 5*time.Second {
		t.Fatalf("adopt timeout %v, want a quarter of the provider timeout", got)
	}
}

// A copy whose backend cannot apply moves its rows back instead of holding
// the head of the sweep's queue, and a failed copy is not due.
func TestCustomRoleSweepBacksOffCopiesThatCannotApply(t *testing.T) {
	f := newCustomRoleServiceFixture(t)
	ctx := context.Background()
	stranded := copyFixture(t, f, "stranded")
	f.store.mu.Lock()
	database := f.store.databases[stranded.ID]
	database.BackendFingerprint = strings.Repeat("f", 64)
	f.store.databases[stranded.ID] = database
	f.store.mu.Unlock()
	f.now = f.now.Add(time.Hour)
	if err := f.roles.Sweep(ctx, 10); err == nil {
		t.Fatal("sweep hid the unresolvable backend")
	}
	roles, err := f.store.ListCustomRoles(ctx, stranded.AccountID, stranded.ID)
	// A resolve failure (a fingerprint rotating) backs off as usual, not for
	// the hours a backend without custom roles waits.
	if err != nil || roles[0].LastError != "backend_unavailable" || !roles[0].RetryAt.After(f.now) || !roles[0].RetryAt.Before(f.now.Add(customRoleBackendRetry)) {
		t.Fatalf("stranded copy not backed off: %+v %v", roles, err)
	}
	if customRolesDueAt(t, f.store, f.now, stranded.ID) {
		t.Fatal("stranded copy still due")
	}

	failed := copyFixture(t, f, "failed")
	f.store.mu.Lock()
	database = f.store.databases[failed.ID]
	database.State = StateFailed
	f.store.databases[failed.ID] = database
	f.store.mu.Unlock()
	if customRolesDueAt(t, f.store, f.now.Add(time.Hour), failed.ID) {
		t.Fatal("a failed copy's declarations are due")
	}
}

// Another member's copy of an org database inherits: the copy belongs to the
// caller and the source's organization.
func TestCustomRoleDeclarationsFollowOrgCopies(t *testing.T) {
	f := newCustomRoleServiceFixture(t)
	if _, err := f.save("windmill_user", false, []CredentialAccess{CredentialReadWrite}); err != nil {
		t.Fatal(err)
	}
	f.store.mu.Lock()
	source := f.store.databases[f.database.ID]
	source.OrgID = "org-1"
	f.store.databases[f.database.ID] = source
	member := postgresTestDatabaseOn(source, "member-copy", f.now, source)
	member.AccountID, member.OrgID = "account-b", "org-1"
	f.store.inheritCustomRolesLocked(member)
	outsider := postgresTestDatabaseOn(source, "outsider-copy", f.now, source)
	outsider.AccountID, outsider.OrgID = "account-c", "org-2"
	f.store.inheritCustomRolesLocked(outsider)
	inherited, foreign := len(f.store.customRoles[member.ID]), len(f.store.customRoles[outsider.ID])
	f.store.mu.Unlock()
	if inherited != 1 || foreign != 0 {
		t.Fatalf("org member copy inherited %d, other org %d; want 1 and 0", inherited, foreign)
	}
}

func customRolesDueAt(t *testing.T, roles CustomRoleStore, at time.Time, databaseID string) bool {
	t.Helper()
	due, err := roles.DueCustomRoleDatabases(context.Background(), 1000, at)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(due, func(item CustomRoleDatabase) bool { return item.DatabaseID == databaseID })
}

// A sweep that reaches a copy still provisioning defers it without an
// attempt, so the copy's first credential still adopts its declarations.
func TestCustomRoleNotReadyDeferralKeepsCopyAdoptable(t *testing.T) {
	f := newCustomRoleServiceFixture(t)
	ctx := context.Background()
	if _, err := f.save("windmill_user", false, []CredentialAccess{CredentialReadWrite}); err != nil {
		t.Fatal(err)
	}
	input := postgresTestDatabaseOn(f.database, "provisioning-copy", f.now, f.database)
	input.AccountID = f.database.AccountID
	copied, _, err := f.store.Reserve(ctx, input, 100)
	if err != nil || copied.State != StateProvisioning {
		t.Fatalf("reserve copy: %+v %v", copied, err)
	}
	for range 3 {
		f.now = f.now.Add(time.Hour)
		if err := f.roles.Sweep(ctx, 10); err != nil {
			t.Fatal(err)
		}
	}
	roles, err := f.store.ListCustomRoles(ctx, copied.AccountID, copied.ID)
	if err != nil || len(roles) != 1 || roles[0].LastError != customRoleNotReady || roles[0].AttemptCount != 0 {
		t.Fatalf("not-ready deferral counted as an attempt: %+v %v", roles, err)
	}
	f.store.mu.Lock()
	ready := f.store.databases[copied.ID]
	ready.State, ready.ProviderResourceID = StateReady, "provider-"+copied.ID
	f.store.databases[copied.ID] = ready
	f.store.mu.Unlock()
	backend, err := f.roles.registry.Resolve(ready.BackendID, ready.BackendFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	calls := len(f.provider.applied)
	if _, _, err := customRoleGrants(ctx, f.store, backend, ready, CredentialReadWrite, time.Second); err != nil || len(f.provider.applied) != calls+1 {
		t.Fatalf("first credential did not adopt the deferred copy: %v", err)
	}
}

// Cutover credentials on a restored target carry the custom roles the target
// inherited (restore --switch).
func TestCutoverCredentialsCarryTargetCustomRoles(t *testing.T) {
	ctx := context.Background()
	s, store, p, _, _, _, _, r := cutoverFixture(t)
	store.mu.Lock()
	target := store.databases[r.TargetDatabaseID]
	store.customRolesOf(target.ID)["windmill_user"] = CustomRole{AccountID: target.AccountID, DatabaseID: target.ID, Name: "windmill_user",
		GrantedTo: []CredentialAccess{CredentialReadWrite, CredentialMigration}, MemberOf: []string{}, State: CustomRoleReady, Revision: 1}
	store.mu.Unlock()
	c, err := s.Prepare(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if c, err = s.Reconcile(ctx, r.AccountID, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	if c.State != CutoverPrepared || p.lastIssueRequest.ProviderResourceID != "restored-provider" ||
		!slices.Equal(p.lastIssueRequest.CustomRoles.Names(), []string{"windmill_user"}) {
		t.Fatalf("cutover credential lacks the target's custom roles: %+v %+v", c.State, p.lastIssueRequest)
	}
}
