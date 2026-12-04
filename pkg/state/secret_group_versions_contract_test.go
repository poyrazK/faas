// adr: 20261130214124
package state_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

type secretGroupVersionTestStore = contractTestStore

func TestMemSecretGroupValueVersions(t *testing.T) {
	testSecretGroupValueVersions(t, state.NewMemStore())
}

// A group value's outgoing ciphertext is kept when a new value replaces it or
// the key is removed, newest first and at most SecretVersionsPerKey per key.
// A re-seal that keeps the value records nothing, a purge drops a key's
// history, the sweeper drops old rows and deleting the group drops the rest.
func testSecretGroupValueVersions(t *testing.T, store secretGroupVersionTestStore) {
	f := seedRuntimeAppEnv(t, store)
	ctx := t.Context()
	kid := newAgeRecipient(t)
	if _, err := store.CreateSecretGroup(ctx, state.SecretGroup{AccountID: f.account.ID, Name: "stripe"}, 10); err != nil {
		t.Fatal(err)
	}
	set := func(key, value, hash string) {
		t.Helper()
		if _, err := store.SetSecretGroupValue(ctx, "stripe", state.SecretGroupValue{AccountID: f.account.ID, Key: key,
			Ciphertext: []byte(value), Kid: kid, ValueHash: hash}, 10); err != nil {
			t.Fatal(err)
		}
	}
	versions := func(key string) []state.SecretGroupValueVersion {
		t.Helper()
		list, err := store.ListSecretGroupValueVersions(ctx, f.account.ID, "stripe", key)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}

	set("STRIPE_KEY", "sealed-1", "h1")
	if got := versions("STRIPE_KEY"); len(got) != 0 {
		t.Fatalf("versions after first set = %+v, want none", got)
	}
	set("STRIPE_KEY", "sealed-2", "h2")
	set("STRIPE_KEY", "resealed-2", "h2")
	got := versions("STRIPE_KEY")
	if len(got) != 1 || string(got[0].Ciphertext) != "sealed-1" || got[0].ValueHash != "h1" || got[0].Kid != kid ||
		got[0].SecretVersion != 1 || got[0].ReplacedBy != "set" || got[0].ReplacedAt.IsZero() {
		t.Fatalf("versions after replace + reseal = %+v, want only sealed-1 replaced by set", got)
	}
	if err := store.DeleteSecretGroupValue(ctx, f.account.ID, "stripe", "STRIPE_KEY"); err != nil {
		t.Fatal(err)
	}
	got = versions("STRIPE_KEY")
	if len(got) != 2 || string(got[0].Ciphertext) != "resealed-2" || got[0].ReplacedBy != "delete" || got[1].ValueHash != "h1" {
		t.Fatalf("versions after delete = %+v, want resealed-2 (delete) then sealed-1", got)
	}

	for i := range state.SecretVersionsPerKey + 3 {
		set("MODE", fmt.Sprintf("sealed-%d", i), fmt.Sprintf("m%d", i))
	}
	got = versions("MODE")
	if len(got) != state.SecretVersionsPerKey || got[0].ValueHash != fmt.Sprintf("m%d", state.SecretVersionsPerKey+1) {
		t.Fatalf("MODE versions = %d newest %q, want %d newest m%d", len(got), got[0].ValueHash,
			state.SecretVersionsPerKey, state.SecretVersionsPerKey+1)
	}
	if n, err := store.PurgeSecretGroupValueVersions(ctx, f.account.ID, "stripe", "MODE"); err != nil || n != int64(state.SecretVersionsPerKey) {
		t.Fatalf("purge = %d, %v", n, err)
	}
	if got := versions("MODE"); len(got) != 0 {
		t.Fatalf("versions after purge = %+v", got)
	}
	if got, err := store.ListSecretGroupValueVersions(ctx, f.account.ID, "missing", "MODE"); err != nil || len(got) != 0 {
		t.Fatalf("missing group versions = %+v, %v", got, err)
	}

	if n, err := store.SweepSecretVersions(ctx, time.Now().Add(time.Minute)); err != nil || n < 2 {
		t.Fatalf("sweep = %d, %v; want the two STRIPE_KEY versions", n, err)
	}
	if got := versions("STRIPE_KEY"); len(got) != 0 {
		t.Fatalf("versions after sweep = %+v", got)
	}
	set("MODE", "sealed-last", "last")
	if err := store.DeleteSecretGroup(ctx, f.account.ID, "stripe"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateSecretGroup(ctx, state.SecretGroup{AccountID: f.account.ID, Name: "stripe"}, 10); err != nil {
		t.Fatal(err)
	}
	if got := versions("MODE"); len(got) != 0 {
		t.Fatalf("a recreated group sees the deleted group's history: %+v", got)
	}
	if err := store.DeleteSecretGroupValue(ctx, f.account.ID, "stripe", "MODE"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("delete missing key = %v", err)
	}
}
