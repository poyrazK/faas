package apidserver_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// The middleware reads the quota stop through apid's store adapter, which
// embeds the state.Store interface and so hides the concrete store's
// QuotaSuspended unless it forwards it. Without the forward the API front
// door told a Free account at its allowance to resolve billing (prod test
// 2026-12-31).
func TestStoreAuthAdapterTellsTheQuotaStop(t *testing.T) {
	store := state.NewMemStore()
	acct, err := store.CreateAccount(t.Context(), "quota-stop@example.com", api.PlanFree)
	if err != nil {
		t.Fatal(err)
	}
	authn := apidserver.StoreAsAuthenticator(store)
	acct.Status = state.AccountSuspended
	if p := authmw.QuotaStopProblemFor(t.Context(), authn, acct); p != nil {
		t.Fatalf("a suspension that is not a quota stop = %+v, want none", p)
	}
	if ok, err := store.SuspendAccountForFreeQuota(t.Context(), acct.ID); err != nil || !ok {
		t.Fatalf("SuspendAccountForFreeQuota = %v, %v", ok, err)
	}
	p := authmw.QuotaStopProblemFor(t.Context(), authn, acct)
	if p == nil || p.Title != "Plan allowance used up" || !strings.Contains(p.Detail, "starts again next month") {
		t.Fatalf("a quota stop through the adapter = %+v, want the allowance wording", p)
	}
}
