package sched_test

// adr: 20270101161500 — a session on a draining node is copied to another
// while it runs, holds room there, and its pause capture goes straight to
// it; whatever fails leaves the ordinary evacuation.

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// moveVMMDs are the pool's vmmds; each call is logged as "node op key<-base".
type moveVMMDs struct {
	mu    sync.Mutex
	calls []string
	// sent are the rounds' sizes, in order; captureErr and finalErr fail a
	// round's capture and the hand-over's pull.
	sent                 []int64
	captureErr, finalErr error
	// baseErr fails the hand-over's pull only when it names a base.
	baseErr              error
	volumeBytes          int64
	finals               []*vmmdpb.PullSandboxMoveRequest
	captures             int
}

func (v *moveVMMDs) log(format string, args ...any) {
	v.calls = append(v.calls, fmt.Sprintf(format, args...))
}

type moveVMMD struct {
	*moveVMMDs
	node string
}

func (v moveVMMD) CaptureSandboxMove(_ context.Context, req *vmmdpb.CaptureSandboxMoveRequest) (*vmmdpb.CaptureSandboxMoveResponse, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.captureErr != nil {
		return nil, v.captureErr
	}
	v.captures++
	key := fmt.Sprintf("round-%d", v.captures)
	v.log("%s capture %s for %s", v.node, key, req.GetTargetNode())
	return &vmmdpb.CaptureSandboxMoveResponse{StorageKey: key, FcVersion: "1.10.0", VolumeBytes: v.volumeBytes}, nil
}

func (v moveVMMD) OfferSandboxMove(_ context.Context, req *vmmdpb.OfferSandboxMoveRequest) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.log("%s offer %s to %s", v.node, req.GetStorageKey(), req.GetTargetNode())
	return nil
}

func (v moveVMMD) PullSandboxMove(_ context.Context, req *vmmdpb.PullSandboxMoveRequest) (*vmmdpb.PullSandboxMoveResponse, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.log("%s pull %s<-%s from %s", v.node, req.GetStorageKey(), req.GetBaseStorageKey(), req.GetSourceNode())
	if req.GetFinal() {
		v.finals = append(v.finals, req)
		if v.baseErr != nil && req.GetBaseStorageKey() != "" {
			return nil, v.baseErr
		}
		return &vmmdpb.PullSandboxMoveResponse{SentBytes: 1}, v.finalErr
	}
	sent := v.sent[min(v.captures, len(v.sent))-1]
	return &vmmdpb.PullSandboxMoveResponse{SentBytes: sent}, nil
}

func (v moveVMMD) DropSandboxMove(_ context.Context, req *vmmdpb.DropSandboxMoveRequest) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.log("%s drop %s", v.node, req.GetStorageKeys()[0])
	return nil
}

// movingRouter runs a session that pauses as soon as it is evacuated, as
// agentd has it do.
type movingRouter struct {
	*sandboxRouter
	vmmds *moveVMMDs
	names map[string]string
	pause chan struct{}
	// paused is the pause capture vmmd reports.
	paused sched.SandboxPaused
}

func (r *movingRouter) SandboxMoves(_ context.Context, node string) (sched.SandboxMoveClient, error) {
	return moveVMMD{r.vmmds, r.names[node]}, nil
}

func (r *movingRouter) RunSandbox(ctx context.Context, node string, spec sched.SandboxSpec, hooks sched.SandboxHooks, _ <-chan sched.SandboxControl) error {
	r.nodeID, r.spec = node, spec
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.pause:
	}
	return hooks.Paused(ctx, r.paused)
}

type moveOutcome struct {
	evacuation sched.SandboxEvacuation
	paused     sched.SandboxPaused
	// reserved: room was held on the other node while the session paused.
	reserved bool
}

const moveRounds = int64(api.SandboxMoveSettledBytes)

