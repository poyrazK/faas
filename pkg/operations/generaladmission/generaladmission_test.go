// adr: 20261017102231 — general admission follows the hot switch and the
// operations flag of the account that owns the app, with its plan.
package generaladmission_test

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/operations/generaladmission"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSourceAllows(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	paid, err := store.CreateAccount(ctx, "paid@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	free, err := store.CreateAccount(ctx, "free@example.test", api.PlanFree)
	if err != nil {
		t.Fatal(err)
	}
	paidApp, err := store.CreateApp(ctx, state.App{AccountID: paid.ID, Slug: "paid-app"})
	if err != nil {
		t.Fatal(err)
	}
	freeApp, err := store.CreateApp(ctx, state.App{AccountID: free.ID, Slug: "free-app"})
	if err != nil {
		t.Fatal(err)
	}
	on := func() bool { return true }
	off := func() bool { return false }
	// A plan rule on the operations flag: Hobby, Pro and Scale only.
	var seen platformflags.Subject
	paidPlans := func(capability string, subject platformflags.Subject) bool {
		seen = subject
		return capability == generaladmission.Capability && subject.Plan != string(api.PlanFree)
	}

	tests := []struct {
		name    string
		source  generaladmission.Source
		account string
		app     string
		want    bool
	}{
		{"switch on, paid plan", generaladmission.Source{Switch: on, Store: store, Enabled: paidPlans}, paid.ID, paidApp.ID, true},
		{"switch on, free plan", generaladmission.Source{Switch: on, Store: store, Enabled: paidPlans}, free.ID, freeApp.ID, false},
		{"switch off", generaladmission.Source{Switch: off, Store: store, Enabled: paidPlans}, paid.ID, paidApp.ID, false},
		{"no switch", generaladmission.Source{Store: store, Enabled: paidPlans}, paid.ID, paidApp.ID, false},
		{"no flag catalog", generaladmission.Source{Switch: on, Store: store}, free.ID, freeApp.ID, true},
		{"app of another account", generaladmission.Source{Switch: on, Store: store, Enabled: paidPlans}, paid.ID, freeApp.ID, false},
		{"unknown app", generaladmission.Source{Switch: on, Store: store, Enabled: paidPlans}, paid.ID, "00000000-0000-0000-0000-000000000000", false},
		{"no store", generaladmission.Source{Switch: on, Enabled: paidPlans}, paid.ID, paidApp.ID, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.source.Allows(tt.account, tt.app); got != tt.want {
				t.Fatalf("Allows = %v, want %v", got, tt.want)
			}
		})
	}
	seen = platformflags.Subject{}
	generaladmission.Source{Switch: on, Store: store, Enabled: paidPlans}.Allows(paid.ID, paidApp.ID)
	if seen.AccountID != paid.ID || seen.Plan != string(api.PlanPro) {
		t.Fatalf("decided subject %+v, want the owning account with its plan", seen)
	}
}
