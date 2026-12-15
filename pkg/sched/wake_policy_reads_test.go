// adr: 1741 — deployment policy and scaling share immutable identity.
package sched_test

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type wakePolicyStore struct {
	policyReads atomic.Int32
	MemStore    *state.MemStore
	delay       time.Duration
	retired     bool
	scalingErr  error
}

func (s *wakePolicyStore) ProjectMigrationDeploymentRetired(ctx context.Context, id string) (bool, error) {
	s.policyReads.Add(1)
	time.Sleep(s.delay)
	if s.retired {
		return true, nil
	}
	return s.MemStore.ProjectMigrationDeploymentRetired(ctx, id)
}

func (s *wakePolicyStore) RuntimeScalingStateForDeployment(ctx context.Context, accountID, appID, deploymentID string) (state.RuntimeScalingState, error) {
	time.Sleep(s.delay)
	if s.scalingErr != nil {
		return state.RuntimeScalingState{}, s.scalingErr
	}
	return s.MemStore.RuntimeScalingStateForDeployment(ctx, accountID, appID, deploymentID)
}

func TestWakePolicyReads(t *testing.T) {
	scalingErr := errors.New("scaling unavailable")
	for _, tc := range []struct {
		name             string
		retired          bool
		scalingErr, want error
	}{
		{"both reads overlap", false, nil, nil},
		{"scaling failure", false, scalingErr, scalingErr},
		{"retirement wins", true, scalingErr, state.ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &wakePolicyStore{MemStore: state.NewMemStore(), delay: time.Second, retired: tc.retired, scalingErr: tc.scalingErr}
			_, app, _ := sched.SeedApp(t, s.MemStore, api.PlanPro, 256, 5)
			e := sched.XNewEngine(t, statetest.NewMem(s), &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				selected, err := e.ResolveWakeEnvironment(t.Context(), app.ID, &app)
				if !errors.Is(err, tc.want) {
					t.Fatalf("selection error = %v, want %v", err, tc.want)
				}
				if err == nil && !selected.ReusableFor(app.ID) {
					t.Fatal("missing wake selection")
				}
				// Only virtual time passes inside the bubble.
				if elapsed := time.Since(start); elapsed != s.delay {
					t.Fatalf("policy took %s of virtual time, want %s", elapsed, s.delay)
				}
			})
		})
	}
}

// Stop at scaling so the count covers admission only. Later instance
// publication has its own checks.
func TestWakePolicyReadOnceOnDirectAdmission(t *testing.T) {
	scalingErr := errors.New("scaling unavailable")
	s := &wakePolicyStore{MemStore: state.NewMemStore(), scalingErr: scalingErr}
	_, app, _ := sched.SeedApp(t, s.MemStore, api.PlanPro, 256, 5)
	vmm := &sched.FakeVMM{}
	e := sched.XNewEngine(t, statetest.NewMem(s), vmm, &sched.FakeNotifier{}, "1.10.0")
	_, err := e.AdmitAndDispatchWithOptions(t.Context(), app.ID, "", "normal", "", false, false)
	if !errors.Is(err, scalingErr) || s.policyReads.Load() != 1 || *vmm.ColdBoots()+*vmm.Restores() != 0 {
		t.Fatalf("admission err=%v, policy reads=%d, boots=%d", err, s.policyReads.Load(), *vmm.ColdBoots()+*vmm.Restores())
	}
}

// Each of the two reads simulates one 3 ms store round trip. This measures
// the selection step only, with no VM, network or production data.
func BenchmarkWakePolicySelection(b *testing.B) {
	ctx := b.Context()
	s := &wakePolicyStore{MemStore: state.NewMemStore(), delay: 3 * time.Millisecond}
	acct, err := s.MemStore.CreateAccount(ctx, "bench@example.com", api.PlanPro)
	if err != nil {
		b.Fatal(err)
	}
	app, err := s.MemStore.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "wake-bench", RAMMB: 256, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		b.Fatal(err)
	}
	if _, err := s.MemStore.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:abc", Status: state.DeployLive}); err != nil {
		b.Fatal(err)
	}
	e, err := sched.NewEngine(ctx, statetest.NewMem(s), sched.NewNodeLedger(), &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0", slog.Default())
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := e.ResolveWakeEnvironment(ctx, app.ID, &app); err != nil {
			b.Fatal(err)
		}
	}
}
