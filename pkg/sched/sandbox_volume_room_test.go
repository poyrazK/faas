package sched_test

// adr: 20261231023000

import (
	"context"
	"errors"
	"slices"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
)

const roomNodeSilent = "silent"

func (r *sandboxRouter) SandboxVolumeRoom(_ context.Context, nodeID string, req *vmmdpb.SandboxVolumeRoomRequest) (*vmmdpb.SandboxVolumeRoomResponse, error) {
	r.roomMu.Lock()
	defer r.roomMu.Unlock()
	r.roomAsked = append(r.roomAsked, nodeID)
	if slices.Contains(r.volumeFull, roomNodeSilent) {
		return nil, errors.New("node is away")
	}
	if req.GetVolumeGb() > 0 && req.GetVolumeBackupId() != "b1" {
		return nil, errors.New("asked without the volume's stored backup")
	}
	fits := !slices.Contains(r.volumeFull, nodeID)
	return &vmmdpb.SandboxVolumeRoomResponse{Fits: fits, VolumeStored: !fits && !r.volumeOnlyHere}, nil
}

func TestSandboxWithVolumesSkipsFullNodes(t *testing.T) {
	stop := errors.New("placed")
	runner, router, ledger, last, store := sandboxRunnerPoolStoreFixture(t, "base/sandbox-layer-v1-amd64.ext4", "agents-1", "agents-2")
	nodes, err := store.ListComputeNodes(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	var other string
	for _, n := range nodes {
		if n.Name == "agents-1" {
			other = n.ID
		}
	}
	named := []sched.SandboxNamedVolume{{VolumeID: "33333333-3333-4333-8333-333333333333", MountPath: "/data", SizeGB: 5}}
	workspace := func(backup, stored string) func(*sched.SandboxAdmission) {
		return func(a *sched.SandboxAdmission) {
			a.Persistent = true
			a.Volume = sched.SandboxVolume{GB: 5, NodeID: last, BackupID: backup, StoredBackupID: stored}
		}
	}
	for name, tc := range map[string]struct {
		edit  func(*sched.SandboxAdmission)
		full  []string
		want  string // "" is any
		asked int
		only  bool // its node's copy may be the only one
	}{
		"named volume, one full":                      {func(a *sched.SandboxAdmission) { a.NamedVolumes = named }, []string{last}, other, 2, false},
		"named volume, the other full":                {func(a *sched.SandboxAdmission) { a.NamedVolumes = named }, []string{other}, last, 2, false},
		"its own node full":                           {workspace("b1", "b1"), []string{last}, other, 2, false},
		"its own node full with the only copy":        {edit: workspace("b1", "b1"), full: []string{last}, want: last, asked: 2, only: true},
		"another node full: its copy does not matter": {edit: workspace("b1", "b1"), full: []string{other}, want: last, asked: 2, only: true},
		"its own node has room":                       {workspace("b1", "b1"), nil, last, 2, false},
		"its newest backup is only there":             {workspace("b2", "b1"), []string{last}, last, 1, false},
		"all full: a node refuses it":                 {func(a *sched.SandboxAdmission) { a.NamedVolumes = named }, []string{last, other}, "", 2, false},
		"a node that does not answer":                 {workspace("b1", "b1"), []string{roomNodeSilent}, last, 2, false},
		"no volumes: the nodes are not asked":         {func(*sched.SandboxAdmission) {}, []string{last, other}, "", 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			router.volumeFull, router.roomAsked, router.volumeOnlyHere = tc.full, nil, tc.only
			a := sandboxAdmission()
			tc.edit(&a)
			var at string
			err := runner.RunSandbox(context.Background(), a, func(p sched.AgentRunPlacement) error { at = p.NodeID; return stop }, sched.SandboxHooks{}, nil)
			if !errors.Is(err, stop) {
				t.Fatal(err)
			}
			if at == "" || tc.want != "" && at != tc.want {
				t.Fatalf("placed on %q, want %q", at, tc.want)
			}
			if len(router.roomAsked) != tc.asked {
				t.Fatalf("asked %v, want %d nodes", router.roomAsked, tc.asked)
			}
			if ledger.ResidentFor(sched.SandboxInstanceID(a.SandboxID)) {
				t.Fatal("the reservation stayed")
			}
		})
	}
}

// A session one node alone can take goes there, full or not: that node refuses
// it for capacity itself.
func TestSandboxOnlyNodeIsNotAsked(t *testing.T) {
	runner, router, _, last, _ := sandboxRunnerLargeFixture(t, "base/sandbox-layer-v1-amd64.ext4", []string{"agents-2"}, "agents-1", "agents-2")
	router.volumeFull = []string{last}
	a := sandboxAdmission()
	a.Plan, a.Persistent, a.RAMMB, a.VCPU = api.PlanScale, true, api.SandboxLargeShapeRAMMB+api.AgentRunRAMMBMin, 4
	a.Volume = sched.SandboxVolume{GB: 5}
	stop := errors.New("placed")
	var at string
	err := runner.RunSandbox(context.Background(), a, func(p sched.AgentRunPlacement) error { at = p.NodeID; return stop }, sched.SandboxHooks{}, nil)
	if !errors.Is(err, stop) || at != last || len(router.roomAsked) != 0 {
		t.Fatalf("placed on %q after asking %v: %v", at, router.roomAsked, err)
	}
}
