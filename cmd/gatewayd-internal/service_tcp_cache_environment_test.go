package main

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// The environment check answers from memory for a short window, so a pool
// of short connections does not read Postgres twice per connection (code
// review 2026-12-05); a binding change shows once the window passes.
func TestCacheEnvironmentCheckMemo(t *testing.T) {
	store := state.NewMemStore()
	ctx := t.Context()
	if err := store.GrantManagedValkeyCache(ctx, state.ManagedValkeyCacheGrant{CacheAppID: "cache", AppID: "web", AccountID: "acct", EnvKey: "REDIS_URL", Source: "cli", Scope: "stg"}); err != nil {
		t.Fatal(err)
	}
	check := newServiceTCPCacheEnvironmentCheck(store)
	// No deployment: a legacy production caller, refused for a stg binding.
	if allowed, err := check(ctx, "web", "", "cache"); err != nil || allowed {
		t.Fatalf("production caller to a stg binding = %v, %v; want refused", allowed, err)
	}
	if _, err := store.RevokeManagedValkeyCacheGrant(ctx, "cache", "web"); err != nil {
		t.Fatal(err)
	}
	// Within the fresh window the memo answers, not the store (no binding
	// would now admit a production caller).
	if allowed, err := check(ctx, "web", "", "cache"); err != nil || allowed {
		t.Fatalf("memoised answer = %v, %v; want the first answer (refused)", allowed, err)
	}
	// Another caller is read from the store.
	if allowed, err := check(ctx, "worker", "", "cache"); err != nil || !allowed {
		t.Fatalf("unbound production caller = %v, %v; want allowed", allowed, err)
	}
}
