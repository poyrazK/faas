package deploystaging

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/featurehints"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectSubmissionRecordsConfigurationWithoutFabricatingBuilds(t *testing.T) {
	web := state.App{ID: "web-id", Slug: "web"}
	apiApp := state.App{ID: "api-id", Slug: "api"}
	p := &ProjectSubmission{}
	p.Receipt.Apply.Apps = []api.ApplyResponseApp{{ID: apiApp.ID, Slug: apiApp.Slug}}
	hints := []api.FeatureHint{
		{ID: featurehints.IDProjectConfigurationOnly, Workloads: []string{"web"}, Applied: "web: configuration reconciled without a deployment"},
		{ID: featurehints.IDProjectConfigurationOnly, Workloads: []string{"api"}, Applied: "api: configuration reconciled before refused deployment"},
		{ID: featurehints.IDProjectPathRoutes, Applied: "intent-only text"},
		{ID: featurehints.IDProjectConfigurationOnly, Workloads: []string{"other"}, Applied: "outside the project"},
	}
	p.RecordConfigurationOnly(hints, []state.App{web, apiApp})
	if len(p.Receipt.Apply.FeatureHints) != 0 {
		t.Fatal("an incomplete submission must not claim configuration effects")
	}
	p.Complete([]api.AppliedBuild{{AppID: apiApp.ID, Slug: apiApp.Slug, Error: "synthetic refusal"}})
	p.RecordConfigurationOnly(hints, []state.App{web, apiApp})
	a := p.Receipt.Apply
	if len(a.Apps) != 2 || len(a.Builds) != 1 || a.Builds[0].Slug != "api" ||
		!slices.Equal(a.Unchanged, []string{"web"}) || len(a.FeatureHints) != 2 {
		t.Fatalf("bad configuration receipt: %+v", a)
	}
}
