// adr: 20261116192126 — a cache binding serves one environment (amendment 5).
package state

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestManagedValkeyGrantAllows(t *testing.T) {
	tests := []struct {
		grant, caller string
		want          bool
	}{
		{grant: "default", caller: "", want: true},
		{grant: "default", caller: "default", want: true},
		{grant: "default", caller: "production", want: true},
		{grant: "", caller: "production", want: true},
		{grant: "default", caller: "stg", want: false},
		{grant: "default", caller: "pr-preview", want: false},
		{grant: "stg", caller: "stg", want: true},
		{grant: "stg", caller: "default", want: false},
		{grant: "stg", caller: "qa", want: false},
	}
	for _, tt := range tests {
		if got := ManagedValkeyGrantAllows(tt.grant, tt.caller); got != tt.want {
			t.Errorf("ManagedValkeyGrantAllows(%q, %q) = %v, want %v", tt.grant, tt.caller, got, tt.want)
		}
	}
}

// A grant made without a scope is a production grant, and a rebind moves it
// to the scope named.
func TestMemStoreManagedValkeyGrantScope(t *testing.T) {
	ctx := context.Background()
	m := NewMemStore()
	grant := ManagedValkeyCacheGrant{CacheAppID: "cache", AppID: "web", AccountID: "acct", EnvKey: "REDIS_URL"}
	if err := m.GrantManagedValkeyCache(ctx, grant); err != nil {
		t.Fatal(err)
	}
	got, err := m.GetManagedValkeyCacheGrant(ctx, "cache", "web")
	if err != nil || got.Scope != api.DefaultEnvScope {
		t.Fatalf("grant = %+v, %v; want scope %q", got, err, api.DefaultEnvScope)
	}
	grant.Scope = "stg"
	if err := m.GrantManagedValkeyCache(ctx, grant); err != nil {
		t.Fatal(err)
	}
	if got, _ = m.GetManagedValkeyCacheGrant(ctx, "cache", "web"); got.Scope != "stg" {
		t.Fatalf("rebound grant scope = %q, want stg", got.Scope)
	}
}
