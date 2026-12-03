package costbreakdown_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/costbreakdown"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeStore struct {
	apps        map[string]state.App
	projects    map[string]state.Project
	deployments map[string]state.Deployment
	accounts    map[string]state.Account
	reads       map[string]int
}

func (f *fakeStore) AppByID(_ context.Context, id string) (state.App, error) {
	f.reads["app:"+id]++
	if a, ok := f.apps[id]; ok {
		return a, nil
	}
	return state.App{}, state.ErrNotFound
}

func (f *fakeStore) ProjectByID(_ context.Context, id string) (state.Project, error) {
	f.reads["project:"+id]++
	if p, ok := f.projects[id]; ok {
		return p, nil
	}
	return state.Project{}, state.ErrNotFound
}

func (f *fakeStore) DeploymentByID(_ context.Context, id string) (state.Deployment, error) {
	f.reads["deployment:"+id]++
	if d, ok := f.deployments[id]; ok {
		return d, nil
	}
	return state.Deployment{}, state.ErrNotFound
}

func (f *fakeStore) AccountsByIDs(_ context.Context, ids []string) (map[string]state.Account, error) {
	out := map[string]state.Account{}
	for _, id := range ids {
		if a, ok := f.accounts[id]; ok {
			out[id] = a
		}
	}
	return out, nil
}

func allocation(app, project, deployment string, net int64) financial.Allocation {
	return financial.Allocation{Attribution: financial.Attribution{AppID: app, ProjectID: project, DeploymentID: deployment}, Quantity: net * 10, NetMillicents: net}
}

func job(id string, net int64) financial.Allocation {
	a := allocation("", "", "", net)
	a.Attribution.JobID = id
	return a
}

func report(allocations ...financial.Allocation) api.FinancialCostsResponse {
	return api.FinancialCostsResponse{
		KnownUsageMillicents: 1000,
		Meters: []api.FinancialMeterCosts{{
			Meter: "compute",
			Accrued: financial.ContractCosts{Contracts: []financial.MeterCost{{
				Price:       financial.Price{Unit: "gb_second"},
				Allocations: allocations,
			}}},
		}},
	}
}

