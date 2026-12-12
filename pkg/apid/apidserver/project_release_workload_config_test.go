package apidserver

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectReleaseWorkloadConfigMissingBase(t *testing.T) {
	after := time.Unix(1800000000, 0).UTC()
	restoredAt := after.Add(2 * time.Minute)
	revisions := []state.ConfigRevision{
		{ID: "00000000-0000-4000-8000-000000000012", Revision: 12, Source: state.ConfigSourceEnvSet,
			CreatedAt: restoredAt, Variables: map[string]string{"QUEUE_BATCH_SIZE": "10"}},
		{ID: "00000000-0000-4000-8000-000000000011", Revision: 11, Source: state.ConfigSourceEnvSet,
			CreatedAt: after.Add(time.Minute), Variables: map[string]string{"QUEUE_BATCH_SIZE": "20"}},
	}
	identity := api.ProjectReleaseWorkloadConfigDiff{AppSlug: "worker", Coverage: api.ProjectReleaseImpactUnavailable,
		Changes: []api.ProjectReleaseEnvironmentConfigChange{}}
	net, events, keys := compareWorkloadConfigWindow(identity, revisions, after, restoredAt, projectReleaseChangeKey{})
	if net.Coverage != api.ProjectReleaseImpactUnavailable || net.FromRevision != 0 || net.ToRevision != 12 || len(events) != 2 ||
		events[0].WorkloadConfig.ChangeCount != 1 || events[1].WorkloadConfig.Coverage != api.ProjectReleaseImpactUnavailable ||
		len(keys) != 1 || keys[0] != "QUEUE_BATCH_SIZE" {
		t.Fatalf("review with a pruned baseline = %+v %+v", net, events)
	}
	nextNet, older, olderKeys := compareWorkloadConfigWindow(identity, revisions, after, restoredAt, releaseChangeKey(events[0]))
	if nextNet.Coverage != net.Coverage || nextNet.ToRevision != net.ToRevision || len(older) != 1 || older[0].ID != revisions[1].ID ||
		len(olderKeys) != 1 || olderKeys[0] != keys[0] {
		t.Fatalf("workload continuation = %+v %+v", nextNet, older)
	}
}

func TestProjectReleaseWorkloadConfigAdoptionKeysOutlivePagination(t *testing.T) {
	activated := time.Unix(1800000000, 0).UTC()
	cutoff := activated.Add(3 * time.Minute)
	const key = "QUEUE_BATCH_SIZE"
	revisions := []state.ConfigRevision{
		{ID: "00000000-0000-4000-8000-000000000014", Revision: 4, CreatedAt: cutoff.Add(time.Minute), Source: state.ConfigSourceEnvBatch,
			Variables: map[string]string{key: "30", "AFTER_CUTOFF": "yes"}},
		{ID: "00000000-0000-4000-8000-000000000013", Revision: 3, CreatedAt: activated.Add(2 * time.Minute), Source: state.ConfigSourceEnvSet,
			Variables: map[string]string{key: "10"}},
		{ID: "00000000-0000-4000-8000-000000000012", Revision: 2, CreatedAt: activated.Add(time.Minute), Source: state.ConfigSourceEnvSet,
			Variables: map[string]string{key: "20"}},
		{ID: "00000000-0000-4000-8000-000000000011", Revision: 1, CreatedAt: activated, Source: state.ConfigSourceBaseline,
			Variables: map[string]string{key: "10"}},
	}
	identity := api.ProjectReleaseWorkloadConfigDiff{AppSlug: "worker", Coverage: api.ProjectReleaseImpactUnavailable,
		Changes: []api.ProjectReleaseEnvironmentConfigChange{}}
	net, rows, keys := compareWorkloadConfigWindow(identity, revisions, activated, cutoff, projectReleaseChangeKey{})
	if net.Coverage != api.ProjectReleaseImpactComplete || net.ChangeCount != 0 || len(rows) != 2 || len(keys) != 1 || keys[0] != key {
		t.Fatalf("restored workload review = %+v, %d rows, keys %v", net, len(rows), keys)
	}
	_, older, olderKeys := compareWorkloadConfigWindow(identity, revisions, activated, cutoff, releaseChangeKey(rows[1]))
	if len(older) != 0 || len(olderKeys) != 1 || olderKeys[0] != key {
		t.Fatalf("adoption keys on continued page = %v, %d rows", olderKeys, len(older))
	}
}