// moveSession runs a session on one of two nodes, drains it, and returns what
// agentd was told.
func moveSession(t *testing.T, a sched.SandboxAdmission, vmmds *moveVMMDs, change func(*state.MemStore, map[string]string)) moveOutcome {
	t.Helper()
	prev := *sched.SandboxDrainCheckEvery
	*sched.SandboxDrainCheckEvery = 5 * time.Millisecond
	t.Cleanup(func() { *sched.SandboxDrainCheckEvery = prev })
	ctx := context.Background()
	store := state.NewMemStore()
	ids, names := map[string]string{}, map[string]string{}
	for _, name := range []string{"agents-1", "agents-2"} {
		n, err := store.UpsertComputeNode(ctx, state.ComputeNode{Name: name, TargetURL: "tcp://" + name + ":50051",
			VPCPUs: 20, MemMB: 64000, MaxConcurrency: 200, AdmissionCeilingMB: 47600, VCPUBudget: 40, Active: true})
		if err != nil {
			t.Fatal(err)
		}
		ids[name], names[n.ID] = n.ID, name
	}
	ledger := sched.NewNodeLedger()
	engine, err := sched.NewEngine(ctx, store, ledger, nil, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	router := &movingRouter{sandboxRouter: &sandboxRouter{agentRouter: &agentRouter{ledger: ledger}}, vmmds: vmmds, names: names,
		pause: make(chan struct{}), paused: sched.SandboxPaused{VolumeBackupID: a.Volume.BackupID,
			Snapshot: sched.AgentRunSnapshot{StorageKey: "pause", FCVersion: "1.10.0"}}}
	runner, err := sched.NewAgentRunner(engine, router, sched.AgentRunConfig{BaseKey: "base/agent-base.ext4", LayerKey: "layer/agent.ext4",
		SandboxLayerKey: "base/sandbox-layer-v1-amd64.ext4", Nodes: []string{"agents-1", "agents-2"}, SandboxLiveMove: true})
	if err != nil {
		t.Fatal(err)
	}
	var out moveOutcome
	placed := func(p sched.AgentRunPlacement) error {
		if change != nil {
			change(store, ids)
		}
		return store.NodeSetLifecycle(ctx, p.NodeID, state.NodeLifecycleActive, state.NodeLifecycleDraining)
	}
	hooks := sched.SandboxHooks{
		Evacuate: func(_ context.Context, e sched.SandboxEvacuation) error {
			out.evacuation = e
			out.reserved = ledger.ResidentFor("sandbox-move-" + a.SandboxID)
			close(router.pause)
			return nil
		},
		Paused: func(_ context.Context, p sched.SandboxPaused) error {
			out.paused = p
			if ledger.ResidentFor("sandbox-move-" + a.SandboxID) {
				t.Error("the other node's room is still held when agentd asks for it")
			}
			return nil
		},
	}
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := runner.RunSandbox(runCtx, a, placed, hooks, make(chan sched.SandboxControl)); err != nil {
		t.Fatal(err)
	}
	if out.paused.HeldNodeID != "" && out.paused.HeldNodeID == router.nodeID {
		t.Fatal("the session was handed to the node it left")
	}
	return out
}

func TestSandboxMovesLiveOffADrainingNode(t *testing.T) {
	vmmds := &moveVMMDs{sent: []int64{100 * moveRounds, 4 * moveRounds, moveRounds / 2}}
	out := moveSession(t, sandboxAdmission(), vmmds, nil)
	if !out.evacuation.LiveMove || !out.reserved || out.paused.HeldNodeID == "" {
		t.Fatalf("move = %+v", out)
	}
	vmmds.mu.Lock()
	defer vmmds.mu.Unlock()
	if vmmds.captures != 3 {
		t.Fatalf("%d rounds, want 3: each until little is left", vmmds.captures)
	}
	if f := vmmds.finals; len(f) != 1 || f[0].GetStorageKey() != "pause" || f[0].GetBaseStorageKey() != "round-3" || f[0].GetHasVolume() {
		t.Fatalf("hand-over = %v", f)
	}
}

func TestSandboxMoveFallsBack(t *testing.T) {
	refused := status.Error(codes.FailedPrecondition, "cannot move")
	cases := []struct {
		name     string
		a        sched.SandboxAdmission
		vmmds    *moveVMMDs
		change   func(*state.MemStore, map[string]string)
		live     bool
		rounds   int
		wantHeld bool
	}{
		{name: "an old or refusing vmmd", a: sandboxAdmission(), vmmds: &moveVMMDs{captureErr: refused}},
		{name: "a frozen session moves without rounds", a: sandboxAdmission(),
			vmmds: &moveVMMDs{captureErr: status.Error(codes.Aborted, "frozen")}, live: true, wantHeld: true},
		{name: "the volume is too large", a: sandboxAdmission(),
			vmmds: &moveVMMDs{sent: []int64{1}, volumeBytes: api.SandboxMoveVolumeBytesMax + 1}, rounds: 1},
		{name: "the hand-over fails", a: sandboxAdmission(),
			vmmds: &moveVMMDs{sent: []int64{1}, finalErr: status.Error(codes.Unavailable, "gone")}, live: true, rounds: 1},
		{name: "the last round expired", a: sandboxAdmission(),
			vmmds: &moveVMMDs{sent: []int64{1}, baseErr: status.Error(codes.Unavailable, "no such round")}, live: true, rounds: 1, wantHeld: true},
		{name: "the next node lacks the disk", a: sandboxAdmission(),
			vmmds: &moveVMMDs{sent: []int64{1}, baseErr: status.Error(codes.ResourceExhausted, "disk")}, live: true, rounds: 1},
		{name: "rounds stop when they no longer shrink", a: sandboxAdmission(),
			vmmds: &moveVMMDs{sent: []int64{10 * moveRounds, 9 * moveRounds, 1}}, live: true, rounds: 2, wantHeld: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := moveSession(t, tc.a, tc.vmmds, tc.change)
			tc.vmmds.mu.Lock()
			defer tc.vmmds.mu.Unlock()
			if out.evacuation.Reason != sched.SandboxEvacuateNodeDraining || out.evacuation.LiveMove != tc.live ||
				(out.paused.HeldNodeID != "") != tc.wantHeld || tc.vmmds.captures != tc.rounds {
				t.Fatalf("outcome %+v after %d rounds; calls %v", out, tc.vmmds.captures, tc.vmmds.calls)
			}
		})
	}
}

