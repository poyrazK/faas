package state

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRollbackTargetsKeepFirstPagePinWhenHealthChanges(t *testing.T) {
	target := func(id string, revision int) api.AppRollbackTarget {
		return api.AppRollbackTarget{
			AppRollbackProtection: api.AppRollbackProtection{DeploymentID: id},
			Revision:              revision,
		}
	}
	const firstPin = "00000000-0000-4000-8000-000000000001"
	const secondPin = "00000000-0000-4000-8000-000000000002"
	var candidates []api.AppRollbackTarget
	for revision := 30; revision >= 20; revision-- {
		candidates = append(candidates, target("regular", revision))
	}
	candidates = append(candidates, target(secondPin, 12), target(firstPin, 2))
	first := paginateAppTargets(api.AppRollbackTargets{LastHealthyDeploymentID: firstPin, Targets: candidates}, 0, nil)
	if first.NextCursor != "22:"+firstPin || first.NextBeforeRevision != 22 || len(first.Targets) != 10 {
		t.Fatalf("first page = %+v", first)
	}
	second := paginateAppTargets(api.AppRollbackTargets{LastHealthyDeploymentID: secondPin, Targets: candidates}, first.NextBeforeRevision, new(firstPin))
	if slices.ContainsFunc(second.Targets, func(target api.AppRollbackTarget) bool { return target.DeploymentID == firstPin }) {
		t.Fatal("repeated the first page's pinned release")
	}
	if !slices.ContainsFunc(second.Targets, func(target api.AppRollbackTarget) bool { return target.DeploymentID == secondPin }) {
		t.Fatal("omitted the newly healthy release")
	}

	unpinned := paginateAppTargets(api.AppRollbackTargets{Targets: candidates}, 0, nil)
	if unpinned.NextCursor != "21:" {
		t.Fatalf("unpinned first page cursor = %q", unpinned.NextCursor)
	}
	newHealthy := paginateAppTargets(api.AppRollbackTargets{LastHealthyDeploymentID: firstPin, Targets: candidates}, unpinned.NextBeforeRevision, new(""))
	if !slices.ContainsFunc(newHealthy.Targets, func(target api.AppRollbackTarget) bool { return target.DeploymentID == firstPin }) {
		t.Fatal("omitted a release that was not pinned on the first page")
	}
}
