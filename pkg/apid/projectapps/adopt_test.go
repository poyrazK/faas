package projectapps_test

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/projectapps"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAdoptions(t *testing.T) {
	apps := []state.App{
		{ID: "1", AccountID: "a", Slug: "web"},
		{ID: "2", AccountID: "a", Slug: "api", ProjectID: "p"},
		{ID: "3", AccountID: "b", Slug: "worker"},
		{ID: "4", AccountID: "a", Slug: "fn", Type: state.AppTypeFunction},
		{ID: "5", AccountID: "a", Slug: "old", Status: state.AppDeleted},
		{ID: "6", AccountID: "a", Slug: "docs"},
		{ID: "7", AccountID: "a", Slug: "named"},
		{ID: "8", AccountID: "a", OrgID: "o", Slug: "company"},
	}
	workloads := []reposcan.Workload{
		{Name: "web"}, {Name: "api"}, {Name: "worker"}, {Name: "fn"}, {Name: "old"},
		{Name: "docs"}, {Name: "named", AppSlug: "named-explicit"}, {Name: "skipped"}, {Name: "company"},
	}
	selected := func(w reposcan.Workload) bool { return w.Name != "docs" }
	for _, tc := range []struct {
		name        string
		adopt       bool
		wantAdopted []string
		wantRefused []string
	}{
		{name: "without adopt refuses only the caller's standalone apps", wantRefused: []string{"web"}},
		{name: "with adopt maps the name", adopt: true, wantAdopted: []string{"web"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slugs := map[string]string{}
			adoptions, refused := projectapps.Adoptions(workloads, apps, "a", "", slugs, selected, tc.adopt)
			if got := projectapps.AdoptedServices(adoptions); !slices.Equal(got, tc.wantAdopted) {
				t.Fatalf("adopted = %v, want %v", got, tc.wantAdopted)
			}
			if !slices.Equal(refused, tc.wantRefused) {
				t.Fatalf("refused = %v, want %v", refused, tc.wantRefused)
			}
			if tc.adopt && slugs["web"] != "web" {
				t.Fatalf("slugs = %v, want web named web", slugs)
			}
		})
	}
	t.Run("apply with the plan's names adopts again", func(t *testing.T) {
		adoptions, _ := projectapps.Adoptions(workloads, apps, "a", "", map[string]string{"web": "web"}, selected, true)
		if len(adoptions) != 1 || adoptions[0].App.ID != "1" {
			t.Fatalf("adoptions = %+v, want app 1", adoptions)
		}
	})
}