// Another node that cannot restore this CPU's memory, or none at all, leaves
// the evacuation through the shared store.
func TestSandboxMoveNeedsACompatibleNode(t *testing.T) {
	vmmds := &moveVMMDs{sent: []int64{1}}
	out := moveSession(t, sandboxAdmission(), vmmds, func(store *state.MemStore, ids map[string]string) {
		for name, id := range ids {
			n, err := store.ComputeNodeByID(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			n.CPUModel = "cpu of " + name
			if _, err := store.UpsertComputeNode(context.Background(), n); err != nil {
				t.Fatal(err)
			}
		}
	})
	if out.evacuation.LiveMove || out.paused.HeldNodeID != "" || len(vmmds.calls) != 0 {
		t.Fatalf("moved to another CPU: %+v, calls %v", out, vmmds.calls)
	}
}

func TestSandboxMoveCarriesTheVolume(t *testing.T) {
	a := sandboxAdmission()
	a.Persistent = true
	a.Volume = sched.SandboxVolume{GB: 10, BackupID: "9e1b1f0e-58a5-4d0b-8f36-0f5b7f6a1c22"}
	vmmds := &moveVMMDs{sent: []int64{1}, volumeBytes: 1 << 20}
	if out := moveSession(t, a, vmmds, nil); out.paused.HeldNodeID == "" {
		t.Fatalf("move = %+v; calls %v", out, vmmds.calls)
	}
	if f := vmmds.finals[0]; !f.GetHasVolume() || f.GetVolumeBackupId() != a.Volume.BackupID {
		t.Fatalf("hand-over = %v", f)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		vmmds.mu.Lock()
		dropped := true
		for _, want := range []string{"agents-1 drop round-1", "agents-2 drop round-1", "agents-1 drop pause"} {
			dropped = dropped && slices.Contains(vmmds.calls, want)
		}
		vmmds.mu.Unlock()
		if dropped {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the last round was not deleted on both nodes, or the pause capture is still offered: %v", vmmds.calls)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
