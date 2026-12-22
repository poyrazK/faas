package sched_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

type pendingLayerFixture struct {
	store       *state.MemStore
	engine      *sched.Engine
	devApp      state.App
	devDep      state.Deployment
	prodApp     state.App
	prodDep     state.Deployment
	owner, peer string
}

func newPendingLayerFixture(t *testing.T) pendingLayerFixture {
	t.Helper()
	ctx := t.Context()
	t.Cleanup(sched.SetPendingLayerPollForTest(5 * time.Millisecond))
	st := state.NewMemStore()
	acct, err := st.CreateAccount(ctx, "pending-layer@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app := func(slug, previewOf string) (state.App, state.Deployment) {
		t.Helper()
		a, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: slug, Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2, PreviewOfSlug: previewOf, NodeID: "node-a"})
		if err != nil {
			t.Fatal(err)
		}
		d, err := st.CreateDeployment(ctx, state.Deployment{AppID: a.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("d", 64), Status: state.DeployImaging})
		if err != nil {
			t.Fatal(err)
		}
		return a, d
	}
	f := pendingLayerFixture{store: st, owner: "node-a", peer: "node-b"}
	f.devApp, f.devDep = app("dev-env", "web")
	f.prodApp, f.prodDep = app("web", "")
	engine, err := sched.NewEngine(ctx, st, sched.NewNodeLedger(), nil, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.engine = engine.WithOwnerNodeID(f.owner)
	return f
}

func (f pendingLayerFixture) pend(t *testing.T, dep state.Deployment, node string) string {
	t.Helper()
	key := "apps/" + dep.ID + ".ext4"
	if err := f.store.MarkDeploymentLayerPending(t.Context(), dep.ID, node, key); err != nil {
		t.Fatal(err)
	}
	return key
}

// clearAfter clears the record as imaged does when the upload completes.
func (f pendingLayerFixture) clearAfter(t *testing.T, dep state.Deployment, key string, d time.Duration) {
	t.Helper()
	go func() {
		time.Sleep(d)
		_ = f.store.ClearDeploymentLayerUpload(context.Background(), dep.ID, key)
	}()
}

// adr: 20261204195146 — while a developer layer's upload runs, its boots are
// placed only on the node holding it; production deployments never read the
// record.
func TestPendingLayerPinsPlacementToItsNode(t *testing.T) {
	f := newPendingLayerFixture(t)
	ctx := t.Context()
	base := sched.Request{AppID: f.devApp.ID, RAMMB: 256}

	if r, err := f.engine.WithPendingLayerPlacementForTest(ctx, base, f.devApp, f.devDep); err != nil || r.PendingLayerNodeID != "" {
		t.Fatalf("no record: pin = %q, %v; want none", r.PendingLayerNodeID, err)
	}
	f.pend(t, f.devDep, f.owner)
	r, err := f.engine.WithPendingLayerPlacementForTest(ctx, base, f.devApp, f.devDep)
	if err != nil || r.PendingLayerNodeID != f.owner {
		t.Fatalf("pending on the owner: pin = %q, %v; want %s", r.PendingLayerNodeID, err, f.owner)
	}

	node := func(id string) state.ComputeNode {
		return state.ComputeNode{ID: id, Name: id, Active: true, AdmissionCeilingMB: 4096, VCPUBudget: 16}
	}
	nodes := []state.ComputeNode{node(f.owner), node(f.peer)}
	used := map[string]int64{f.owner: 3000}
	if p, err := sched.ChoosePlacement(nodes, used, nil, r); err != nil || p.NodeID != f.owner {
		t.Fatalf("pinned placement = %+v, %v; want %s", p, err, f.owner)
	}
	r.PendingLayerNodeID = "gone"
	if _, err := sched.ChoosePlacement(nodes, used, nil, r); err == nil || !strings.Contains(fmt.Sprint(sched.AdmissionBlockers(err)), "pending_layer_node") {
		t.Fatalf("pinned to an absent node: err = %v; want a pending_layer_node refusal", err)
	}

	// Production deployments keep their placement, whatever the table says.
	f.pend(t, f.prodDep, f.peer)
	if r, err := f.engine.WithPendingLayerPlacementForTest(ctx, base, f.prodApp, f.prodDep); err != nil || r.PendingLayerNodeID != "" {
		t.Fatalf("production deployment: pin = %q, %v; want none", r.PendingLayerNodeID, err)
	}
}

