package sched_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sched"
)

// adr: 20261110210000 — the owner grants a peer an app's secrets before
// placing it there, reuses a fresh grant, renews while the app runs there
// and forgets it once the app left.

type fakeGrantRPC struct {
	mu    sync.Mutex // held by a test that changes it while Run is going
	calls []string
	ttl   time.Duration // the expiry it reports, from now
	err   error
}

func (f *fakeGrantRPC) GrantPeer(_ context.Context, appID, nodeName string, _ time.Duration) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, appID+"@"+nodeName)
	if f.err != nil {
		return time.Time{}, f.err
	}
	return time.Now().Add(f.ttl), nil
}

// seen returns the calls so far, sorted.
func (f *fakeGrantRPC) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(slices.Values(f.calls))
}

func newGrantor(rpc *fakeGrantRPC, placements func() []sched.AppPlacement) *sched.SecretGrantor {
	names := map[string]string{"n-own": "own.faas", "n-peer": "peer.faas", "n-other": "other.faas"}
	return sched.NewSecretGrantor(rpc, "n-own",
		func(id string) (string, bool) { n, ok := names[id]; return n, ok },
		placements,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestSecretGrantorEnsure(t *testing.T) {
	ctx := context.Background()
	rpc := &fakeGrantRPC{ttl: time.Hour}
	g := newGrantor(rpc, nil)

	g.Ensure(ctx, "n-own", "app-1")     // the owner needs no grant
	g.Ensure(ctx, "n-peer", "")         // no app, nothing to grant
	g.Ensure(ctx, "n-unknown", "app-1") // no name, refused locally
	if len(rpc.calls) != 0 {
		t.Fatalf("calls = %v, want none", rpc.calls)
	}
	g.Ensure(ctx, "n-peer", "app-1")
	g.Ensure(ctx, "n-peer", "app-1") // a fresh grant is reused
	if strings.Join(rpc.calls, ",") != "app-1@peer.faas" {
		t.Fatalf("calls = %v", rpc.calls)
	}

	// A grant with less than half its lifetime left is renewed on use.
	short := &fakeGrantRPC{ttl: 10 * time.Minute}
	g = newGrantor(short, nil)
	g.Ensure(ctx, "n-peer", "app-1")
	g.Ensure(ctx, "n-peer", "app-1")
	if len(short.calls) != 2 {
		t.Fatalf("short-lived grant calls = %v, want 2", short.calls)
	}

	// A refused grant is not remembered: the next placement asks again.
	refused := &fakeGrantRPC{err: fmt.Errorf("secretd: %w", status.Error(codes.PermissionDenied, "not the owner"))}
	g = newGrantor(refused, nil)
	g.Ensure(ctx, "n-peer", "app-1")
	g.Ensure(ctx, "n-peer", "app-1")
	if len(refused.calls) != 2 {
		t.Fatalf("refused grant calls = %v, want 2", refused.calls)
	}
}

// While secretd does not answer, one create waits for it and the rest go
// ahead; the renew loop then grants the placed peers within seconds. A
// refusal is left to the regular renewal.
func TestSecretGrantorRetriesUnansweredGrants(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		rpc := &fakeGrantRPC{ttl: time.Hour}
		var placed []sched.AppPlacement
		g := newGrantor(rpc, func() []sched.AppPlacement {
			rpc.mu.Lock()
			defer rpc.mu.Unlock()
			return slices.Clone(placed)
		})
		// answer changes what secretd says and which apps are placed.
		answer := func(err error, apps ...string) {
			rpc.mu.Lock()
			defer rpc.mu.Unlock()
			rpc.err, rpc.calls = err, nil
			for _, app := range apps {
				placed = append(placed, sched.AppPlacement{AppID: app, NodeID: "n-peer"})
			}
		}
		go g.Run(ctx)
		synctest.Wait()

		answer(status.Error(codes.Unavailable, "down"), "app-1", "app-2")
		g.Ensure(ctx, "n-peer", "app-1")
		g.Ensure(ctx, "n-peer", "app-2")
		if len(rpc.seen()) != 1 {
			t.Fatalf("creates asked %v, want one call while secretd is down", rpc.seen())
		}
		time.Sleep(20 * time.Second) // the first retry fails too, and stops at one call
		synctest.Wait()
		if len(rpc.seen()) != 2 {
			t.Fatalf("calls after a failed retry = %v, want 2", rpc.seen())
		}
		answer(nil)
		time.Sleep(20 * time.Second)
		synctest.Wait()
		if strings.Join(rpc.seen(), ",") != "app-1@peer.faas,app-2@peer.faas" {
			t.Fatalf("retry granted %v, want both placed apps", rpc.seen())
		}

		answer(status.Error(codes.PermissionDenied, "not the owner"), "app-3")
		g.Ensure(ctx, "n-peer", "app-3")
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		if len(rpc.seen()) != 1 {
			t.Fatalf("a refusal was retried early: %v", rpc.seen())
		}
		cancel()
	})
}

