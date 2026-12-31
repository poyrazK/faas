package sched_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type deploymentVolumes []agentstore.DeploymentVolume

func (v deploymentVolumes) DeploymentVolumes(context.Context, string) ([]agentstore.DeploymentVolume, error) {
	return v, nil
}

// volumeNodesVMM answers PrepareAppVolumes per node.
type volumeNodesVMM struct {
	*sched.FakeVMM
	answer func(node string) error

	mu    sync.Mutex
	asked []string
}

func (v *volumeNodesVMM) PrepareAppVolumes(_ context.Context, node, _ string, vols []agentstore.DeploymentVolume) error {
	v.mu.Lock()
	v.asked = append(v.asked, node)
	v.mu.Unlock()
	if len(vols) != 1 || vols[0].VersionID != "version" {
		return fmt.Errorf("asked for %v", vols)
	}
	return v.answer(node)
}

// A deployment's volumes are copied before it takes an instance: the prime
// goes where a copy is, waits while one is being made, and fails only when no
// node can hold them.
func TestPrepareDeploymentVolumes(t *testing.T) {
	vols := deploymentVolumes{{VolumeID: "volume", VersionID: "version", MountPath: "/models"}}
	all := func(err error) func(string) error { return func(string) error { return err } }
	tests := []struct {
		name      string
		vols      deploymentVolumes
		answer    func(node string) error
		wantErr   error
		wantNodes int
		wantCode  string
		wantAsked int
	}{
		{name: "none", answer: all(errors.New("asked")), wantAsked: 0},
		{name: "ready", vols: vols, answer: all(nil), wantNodes: 1, wantAsked: 1},
		{name: "copying", vols: vols, answer: all(context.DeadlineExceeded), wantErr: sched.ErrAppVolumesPreparing, wantAsked: 1},
		{name: "no room", vols: vols, answer: all(sched.ErrAppVolumesNoRoom), wantErr: sched.ErrAppVolumesNoRoom, wantCode: api.CodeVolumesNotPlaced, wantAsked: 1},
		{name: "old vmmd", vols: vols, answer: all(sched.ErrAppVolumesUnsupported), wantErr: sched.ErrAppVolumesUnsupported, wantCode: api.CodeVolumesNotPlaced, wantAsked: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := rolloutRecoveryStore(t, "memory")
			app, d := primeAttemptWorker(t, s)
			vmm := &volumeNodesVMM{FakeVMM: &sched.FakeVMM{}, answer: tc.answer}
			e := sched.XNewEngine(t, s, vmm, &sched.FakeNotifier{}, "1.10.0").WithDeploymentVolumes(tc.vols)
			nodes, err := e.PrepareDeploymentVolumes(t.Context(), app.ID, d.ID)
			if tc.wantErr == nil && err != nil || !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if p := api.AsProblem(err); tc.wantCode != "" && (p == nil || p.Code != tc.wantCode) {
				t.Fatalf("problem = %v, want %s", p, tc.wantCode)
			}
			if len(nodes) != tc.wantNodes || len(vmm.asked) < tc.wantAsked || tc.wantAsked == 0 && len(vmm.asked) > 0 {
				t.Fatalf("nodes %v, asked %v", nodes, vmm.asked)
			}
			for _, n := range nodes {
				if !slices.Contains(vmm.asked, n) {
					t.Fatalf("prefers %s, asked only %v", n, vmm.asked)
				}
			}
		})
	}
}

// The prime boots only where the copies are: a boot elsewhere waits for the
// download, or fails where there is no room for it.
func TestPlacementKeepsToTheVolumesNodes(t *testing.T) {
	nodes := []state.ComputeNode{
		{ID: "owner", Active: true, AdmissionCeilingMB: 4096, VCPUBudget: 160, VPCPUs: 8},
		{ID: "copy", Active: true, AdmissionCeilingMB: 4096, VCPUBudget: 160, VPCPUs: 8},
	}
	r := sched.Request{AppID: "app", Plan: api.PlanPro, RAMMB: 1024, VCPU: 1, PreferredNodeID: "owner", VolumeNodeIDs: []string{"copy"}}
	p, err := sched.ChoosePlacement(nodes, map[string]int64{"copy": 2048}, nil, r)
	if err != nil || p.NodeID != "copy" {
		t.Fatalf("placed on %q, %v", p.NodeID, err)
	}
	if p, err := sched.ChoosePlacement(nodes, map[string]int64{"copy": 4096}, nil, r); err == nil {
		t.Fatalf("placed on %s, without the volumes", p.NodeID)
	}
}

