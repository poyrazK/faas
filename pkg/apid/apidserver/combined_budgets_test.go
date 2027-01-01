package apidserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/capgate"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/productcap"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20270101150000 — the combined meters are refused, drafts included,
// until the flag includes the account. Other budgets never need it.
func TestCombinedBudgetsNeedTheFlag(t *testing.T) {
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	flag := func(capability string) string {
		key, ok := platformflags.CapabilityFlag(capability)
		if !ok {
			t.Fatalf("%s has no platform flag", capability)
		}
		return key
	}
	allow, released := true, state.Account{ID: uuid.NewString(), Plan: api.PlanPro}
	flags := platformflags.NewSet(map[string]platformflags.Definition{
		flag("budgets"): {Enabled: true, Default: true},
		flag(combinedBudgetsCapability): {Enabled: true, Rules: []platformflags.Rule{
			{ID: "trial", Accounts: []string{released.ID}, Value: &allow},
		}},
	})
	s := &server{capGate: capgate.New(catalog, flags.Snapshot)}
	off := &server{capGate: capgate.New(catalog, platformflags.NewSet(nil).Snapshot)}
	other := state.Account{ID: uuid.NewString(), Plan: api.PlanPro}
	for name, tc := range map[string]struct {
		server  *server
		acct    state.Account
		meters  []string
		action  string
		refused bool
	}{
		"released account":      {s, released, financial.BudgetMeters, "pause_and_ask", false},
		"another account":       {s, other, []string{financial.MeterModels}, "notify", true},
		"off by default":        {off, released, []string{financial.MeterManagedPostgres}, "notify", true},
		"pause needs the flag":  {s, other, []string{"compute"}, "pause_and_ask", true},
		"compute needs no flag": {off, other, []string{"compute", "egress"}, "notify", false},
	} {
		r := httptest.NewRequest(http.MethodPost, "/v1/billing/budgets", nil)
		r = r.WithContext(middleware.WithPrincipal(r.Context(), tc.acct, &state.APIKey{ID: uuid.NewString()}, nil))
		p := tc.server.combinedBudgetProblem(r, tc.acct, financial.BudgetSpec{Meters: tc.meters, Action: tc.action})
		if (p != nil) != tc.refused {
			t.Errorf("%s: %+v, want refused=%v", name, p, tc.refused)
		}
	}
}