// stubVMM answers CreateColdBoot; any other method panics (unused here).
type stubVMM struct{ sched.VMM }

func (stubVMM) CreateColdBoot(context.Context, string, sched.AppSpec) (*sched.WakeOutcome, error) {
	return &sched.WakeOutcome{}, nil
}

// The router grants before it creates on a peer, and never for its own node.
func TestVMMRouterGrantsPeerBeforeCreate(t *testing.T) {
	ctx := context.Background()
	rpc := &fakeGrantRPC{ttl: time.Hour}
	nodes := []sched.ComputeNodeInfo{
		{ID: "n-own", Name: "own.faas", TargetURL: "unix:///run/faas/own.sock"},
		{ID: "n-peer", Name: "peer.faas", TargetURL: "unix:///run/faas/peer.sock"},
	}
	r := sched.NewVMMRouter(nodes, func(context.Context, string, *tls.Config) (sched.VMM, error) { return stubVMM{}, nil }, nil)
	r.WithSecretGrantor(sched.NewSecretGrantor(rpc, "n-own", r.NodeName, nil, slog.New(slog.NewTextHandler(io.Discard, nil))))

	if _, err := r.CreateColdBoot(ctx, "n-own", "i-1", sched.AppSpec{AppID: "app-1"}); err != nil {
		t.Fatal(err)
	}
	if len(rpc.calls) != 0 {
		t.Fatalf("own-node create granted: %v", rpc.calls)
	}
	if _, err := r.CreateColdBoot(ctx, "n-peer", "i-2", sched.AppSpec{AppID: "app-1"}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(rpc.calls, ",") != "app-1@peer.faas" {
		t.Fatalf("peer create grants = %v", rpc.calls)
	}
	// A failed grant does not block the create (a peer that opens locally
	// needs none).
	rpc.err = errors.New("unavailable")
	if _, err := r.CreateColdBoot(ctx, "n-peer", "i-3", sched.AppSpec{AppID: "app-2"}); err != nil {
		t.Fatalf("create after a failed grant = %v", err)
	}
}

func (stubVMM) RestoreAppTask(context.Context, sched.AppTaskRestoreSpec) (*sched.AppTaskRestoreOutcome, error) {
	return &sched.AppTaskRestoreOutcome{}, nil
}

func (stubVMM) AdoptMigratedInstance(context.Context, string, string, sched.AppSpec, string, string, string) (sched.LiveMigrationAdopt, error) {
	return sched.LiveMigrationAdopt{}, nil
}

func (stubVMM) JobColdBoot(context.Context, sched.JobVmmSpec) (sched.JobVmmResult, error) {
	return sched.JobVmmResult{}, nil
}

func (stubVMM) WaitJobExit(context.Context, sched.JobExitSpec) (sched.JobExitResult, error) {
	return sched.JobExitResult{}, nil
}

// App tasks (release commands), jobs that carry an app's secrets and live
// migrations grant the peer too: no instance of the app may ever have run there.
func TestVMMRouterGrantsPeerBeforeOtherWork(t *testing.T) {
	ctx := context.Background()
	rpc := &fakeGrantRPC{ttl: time.Hour}
	nodes := []sched.ComputeNodeInfo{{ID: "n-peer", Name: "peer.faas", TargetURL: "unix:///run/faas/peer.sock"}}
	r := sched.NewVMMRouter(nodes, func(context.Context, string, *tls.Config) (sched.VMM, error) { return stubVMM{}, nil }, nil)
	r.WithSecretGrantor(sched.NewSecretGrantor(rpc, "n-own", r.NodeName, nil, slog.New(slog.NewTextHandler(io.Discard, nil))))

	if _, err := r.RestoreAppTask(ctx, "n-peer", sched.AppTaskRestoreSpec{App: sched.AppSpec{AppID: "app-task"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.JobColdBoot(ctx, sched.JobVmmSpec{NodeID: "n-peer"}); err != nil { // no secrets, no grant
		t.Fatal(err)
	}
	if _, err := r.JobColdBoot(ctx, sched.JobVmmSpec{NodeID: "n-peer", SecretsAppID: "app-job",
		SealedEnvEntries: []fcvm.SealedEnvEntry{{Key: "DB_URL"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.AdoptMigratedInstance(ctx, "n-peer", "i-1", sched.AppSpec{AppID: "app-moved"}, "mem", "vmstate", "lease"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(rpc.calls, ","); got != "app-task@peer.faas,app-job@peer.faas,app-moved@peer.faas" {
		t.Fatalf("grants = %q", got)
	}
}

func TestSecretGrantorRenewKeepsOnlyLivePeers(t *testing.T) {
	ctx := context.Background()
	rpc := &fakeGrantRPC{ttl: time.Hour}
	placed := []sched.AppPlacement{{AppID: "app-1", NodeID: "n-peer"}, {AppID: "app-1", NodeID: "n-own"}}
	g := newGrantor(rpc, func() []sched.AppPlacement { return placed })
	g.Ensure(ctx, "n-peer", "app-1")
	g.Ensure(ctx, "n-other", "app-2")
	rpc.calls = nil

	g.Renew(ctx) // app-1 still runs on the peer; app-2 left the other node
	if strings.Join(rpc.calls, ",") != "app-1@peer.faas" {
		t.Fatalf("renew calls = %v", rpc.calls)
	}
	rpc.calls = nil
	placed = nil
	g.Renew(ctx)
	g.Renew(ctx)
	if len(rpc.calls) != 0 {
		t.Fatalf("calls after the app left = %v, want none", rpc.calls)
	}

	// Grants this process never issued are renewed too: the instance was
	// placed before schedd restarted.
	placed = []sched.AppPlacement{{AppID: "app-3", NodeID: "n-other"}}
	newGrantor(rpc, func() []sched.AppPlacement { return placed }).Renew(ctx)
	if strings.Join(rpc.calls, ",") != "app-3@other.faas" {
		t.Fatalf("renew after a restart = %v, want app-3@other.faas", rpc.calls)
	}

	// A nil grantor (secretd off) is a no-op.
	var off *sched.SecretGrantor
	off.Ensure(ctx, "n-peer", "app-1")
	off.Renew(ctx)
}

// The ledger names every node an app holds a reservation on, once.
func TestNodeLedgerAppPlacements(t *testing.T) {
	l := sched.NewNodeLedger()
	for _, r := range []sched.Request{
		{Instance: "i-1", AppID: "app-1", NodeID: "n-own"},
		{Instance: "i-2", AppID: "app-1", NodeID: "n-peer"},
		{Instance: "i-3", AppID: "app-1", NodeID: "n-peer"},
		{Instance: "i-4", AppID: "app-2", NodeID: "n-peer", Kind: sched.KindWarmPool},
	} {
		r.Plan, r.RAMMB, r.VCPU, r.MaxConcurrency, r.NodeCeilingMB = api.PlanScale, 128, 1, 10, 65536
		if err := l.Admit(r); err != nil {
			t.Fatalf("admit %s: %v", r.Instance, err)
		}
	}
	l.Release("i-2") // i-3 keeps the pair
	got := map[string]int{}
	for _, p := range l.AppPlacements() {
		got[p.AppID+"@"+p.NodeID]++
	}
	want := map[string]int{"app-1@n-own": 1, "app-1@n-peer": 1, "app-2@n-peer": 1}
	if !maps.Equal(got, want) {
		t.Fatalf("placements = %v, want %v", got, want)
	}
}
