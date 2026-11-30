//go:build !no_pg

package migrations_test

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMigrations_CacheCheckGrantBindsRequestAndCanOnlyBeConsumedOnce(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	var challenge [32]byte
	if _, err := rand.Read(challenge[:]); err != nil {
		t.Fatal(err)
	}
	token := hex.EncodeToString(challenge[:])
	const rule, host, method, uri = "pricing-rule", "shop.example.test", http.MethodGet, "/pricing?currency=USD"
	if err := store.AuthorizeCacheCheck(ctx, token, rule, host, method, uri); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		rule, host, method, uri string
		authorized              bool
	}{
		{"other-rule", host, method, uri, false},
		{rule, "other.example.test", method, uri, false},
		{rule, host, http.MethodHead, uri, false},
		{rule, host, method, "/pricing?currency=EUR", false},
		{rule, host, method, uri, true},
		{rule, host, method, uri, false},
	} {
		ok, err := store.ConsumeCacheCheck(ctx, token, check.rule, check.host, check.method, check.uri)
		if err != nil || ok != check.authorized {
			t.Fatalf("check %+v returned %v, %v", check, ok, err)
		}
	}
	if err := store.AuthorizeCacheCheck(ctx, token, rule, host, method, uri); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE response_cache_check_grants SET expires_at = clock_timestamp()"); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.ConsumeCacheCheck(ctx, token, rule, host, method, uri); err != nil || ok {
		t.Fatalf("expired grant was accepted: %v, %v", ok, err)
	}
}
