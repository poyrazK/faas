// adr: 20261128195037
package state_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemConfigRestoreRecreatesRemovedSecret(t *testing.T) {
	testConfigRestoreRecreatesRemovedSecret(t, state.NewMemStore())
}

// ADR-20261128195037 §2.3: a rollback re-creates a sealed key removed since
// the revision from its retained ciphertext.
func testConfigRestoreRecreatesRemovedSecret(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	acct, err := store.CreateAccount(ctx, uuid.NewString()+"@restore.example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{ID: uuid.NewString(), AccountID: acct.ID, Slug: "restore-" + uuid.NewString()[:8], Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertAppSecretWithClassInScope(ctx, acct.ID, app.ID, "default", "Old_Key", "age1one", "h-old", "", []byte("ct-old")); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteAppSecretInScope(ctx, acct.ID, app.ID, "default", "Old_Key"); err != nil {
		t.Fatal(err)
	}
	history := store.(state.ConfigRevisionStore)
	restorer := store.(state.ConfigRestoreStore)
	variables, secrets, err := history.ConfigState(ctx, acct.ID, app.ID, "default")
	if err != nil {
		t.Fatal(err)
	}
	restore := state.ConfigRestore{
		Finish:            state.ConfigChangeFinish{AccountID: acct.ID, AppID: app.ID, Scope: "default", Source: state.ConfigSourceRollback, RestoredRevision: 1, Now: time.Now().UTC()},
		ExpectedVariables: variables, ExpectedSecrets: secrets,
		Secrets: []state.ConfigGuardSecret{{Key: "Old_Key", Existed: true, Ciphertext: []byte("ct-old"), Kid: "age1one", ValueHash: "h-old"}},
	}
	if _, err := restorer.ApplyConfigRestore(ctx, restore); err != nil {
		t.Fatalf("restore of a removed key = %v", err)
	}
	got, err := store.GetAppSecretInScope(ctx, acct.ID, app.ID, "default", "Old_Key")
	if err != nil || got == nil || got.ValueHash != "h-old" {
		t.Fatalf("restored secret = %+v, %v", got, err)
	}
}
