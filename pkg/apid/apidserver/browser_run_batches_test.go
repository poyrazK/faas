package apidserver_test

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261226110000 §3 — a stored batch or schedule starts its runs as the
// key that asked, and stops when that key has ended or cannot use sandboxes.
func TestBrowserRunCallerIsTheKeyAsItIsNow(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "runs@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	key := func(name string, expires time.Time, scopes ...string) string {
		t.Helper()
		k, err := store.CreateAPIKeyWithExpiry(ctx, acct.ID, []byte(name), name, scopes, &expires)
		if err != nil {
			t.Fatal(err)
		}
		return k.ID
	}
	later := time.Now().Add(time.Hour)
	live := key("live", later, api.ScopeSandboxesWrite)
	got, err := apidserver.BrowserRunCaller(ctx, store, acct.ID, live)
	if err != nil {
		t.Fatal(err)
	}
	who, k, ok := authmw.AccountFromCtx(got)
	if !ok || who.ID != acct.ID || k == nil || k.ID != live || k.Hash != nil {
		t.Fatalf("caller = %+v, %+v, %v", who, k, ok)
	}
	for name, id := range map[string]string{
		"expired":       key("expired", time.Now().Add(-time.Minute), api.ScopeSandboxesWrite),
		"without scope": key("without scope", later, api.ScopeSandboxesRead),
		"deleted":       "00000000-0000-0000-0000-000000000009",
	} {
		if _, err := apidserver.BrowserRunCaller(ctx, store, acct.ID, id); !errors.Is(err, sandboxes.ErrBrowserRunKeyEnded) {
			t.Errorf("%s key: %v", name, err)
		}
	}
	if _, err := store.MarkAPIKeyRevoked(ctx, acct.ID, live); err != nil {
		t.Fatal(err)
	}
	if _, err := apidserver.BrowserRunCaller(ctx, store, acct.ID, live); !errors.Is(err, sandboxes.ErrBrowserRunKeyEnded) {
		t.Errorf("revoked key: %v", err)
	}
}
