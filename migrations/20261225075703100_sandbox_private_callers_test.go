//go:build !no_pg

// adr: 20261225075804

package migrations_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Sandbox sessions own the upper half of the service address block: an app
// gets an address from the lower half even when its account's cursor had
// already gone past it, and an app that holds a higher one keeps it.
func TestMigrationSandboxCallersSplitTheServiceAddressBlock(t *testing.T) {
	ctx := t.Context()
	pool := openMigrated(t)
	account := seedAccount(t, ctx, pool)
	first := seedServiceAddressApp(t, ctx, pool, account, "active", time.Now())
	wantServiceAddressIndex(t, ctx, pool, first, 1)
	older := seedServiceAddressApp(t, ctx, pool, account, "active", time.Now())
	if _, err := pool.Exec(ctx, `update apps set service_address_index = 40000 where id = $1`, older); err != nil {
		t.Fatal(err)
	}
	for _, cursor := range []int{api.ServiceAddressAppIndexMax, 40000} {
		if _, err := pool.Exec(ctx, `update app_service_address_cursors set last_index = $2 where account_id = $1`, account, cursor); err != nil {
			t.Fatal(err)
		}
		app := seedServiceAddressApp(t, ctx, pool, account, "active", time.Now())
		got := serviceAddressIndex(t, ctx, pool, app)
		if got == nil || *got <= 1 || *got > api.ServiceAddressAppIndexMax {
			t.Fatalf("after cursor %d an app got %v", cursor, got)
		}
	}
	wantServiceAddressIndex(t, ctx, pool, older, 40000)
}
