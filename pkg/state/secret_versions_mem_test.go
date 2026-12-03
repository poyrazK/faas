// adr: 20261128195037
package state_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// MemStore keeps versions like the app_secrets trigger: a changed value is a
// version, a re-seal of the same value (same hash, new kid) is not.
func TestMemSecretVersionSkipsReseal(t *testing.T) {
	s := state.NewMemStore()
	ctx := context.Background()
	acct, err := s.CreateAccount(ctx, uuid.NewString()+"@versions.example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{ID: uuid.NewString(), AccountID: acct.ID, Slug: "versions-" + uuid.NewString()[:8], Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5})
	if err != nil {
		t.Fatal(err)
	}
	set := func(hash, kid string) {
		t.Helper()
		if err := s.UpsertAppSecretWithClassInScope(ctx, acct.ID, app.ID, "default", "Mixed_Key", kid, hash, "", []byte("ct-"+hash+"-"+kid)); err != nil {
			t.Fatal(err)
		}
	}
	count := func() int {
		t.Helper()
		v, err := s.ListAppSecretVersions(ctx, acct.ID, app.ID, "default", "Mixed_Key")
		if err != nil {
			t.Fatal(err)
		}
		return len(v)
	}
	set("h1", "age1one")
	set("h2", "age1one")
	if n := count(); n != 1 {
		t.Fatalf("after a changed value: %d versions, want 1", n)
	}
	set("h2", "age1two")
	if n := count(); n != 1 {
		t.Fatalf("a re-seal added a version: %d, want 1", n)
	}
}
