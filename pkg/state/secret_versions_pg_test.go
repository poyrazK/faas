//go:build !no_pg

// adr: 20261128195037
package state_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// The app_secrets trigger keeps every replaced or removed customer value, at
// most 10 per key, and skips a re-seal that keeps the value.
func TestPgSecretVersionHistory(t *testing.T) {
	s, pool, _ := pgStoreWithPool(t)
	ctx := context.Background()
	a, err := s.CreateAccount(ctx, uuid.NewString()+"@versions.example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	accountID := uuid.MustParse(a.ID).String()
	app, err := s.CreateApp(ctx, state.App{ID: uuid.NewString(), AccountID: accountID, Slug: "versions-" + uuid.NewString()[:8], Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5})
	if err != nil {
		t.Fatal(err)
	}
	appID := uuid.MustParse(app.ID).String()
	set := func(hash, kid string) {
		t.Helper()
		if err := s.UpsertAppSecretWithClassInScope(ctx, accountID, appID, "default", "Mixed_Key", kid, hash, "", []byte("ct-"+hash+"-"+kid)); err != nil {
			t.Fatal(err)
		}
	}
	list := func() []state.SecretVersion {
		t.Helper()
		v, err := s.ListAppSecretVersions(ctx, accountID, appID, "default", "Mixed_Key")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	set("h1", "age1one")
	if n := len(list()); n != 0 {
		t.Fatalf("first write kept %d versions, want 0", n)
	}
	set("h2", "age1one")
	got := list()
	if len(got) != 1 || got[0].ValueHash != "h1" || got[0].ReplacedBy != "set" || string(got[0].Ciphertext) != "ct-h1-age1one" {
		t.Fatalf("after replace: %+v", got)
	}
	// A re-seal (same value, new key id) is not a version.
	if _, err := pool.Exec(ctx, `UPDATE app_secrets SET kid='age1two', ciphertext='\x00ff'::bytea WHERE app_id=$1 AND key='Mixed_Key'`, appID); err != nil {
		t.Fatal(err)
	}
	if n := len(list()); n != 1 {
		t.Fatalf("re-seal added a version: %d", n)
	}
	for i := 3; i <= 14; i++ {
		set(fmt.Sprintf("h%d", i), "age1two")
	}
	got = list()
	if len(got) != state.SecretVersionsPerKey || got[0].ValueHash != "h13" {
		t.Fatalf("kept %d versions, newest %q; want %d, newest h13", len(got), got[0].ValueHash, state.SecretVersionsPerKey)
	}
	if err := s.DeleteAppSecretInScope(ctx, accountID, appID, "default", "Mixed_Key"); err != nil {
		t.Fatal(err)
	}
	if got = list(); got[0].ValueHash != "h14" || got[0].ReplacedBy != "delete" {
		t.Fatalf("delete not recorded: %+v", got[0])
	}
	if n, err := s.SweepSecretVersions(ctx, time.Now().Add(time.Hour)); err != nil || n != int64(state.SecretVersionsPerKey) {
		t.Fatalf("sweep = %d, %v; want %d", n, err, state.SecretVersionsPerKey)
	}
	set("h20", "age1two")
	set("h21", "age1two")
	if n, err := s.PurgeAppSecretVersions(ctx, accountID, appID, "default", "Mixed_Key"); err != nil || n != 1 {
		t.Fatalf("purge = %d, %v; want 1", n, err)
	}
}
