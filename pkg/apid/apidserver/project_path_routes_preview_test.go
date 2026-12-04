package apidserver

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/featurehints"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectPathRoutePreviewSeparatesOwnedRemovals(t *testing.T) {
	unmanaged := state.EdgeRule{Kind: state.EdgeRuleKindRoute}
	owned := state.EdgeRule{Kind: state.EdgeRuleKindRoute, ManifestKey: manifestPathRouteKeyPrefix + "old"}
	if removed, changed := projectPathRouteDelta([]state.EdgeRule{unmanaged, owned}, nil); !removed || changed {
		t.Fatalf("explicit clear: removed=%v changed=%v", removed, changed)
	}
	if removed, changed := projectPathRouteDelta([]state.EdgeRule{unmanaged}, nil); removed || changed {
		t.Fatalf("unmanaged route must survive: removed=%v changed=%v", removed, changed)
	}
	if removed, changed := projectPathRouteDelta([]state.EdgeRule{owned}, []state.CreateEdgeRuleParams{{Kind: state.EdgeRuleKindRoute, ManifestKey: manifestPathRouteKeyPrefix + "new"}}); !removed || !changed {
		t.Fatalf("replacement: removed=%v changed=%v", removed, changed)
	}
	warning := projectPathRoutePlanWarning(nil, true, false)
	notes := projectPreviewConfigurationNotes([]api.FeatureHint{{ID: featurehints.IDProjectPathRoutes, Applied: warning}})
	if len(notes) != 1 || notes[0].Text != "routes: [] clears manifest-owned routes on selected project workloads" {
		t.Fatalf("dashboard ignored the path route warning: %+v", notes)
	}
}