// A full node with the copies does not hold the deployment: the next try
// copies them to one with room.
func TestPrimeCopiesVolumesWhereThereIsRoom(t *testing.T) {
	ctx := t.Context()
	s := rolloutRecoveryStore(t, "memory")
	app, d := primeAttemptWorker(t, s)
	full, err := s.UpsertComputeNode(ctx, state.ComputeNode{ID: uuid.NewString(), Name: "full", TargetURL: "unix:///full", Active: true, AdmissionCeilingMB: 16, VCPUBudget: 160, VPCPUs: 8})
	if err != nil {
		t.Fatal(err)
	}
	vmm := &volumeNodesVMM{FakeVMM: &sched.FakeVMM{}, answer: func(node string) error {
		if node == full.ID || node == full.Name {
			return nil
		}
		return context.DeadlineExceeded
	}}
	e := sched.XNewEngine(t, s, vmm, &sched.FakeNotifier{}, "1.10.0").WithDeploymentVolumes(deploymentVolumes{{VolumeID: "volume", VersionID: "version", MountPath: "/models"}})
	if err := e.PrimeWithVolumes(ctx, app.ID, d.ID); !errors.Is(err, sched.ErrAppVolumesPreparing) {
		t.Fatalf("prime beside a full node = %v", err)
	}
	vmm.answer = func(string) error { return nil }
	vmm.asked = nil
	nodes, err := e.PrepareDeploymentVolumes(ctx, app.ID, d.ID)
	if err != nil || len(nodes) != 1 || nodes[0] == full.ID {
		t.Fatalf("then asks %v for the volumes, ready on %v, %v", vmm.asked, nodes, err)
	}
}

// A long copy is waited for outside the prime slots, and the deployment is
// primed when it ends.
func TestPrimeSlotsAreFreeWhileVolumesAreCopied(t *testing.T) {
	s := rolloutRecoveryStore(t, "memory")
	vols := deploymentVolumes{{VolumeID: "volume", VersionID: "version", MountPath: "/models"}}
	copied := make(chan struct{})
	vmm := &waitingVMM{FakeVMM: &sched.FakeVMM{}, copied: copied}
	e := sched.XNewEngine(t, s, vmm, &sched.FakeNotifier{}, "1.10.0").WithDeploymentVolumes(vols)
	l := sched.NewLoop(nil, e, sched.TestLog())
	app, d := primeAttemptWorker(t, s)
	if got := l.DispatchPrime(t.Context(), app.ID, d.ID); got != "queued" {
		t.Fatalf("first prime %s", got)
	}
	deadline := time.Now().Add(20 * time.Second)
	for l.InFlight("prime") > 0 || l.InFlight("prime_volumes") != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("primes %d, waits %d", l.InFlight("prime"), l.InFlight("prime_volumes"))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if vmm.booted() != 0 {
		t.Fatal("booted without its volumes")
	}
	close(copied)
	l.WaitPrimes()
	if vmm.booted() == 0 {
		t.Fatal("the deployment was not primed once its volumes were copied")
	}
}

// waitingVMM has the volumes once copied is closed.
type waitingVMM struct {
	*sched.FakeVMM
	copied chan struct{}
	boots  atomic.Int32
}

func (v *waitingVMM) PrepareAppVolumes(ctx context.Context, _, _ string, _ []agentstore.DeploymentVolume) error {
	select {
	case <-v.copied:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (v *waitingVMM) CreateColdBoot(ctx context.Context, node, instance string, app sched.AppSpec) (*sched.WakeOutcome, error) {
	v.boots.Add(1)
	return v.FakeVMM.CreateColdBoot(ctx, node, instance, app)
}

func (v *waitingVMM) booted() int { return int(v.boots.Load()) }

func TestFinishFailedPrimeWaitsForVolumes(t *testing.T) {
	for _, tc := range []struct {
		elapsed time.Duration
		want    state.DeploymentStatus
	}{
		{time.Minute, state.DeploySnapshotting},
		{api.AppVolumePrepareMaxWait + time.Second, state.DeployFailed},
	} {
		s := rolloutRecoveryStore(t, "memory")
		app, d := primeAttemptWorker(t, s)
		e := sched.XNewEngine(t, s, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
		*e.Now() = func() time.Time { return time.Now().Add(tc.elapsed) }
		sched.NewLoop(nil, e, sched.TestLog()).FinishFailedPrime(t.Context(), app.ID, d.ID, sched.ErrAppVolumesPreparing)
		if got, err := s.DeploymentByID(t.Context(), d.ID); err != nil || got.Status != tc.want {
			t.Fatalf("after %s: %s, %v; want %s", tc.elapsed, got.Status, err, tc.want)
		}
	}
}