// TestBuild pins ADR-20261203075738: groups add up to the allocations, are
// ordered by cost, and name projects, members and the buckets with no row.
func TestBuild(t *testing.T) {
	store := &fakeStore{
		apps: map[string]state.App{
			"app-a": {ID: "app-a", AccountID: "alice"},
			"app-b": {ID: "app-b", AccountID: "bob"},
		},
		projects: map[string]state.Project{"proj-1": {ID: "proj-1", Slug: "shop"}},
		deployments: map[string]state.Deployment{
			"dep-a1": {ID: "dep-a1", DeployedByUserID: "alice"},
			"dep-a2": {ID: "dep-a2", DeployedByUserID: "bob"},
			"dep-b1": {ID: "dep-b1", DeployedVia: "github"},
		},
		accounts: map[string]state.Account{"alice": {ID: "alice", Email: "alice@example.com"}, "bob": {ID: "bob", Email: "bob@example.com"}},
		reads:    map[string]int{},
	}
	in := report(
		allocation("app-a", "proj-1", "dep-a1", 300),
		allocation("app-a", "proj-1", "dep-a2", 200),
		allocation("app-b", "", "dep-b1", 400),
		allocation("app-gone", "proj-gone", "dep-gone", 50),
		job("job-1", 50),           // a job billed on its own
		allocation("", "", "", 40), // object storage: the account's own usage
	)
	for _, tc := range []struct {
		by   string
		want []api.FinancialCostGroup
	}{
		{api.FinancialCostsByProject, []api.FinancialCostGroup{
			{ID: "proj-1", Name: "shop", Kind: api.FinancialCostGroupProject, NetMillicents: 500},
			{Name: costbreakdown.NameNoProject, Kind: api.FinancialCostGroupNone, NetMillicents: 450},
			{ID: "proj-gone", Name: "proj-gone", Kind: api.FinancialCostGroupProject, NetMillicents: 50},
			{Name: costbreakdown.NameAccount, Kind: api.FinancialCostGroupAccount, NetMillicents: 40},
		}},
		{api.FinancialCostsByCreator, []api.FinancialCostGroup{
			{ID: "alice", Name: "alice@example.com", Kind: api.FinancialCostGroupMember, NetMillicents: 500},
			{ID: "bob", Name: "bob@example.com", Kind: api.FinancialCostGroupMember, NetMillicents: 400},
			{Name: costbreakdown.NameDeletedApp, Kind: api.FinancialCostGroupDeleted, NetMillicents: 50},
			{Name: costbreakdown.NameJobs, Kind: api.FinancialCostGroupJob, NetMillicents: 50},
			{Name: costbreakdown.NameAccount, Kind: api.FinancialCostGroupAccount, NetMillicents: 40},
		}},
		{api.FinancialCostsByDeployer, []api.FinancialCostGroup{
			{Name: "github", Kind: api.FinancialCostGroupAutomation, NetMillicents: 400},
			{ID: "alice", Name: "alice@example.com", Kind: api.FinancialCostGroupMember, NetMillicents: 300},
			{ID: "bob", Name: "bob@example.com", Kind: api.FinancialCostGroupMember, NetMillicents: 200},
			{Name: costbreakdown.NameJobs, Kind: api.FinancialCostGroupJob, NetMillicents: 50},
			{Name: costbreakdown.NameNoDeployment, Kind: api.FinancialCostGroupNone, NetMillicents: 50},
			{Name: costbreakdown.NameAccount, Kind: api.FinancialCostGroupAccount, NetMillicents: 40},
		}},
	} {
		got, err := costbreakdown.Build(t.Context(), store, in, tc.by)
		if err != nil {
			t.Fatalf("%s: %v", tc.by, err)
		}
		if got.By != tc.by || len(got.Groups) != len(tc.want) {
			t.Fatalf("%s: groups = %+v", tc.by, got.Groups)
		}
		var sum int64
		for i, g := range got.Groups {
			w := tc.want[i]
			if g.ID != w.ID || g.Name != w.Name || g.Kind != w.Kind || g.NetMillicents != w.NetMillicents {
				t.Errorf("%s group %d = %+v, want %+v", tc.by, i, g, w)
			}
			if len(g.Meters) != 1 || g.Meters[0].NetMillicents != g.NetMillicents || g.Meters[0].Quantity != g.NetMillicents*10 || g.Meters[0].Unit != "gb_second" {
				t.Errorf("%s group %d meters = %+v", tc.by, i, g.Meters)
			}
			sum += g.NetMillicents
		}
		if sum != 1040 {
			t.Errorf("%s: groups add up to %d, want 1040", tc.by, sum)
		}
	}
	for key, n := range store.reads {
		if n > 1 {
			t.Errorf("%s read %d times per breakdown; want once", key, n)
		}
	}
}

func TestBuildDeletedMember(t *testing.T) {
	store := &fakeStore{
		apps:     map[string]state.App{"app-a": {ID: "app-a", AccountID: "erased"}, "app-b": {ID: "app-b", AccountID: "erased-too"}},
		accounts: map[string]state.Account{},
		reads:    map[string]int{},
	}
	got, err := costbreakdown.Build(t.Context(), store, report(allocation("app-a", "", "", 10), allocation("app-b", "", "", 5)), api.FinancialCostsByCreator)
	if err != nil {
		t.Fatal(err)
	}
	// Erased accounts share one row: no ID is printed to tell them apart.
	if len(got.Groups) != 1 || got.Groups[0].Kind != api.FinancialCostGroupDeleted || got.Groups[0].Name != costbreakdown.NameDeleted || got.Groups[0].ID != "" || got.Groups[0].NetMillicents != 15 {
		t.Fatalf("groups = %+v", got.Groups)
	}
}

func TestParseBy(t *testing.T) {
	for _, by := range []string{"", "project", "creator", "deployer"} {
		if p := costbreakdown.ParseBy(by); p != nil {
			t.Errorf("ParseBy(%q) = %v", by, p)
		}
	}
	if p := costbreakdown.ParseBy("app"); p == nil || p.Status != http.StatusBadRequest {
		t.Errorf("ParseBy(app) = %v, want 400", p)
	}
	if costbreakdown.NamesMembers("project") || !costbreakdown.NamesMembers("creator") || !costbreakdown.NamesMembers("deployer") {
		t.Error("NamesMembers: only creator and deployer name members")
	}
}
