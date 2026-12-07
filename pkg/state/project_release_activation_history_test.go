package state

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
)

func TestProjectActivationHistoryKeepsPrunedBaselines(t *testing.T) {
	m := NewMemStore()
	m.apps["app"] = App{AccountID: "account", ProjectID: "project"}
	now := time.Now().UTC()
	m.deployments["target"] = Deployment{AppID: "app", Revision: 42}
	m.deployments["deleted"] = Deployment{AppID: "app", Revision: 33, DeletedAt: &now}
	scope := FeatureFlagScope{ProjectID: "project", AccountID: "account"}
	receipt := func(id string, prior string, serving []api.ReleaseDiffServingRelease) deploymentReleaseReceipt {
		return deploymentReleaseReceipt{recordedAt: now, flagScope: scope, baseline: api.ReleaseDiffBaseline{
			ProjectActivation: &api.ReleaseDiffProjectActivation{ID: id, PreviousDeploymentID: prior},
			ServingBefore:     serving,
		}}
	}
	m.projectReleaseActivations = map[string][]deploymentReleaseReceipt{"target": {
		receipt("a", "", []api.ReleaseDiffServingRelease{{DeploymentID: "pruned", Revision: 39, TrafficPercent: 100}}),
		receipt("b", "deleted", nil),
	}}
	read := func(account string, after cursor.Key) []api.ReleaseDiffActivationItem {
		t.Helper()
		items, err := m.ListDeploymentProjectActivations(t.Context(), account, "app", "target", after, 1)
		if err != nil {
			t.Fatal(err)
		}
		return items
	}
	first := read("account", cursor.Key{})
	if len(first) != 1 || first[0].Activation.ID != "b" || first[0].Baseline == nil ||
		first[0].Baseline.DeploymentID != "deleted" || first[0].Baseline.Revision != 33 ||
		first[0].BaselineStatus != api.ReleaseDiffActivationBaselineUnavailable || !first[0].Reactivation {
		t.Fatalf("wrong latest activation: %+v", first)
	}
	older := read("account", cursor.Key{CreatedAt: now, ID: "b"})
	if len(older) != 1 || older[0].Activation.ID != "a" || older[0].Baseline == nil || older[0].Baseline.Revision != 39 ||
		older[0].BaselineStatus != api.ReleaseDiffActivationBaselineUnavailable || older[0].Reactivation {
		t.Fatalf("wrong older activation: %+v", older)
	}
	if got := read("other-account", cursor.Key{}); len(got) != 0 {
		t.Fatalf("activation history escaped app scope: %+v", got)
	}
}
