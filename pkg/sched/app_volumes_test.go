package sched_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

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
