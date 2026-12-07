package state_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261204195146 — a developer layer handed off before its upload is
// pending on one node until imaged clears it, or lost; a clear or loss for
// another key leaves the record alone, and the pending list is per node.
func exerciseDeploymentLayerUploads(t *testing.T, store contractTestStore) {
	t.Helper()
	ctx := context.Background()
	acct, err := store.CreateAccount(ctx, uuid.NewString()+"@layer-upload.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "layer-" + uuid.NewString()[:8], Type: state.AppTypeApp, RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	deployment := func() state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("d", 64), Status: state.DeployImaging})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	nodeA, nodeB := uuid.NewString(), uuid.NewString()
	first, second, third := deployment(), deployment(), deployment()

	if _, err := store.DeploymentLayerUpload(ctx, first.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("no record: err = %v, want ErrNotFound", err)
	}
	for _, d := range []state.Deployment{first, second} {
		if err := store.MarkDeploymentLayerPending(ctx, d.ID, nodeA, "layers/"+d.ID+".ext4"); err != nil {
			t.Fatalf("MarkDeploymentLayerPending: %v", err)
		}
	}
	if err := store.MarkDeploymentLayerPending(ctx, third.ID, nodeB, "layers/"+third.ID+".ext4"); err != nil {
		t.Fatalf("MarkDeploymentLayerPending: %v", err)
	}
	got, err := store.DeploymentLayerUpload(ctx, first.ID)
	if err != nil || got.NodeID != nodeA || got.State != state.DeploymentLayerPending || got.LayerKey != "layers/"+first.ID+".ext4" {
		t.Fatalf("pending record = %+v, %v", got, err)
	}
	pending, err := store.PendingDeploymentLayerUploads(ctx, nodeA)
	if err != nil || len(pending) != 2 || pending[0].DeploymentID != first.ID || pending[1].DeploymentID != second.ID {
		t.Fatalf("pending on A = %+v, %v; want first, second", pending, err)
	}

	// Another key leaves the record pending.
	if err := store.ClearDeploymentLayerUpload(ctx, first.ID, "layers/other.ext4"); err != nil {
		t.Fatal(err)
	}
	if lost, err := store.MarkDeploymentLayerLost(ctx, first.ID, "layers/other.ext4"); err != nil || lost {
		t.Fatalf("lost for another key = %v, %v; want false", lost, err)
	}
	if got, err := store.DeploymentLayerUpload(ctx, first.ID); err != nil || got.State != state.DeploymentLayerPending {
		t.Fatalf("after foreign clear = %+v, %v; want pending", got, err)
	}

	// Uploaded: no record.
	if err := store.ClearDeploymentLayerUpload(ctx, first.ID, "layers/"+first.ID+".ext4"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeploymentLayerUpload(ctx, first.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("after clear: err = %v, want ErrNotFound", err)
	}

	// Lost: stays, is not pending, and a late clear does not erase it.
	if lost, err := store.MarkDeploymentLayerLost(ctx, second.ID, "layers/"+second.ID+".ext4"); err != nil || !lost {
		t.Fatalf("MarkDeploymentLayerLost = %v, %v; want true", lost, err)
	}
	if err := store.ClearDeploymentLayerUpload(ctx, second.ID, "layers/"+second.ID+".ext4"); err != nil {
		t.Fatal(err)
	}
	if got, err := store.DeploymentLayerUpload(ctx, second.ID); err != nil || got.State != state.DeploymentLayerLost {
		t.Fatalf("lost record = %+v, %v", got, err)
	}
	if pending, err := store.PendingDeploymentLayerUploads(ctx, nodeA); err != nil || len(pending) != 0 {
		t.Fatalf("pending on A after clear and loss = %+v, %v; want none", pending, err)
	}
	if pending, err := store.PendingDeploymentLayerUploads(ctx, nodeB); err != nil || len(pending) != 1 || pending[0].DeploymentID != third.ID {
		t.Fatalf("pending on B = %+v, %v; want third", pending, err)
	}

	// A rebuild of the same deployment marks it pending again.
	if err := store.MarkDeploymentLayerPending(ctx, second.ID, nodeB, "layers/"+second.ID+"-2.ext4"); err != nil {
		t.Fatal(err)
	}
	if got, err := store.DeploymentLayerUpload(ctx, second.ID); err != nil || got.State != state.DeploymentLayerPending || got.NodeID != nodeB {
		t.Fatalf("re-marked record = %+v, %v; want pending on B", got, err)
	}
}

func TestMemStoreDeploymentLayerUploads(t *testing.T) {
	exerciseDeploymentLayerUploads(t, state.NewMemStore())
}

func TestPgStoreDeploymentLayerUploads(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(context.Background(), pool); err != nil {
		t.Fatalf("db.MigrateUp: %v", err)
	}
	exerciseDeploymentLayerUploads(t, state.NewPgStore(pool))
}
