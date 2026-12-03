// adr: 20261128195037
package state_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemEnvironmentTeardownPurgesSecretVersions(t *testing.T) {
	testEnvironmentTeardownPurgesSecretVersions(t, state.NewMemStore())
}

// ADR-20261128195037 §2.5: deleting an environment takes its retained sealed
// values with it, so a recreated environment cannot bring a leaked value back.
func testEnvironmentTeardownPurgesSecretVersions(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	account, project, app := environmentLifecycleFixture(t, store)
	env := lifecycleEnvironment(t, store, account, project, "staging")
	for _, hash := range []string{"h1", "h2"} {
		if err := store.UpsertAppSecretWithClassInScope(ctx, account.ID, app.ID, env.Slug, "LEAKED", "age1one", hash, "", []byte("ct-"+hash)); err != nil {
			t.Fatal(err)
		}
	}
	versions := store.(state.SecretVersionStore)
	if list, err := versions.ListAppSecretVersions(ctx, account.ID, app.ID, env.Slug, "LEAKED"); err != nil || len(list) == 0 {
		t.Fatalf("versions before teardown = %d, %v; want some", len(list), err)
	}
	if err := store.DeleteProjectEnvironment(ctx, account.ID, project.ID, env.Slug); err != nil {
		t.Fatal(err)
	}
	if list, err := versions.ListAppSecretVersions(ctx, account.ID, app.ID, env.Slug, "LEAKED"); err != nil || len(list) != 0 {
		t.Fatalf("versions after teardown = %d, %v; want 0", len(list), err)
	}
}
