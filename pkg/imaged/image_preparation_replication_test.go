package imaged

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

type checkpointReplicator struct {
	keys []string
	fail bool
}

func (r *checkpointReplicator) Replicate(_ context.Context, key string) error {
	r.keys = append(r.keys, key)
	if r.fail {
		return errors.New("transfer interrupted")
	}
	return nil
}

func TestImagePreparationReplicatesOnce(t *testing.T) {
	store, app, dep := imagePreparationFixture(t, "memory")
	notif := &fakeNotifier{}
	rep := &noticeOrderReplicator{notif: notif}
	scans := 0
	h := imagePreparationHandler(t, store, &fakeBuilder{bytesOut: 9}, notif, &scans).WithArtifactReplicator(rep)
	payload := snapshotBootPayload{AppID: app.ID, DeploymentID: dep.ID}
	if err := h.handleSnapshotBoot(t.Context(), payload); err != nil {
		t.Fatal(err)
	}
	assertLayerPublishedAfterReplication(t, notif, rep, app.ID, dep.ID)
	if len(rep.sent) != 1 || scans != 1 {
		t.Fatalf("transfers=%d scans=%d, want one of each", len(rep.sent), scans)
	}
}

func TestImagePreparationFirstTransferFailureKeepsInput(t *testing.T) {
	store, app, dep := imagePreparationFixture(t, "memory")
	rep, notif := &checkpointReplicator{fail: true}, &fakeNotifier{}
	scans := 0
	h := imagePreparationHandler(t, store, &fakeBuilder{bytesOut: 9}, notif, &scans).WithArtifactReplicator(rep)
	if err := h.handleSnapshotBoot(t.Context(), snapshotBootPayload{AppID: app.ID, DeploymentID: dep.ID}); err == nil {
		t.Fatal("ignored a failed transfer")
	}
	got, err := store.DeploymentByID(t.Context(), dep.ID)
	if err != nil || got.RootfsKey != "builder/input" || len(rep.keys) != 1 || scans != 0 ||
		findNotify(notif, db.NotifyLayerPublished) != nil || findNotify(notif, db.NotifySnapshotPrime) != nil {
		t.Fatalf("failed transfer: key=%q transfers=%v scans=%d err=%v", got.RootfsKey, rep.keys, scans, err)
	}
}

func TestImagePreparationRetriesReplicationWithoutRebuilding(t *testing.T) {
	store, app, dep := imagePreparationFixture(t, "memory")
	builder, notif := &fakeBuilder{bytesOut: 9}, &fakeNotifier{}
	rep := &checkpointReplicator{}
	scans := 0
	crashing := &crashingImageStore{
		Store: store, DeploymentImagePreparationStore: store.(state.DeploymentImagePreparationStore),
		DeploymentActivationLocker: store.(state.DeploymentActivationLocker), crash: "layer_published",
	}
	h := imagePreparationHandler(t, crashing, builder, notif, &scans).WithArtifactReplicator(rep)
	payload := snapshotBootPayload{AppID: app.ID, DeploymentID: dep.ID}
	assertImageCrash(t, func() { _ = h.handleSnapshotBoot(t.Context(), payload) })
	stopped, err := store.DeploymentByID(t.Context(), dep.ID)
	if err != nil || stopped.Status.IsTerminal() || len(rep.keys) != 1 || rep.keys[0] != stopped.RootfsKey || stopped.RootfsKey == "builder/input" {
		t.Fatalf("missing published checkpoint: status=%s key=%q transfers=%v err=%v", stopped.Status, stopped.RootfsKey, rep.keys, err)
	}
	rep.fail = true
	restarted := imagePreparationHandler(t, store, builder, notif, &scans).WithArtifactReplicator(rep)
	restarted.appsRoot = h.appsRoot
	if err := restarted.handleSnapshotBoot(t.Context(), payload); !errors.Is(err, errImagePreparationRecovery) {
		t.Fatalf("failed transfer was not recoverable: %v", err)
	}
	if len(rep.keys) != 2 || rep.keys[1] != stopped.RootfsKey || scans != 0 || findNotify(notif, db.NotifyLayerPublished) != nil || findNotify(notif, db.NotifySnapshotPrime) != nil {
		t.Fatal("failed transfer advanced to verification or boot")
	}
	rep.fail = false
	if err := restarted.handleSnapshotBoot(t.Context(), payload); err != nil {
		t.Fatal(err)
	}
	if len(rep.keys) != 3 || rep.keys[2] != stopped.RootfsKey || len(builder.calls) != 1 || scans != 1 ||
		findNotify(notif, db.NotifyLayerPublished) == nil || findNotify(notif, db.NotifySnapshotPrime) == nil {
		t.Fatalf("after recovery transfers=%v builds=%d scans=%d", rep.keys, len(builder.calls), scans)
	}
}

func TestImagePreparationRecordsOnlySuccessfulMainTransfer(t *testing.T) {
	rep := &checkpointReplicator{}
	h := (&Handler{}).WithArtifactReplicator(rep)
	const main = "apps/app/dep.ext4"
	const sidecar = "apps/app/dep-worker.ext4"
	p := &imagePublication{deploymentID: "dep", key: main}
	ctx := context.WithValue(t.Context(), imagePublicationKey{}, p)
	rep.fail = true
	if err := h.replicateAssembledLayer(ctx, main); err == nil || p.replicatedKey != "" {
		t.Fatalf("failed transfer recorded as successful: key=%q err=%v", p.replicatedKey, err)
	}
	rep.fail = false
	rep.keys = nil
	if err := h.replicateAssembledLayer(ctx, main); err != nil {
		t.Fatal(err)
	}
	if err := h.replicateLayer(ctx, sidecar); err != nil {
		t.Fatal(err)
	}
	if err := h.replicateAssembledLayer(t.Context(), main); err != nil {
		t.Fatal(err)
	}
	if len(rep.keys) != 3 || rep.keys[0] != main || rep.keys[1] != sidecar || rep.keys[2] != main || p.replicatedKey != main {
		t.Fatalf("transfers=%v captured=%q", rep.keys, p.replicatedKey)
	}
}
