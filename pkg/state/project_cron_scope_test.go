// adr: 20261225143614
package state_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// A project apply says which cron limit refused it: a plan that lifts the
// account's limit may still refuse one app's.
func TestProjectCronQuotaNamesItsScope(t *testing.T) {
	ctx, store := t.Context(), state.NewMemStore()
	account, err := store.CreateAccount(ctx, "cron-scope@example.test", api.PlanHobby)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "cron-scope", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	limits := api.MustLimitsFor(api.PlanHobby)
	for _, tc := range []struct {
		workloads []string
		perApp    int
		want      state.CronQuotaScope
	}{
		{[]string{"api"}, limits.CronLimitPerApp + 1, state.CronQuotaScopeApp},
		{[]string{"api", "web", "jobs"}, limits.CronLimitPerApp, state.CronQuotaScopeAccount},
	} {
		crons := []state.ProjectReconcileCron{}
		for _, name := range tc.workloads {
			for range tc.perApp {
				crons = append(crons, state.ProjectReconcileCron{WorkloadName: name, Schedule: "0 3 * * *", Path: "/"})
			}
		}
		_, err := store.ApplyProjectReconcile(ctx, project, nil, crons, state.ProjectScanSourceCompose, limits)
		var quota *state.QuotaError
		if !errors.As(err, &quota) || quota.CronScope() != tc.want || quota.Observed != len(crons) {
			t.Errorf("%d workloads with %d crons each: %v (%+v), want scope %s", len(tc.workloads), tc.perApp, err, quota, tc.want)
		}
	}
}

// An offer about an organization's plan names it, and one that cannot name it
// is dropped rather than sent as the caller's own.
func TestNamePlanOwner(t *testing.T) {
	refusal := func() *api.Problem { return api.ErrPlanLimitApps(api.MustLimitsFor(api.PlanFree), 1) }
	if got := (state.Account{ID: "person"}).NamePlanOwner(refusal()).PlanUpgrade; got == nil || got.Organization != "" {
		t.Errorf("personal offer = %+v, want one without an organization", got)
	}
	if got := (state.Account{ID: "person", ResourceOrgID: "org", ResourceOrgSlug: "acme"}).NamePlanOwner(refusal()).PlanUpgrade; got == nil || got.Organization != "acme" {
		t.Errorf("organization offer = %+v, want acme's", got)
	}
	if got := (state.Account{ID: "person", ResourceOrgID: "org"}).NamePlanOwner(refusal()).PlanUpgrade; got != nil {
		t.Errorf("unnamed organization's offer = %+v, want none", got)
	}
	if got := (state.Account{ID: "creator", ResourceOrgSlug: "acme"}).NamePlanOwner(refusal()).PlanUpgrade; got != nil {
		t.Errorf("offer on the creator's plan = %+v, want none", got)
	}
	if got := (state.Account{}).NamePlanOwner(nil); got != nil {
		t.Errorf("no refusal = %+v", got)
	}
}