// adr: 20261204195146 — a boot that cannot fit on the layer's node, or whose
// scheduler is on another node, waits for the upload and then places
// anywhere; a lost layer refuses the boot.
func TestPendingLayerWaitsForTheUploadOrRefusesWhenLost(t *testing.T) {
	f := newPendingLayerFixture(t)
	ctx := t.Context()
	base := sched.Request{AppID: f.devApp.ID, RAMMB: 256}

	// The owner's node is full: wait, then unpin.
	key := f.pend(t, f.devDep, f.owner)
	r, err := f.engine.WithPendingLayerPlacementForTest(ctx, base, f.devApp, f.devDep)
	if err != nil {
		t.Fatal(err)
	}
	full := api.ErrCapacity("node full")
	if retry, err := f.engine.RetryPendingLayerPlacementForTest(ctx, &base, f.devDep.ID, full); err != nil || retry {
		t.Fatalf("unpinned capacity refusal: retry = %v, %v; want no retry", retry, err)
	}
	f.clearAfter(t, f.devDep, key, 30*time.Millisecond)
	if retry, err := f.engine.RetryPendingLayerPlacementForTest(ctx, &r, f.devDep.ID, full); err != nil || !retry || r.PendingLayerNodeID != "" {
		t.Fatalf("pinned capacity refusal: retry = %v, pin = %q, %v; want an unpinned retry", retry, r.PendingLayerNodeID, err)
	}

	// Pending on another node: this scheduler cannot verify it, so it waits.
	key = f.pend(t, f.devDep, f.peer)
	f.clearAfter(t, f.devDep, key, 30*time.Millisecond)
	if r, err := f.engine.WithPendingLayerPlacementForTest(ctx, base, f.devApp, f.devDep); err != nil || r.PendingLayerNodeID != "" {
		t.Fatalf("pending on another node: pin = %q, %v; want none after the upload", r.PendingLayerNodeID, err)
	}

	// The control plane's schedd has no owner node and is on no compute node,
	// so it waits for the upload too.
	central, err := sched.NewEngine(ctx, f.store, sched.NewNodeLedger(), nil, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	key = f.pend(t, f.devDep, f.owner)
	f.clearAfter(t, f.devDep, key, 30*time.Millisecond)
	if r, err := central.WithPendingLayerPlacementForTest(ctx, base, f.devApp, f.devDep); err != nil || r.PendingLayerNodeID != "" {
		t.Fatalf("control plane scheduler: pin = %q, %v; want none after the upload", r.PendingLayerNodeID, err)
	}

	// Lost: refused with layer_lost, also while waiting.
	key = f.pend(t, f.devDep, f.owner)
	if _, err := f.store.MarkDeploymentLayerLost(ctx, f.devDep.ID, key); err != nil {
		t.Fatal(err)
	}
	var problem *api.Problem
	if _, err := f.engine.WithPendingLayerPlacementForTest(ctx, base, f.devApp, f.devDep); !errors.As(err, &problem) || problem.Code != api.CodeLayerLost {
		t.Fatalf("lost layer: err = %v; want %s", err, api.CodeLayerLost)
	}
	key = f.pend(t, f.devDep, f.peer)
	go func() {
		time.Sleep(30 * time.Millisecond)
		_, _ = f.store.MarkDeploymentLayerLost(context.Background(), f.devDep.ID, key)
	}()
	if _, err := f.engine.WithPendingLayerPlacementForTest(ctx, base, f.devApp, f.devDep); !errors.As(err, &problem) || problem.Code != api.CodeLayerLost {
		t.Fatalf("lost while waiting: err = %v; want %s", err, api.CodeLayerLost)
	}
}
