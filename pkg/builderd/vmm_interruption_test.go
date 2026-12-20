package builderd

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// vmmGoneVM is fakeVM whose builder VM calls fail the way they do when vmmd
// stops under builderd, and that records the leftover-VM stops builderd asks
// for.
type vmmGoneVM struct {
	fakeVM
	cancelErr error
	mu        sync.Mutex
	cancelled []string
}

func (v *vmmGoneVM) Cancel(_ context.Context, buildID string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.cancelled = append(v.cancelled, buildID)
	return v.cancelErr
}

func (v *vmmGoneVM) cancels() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.cancelled...)
}

// vmmdGoaway is what builderd's Destroy long-poll got when the rc.410
// rollout stopped vmmd under a customer build (2026-12-17).
var vmmdGoaway = status.Error(codes.Unavailable, `closing transport due to: connection error: desc = "error reading from server: EOF", received prior goaway: code: NO_ERROR, debug data: "graceful_stop"`)

func withVMMInterruptionDelay(t *testing.T, d time.Duration) {
	t.Helper()
	previous := buildVMMInterruptionRetryDelay
	buildVMMInterruptionRetryDelay = d
	t.Cleanup(func() { buildVMMInterruptionRetryDelay = previous })
}

func interruptionNotices(t *testing.T, store *state.MemStore, deploymentID string) int {
	t.Helper()
	logs, _, err := store.ListDeploymentLogs(context.Background(), deploymentID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, row := range logs {
		if row.Stream == "build" && strings.Contains(row.Line, "The builder was interrupted") {
			n++
		}
	}
	return n
}

func newVMMGoneBuilderd(t *testing.T, store state.Store, vm VM) *Builderd {
	t.Helper()
	return New(store, &fakeNotifier{}, vm, NewCache(t.TempDir()), NewDetector(), nil, Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// A vmmd that goes away under a build (a release restart or a crash) returns
// the build to the queue with the no-redeploy notice, however long the build
// queued first, until BuildVMMInterruptionMaxWait after the first time vmmd
// went away under it; any other vmmd error still fails it as build
// infrastructure.
func TestProcessOneVMMDWentAway(t *testing.T) {
	withVMMInterruptionDelay(t, time.Millisecond)
	tests := []struct {
		name      string
		spawnErr  error
		waitErr   error
		cancelErr error
		// queuedFor backdates enqueued_at; interruptedAgo records an earlier
		// time vmmd went away under the build.
		queuedFor      time.Duration
		interruptedAgo time.Duration
		wantQueued     bool
	}{
		{name: "vmmd stops during the build", waitErr: fmt.Errorf("builderd: destroy: %w", vmmdGoaway), wantQueued: true},
		{name: "vmmd stops as the builder VM starts", spawnErr: fmt.Errorf("builderd: create cold boot: %w", vmmdGoaway), wantQueued: true},
		{name: "leftover builder VM already gone", waitErr: fmt.Errorf("builderd: destroy: %w", vmmdGoaway), cancelErr: fmt.Errorf("builderd: cancel stop: %w", status.Error(codes.NotFound, "no such instance")), wantQueued: true},
		{name: "vmmd still down at the leftover stop", waitErr: fmt.Errorf("builderd: destroy: %w", vmmdGoaway), cancelErr: fmt.Errorf("builderd: cancel stop: %w", vmmdGoaway), wantQueued: true},
		{name: "build queued longer than the bound first", waitErr: fmt.Errorf("builderd: destroy: %w", vmmdGoaway), queuedFor: api.BuildVMMInterruptionMaxWait + time.Hour, wantQueued: true},
		{name: "vmmd went away again within the bound", waitErr: fmt.Errorf("builderd: destroy: %w", vmmdGoaway), queuedFor: time.Hour, interruptedAgo: api.BuildVMMInterruptionMaxWait - time.Minute, wantQueued: true},
		{name: "vmmd went away again past the bound", waitErr: fmt.Errorf("builderd: destroy: %w", vmmdGoaway), interruptedAgo: api.BuildVMMInterruptionMaxWait + time.Minute, wantQueued: false},
		{name: "vmmd still down at spawn past the bound", spawnErr: fmt.Errorf("builderd: create cold boot: %w", vmmdGoaway), interruptedAgo: api.BuildVMMInterruptionMaxWait + time.Minute, wantQueued: false},
		{name: "other vmmd error during the build", waitErr: fmt.Errorf("builderd: destroy: %w", status.Error(codes.Internal, "export drive1")), wantQueued: false},
		{name: "other vmmd error as the builder VM starts", spawnErr: fmt.Errorf("builderd: create cold boot: %w", status.Error(codes.Internal, "jailer")), wantQueued: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			store := state.NewMemStore()
			src := filepath.Join(t.TempDir(), "src.tar.gz")
			makeTarballWithName(t, src, []string{"package.json"})
			buildID, depID, _ := seedDeployment(t, store, src)
			if tt.queuedFor > 0 {
				store.SetBuildEnqueuedAtForTest(buildID, time.Now().Add(-tt.queuedFor))
			}
			vm := &vmmGoneVM{cancelErr: tt.cancelErr}
			vm.spawnErr, vm.waitErr = tt.spawnErr, tt.waitErr
			b := newVMMGoneBuilderd(t, store, vm)
			if tt.interruptedAgo > 0 {
				b.vmmInterruptions.firstAt(buildID, time.Now().Add(-tt.interruptedAgo))
			}

			_, err := b.ProcessOne(ctx, buildID)
			build, _ := store.BuildByID(ctx, buildID)
			dep, _ := store.DeploymentByID(ctx, depID)
			notices := interruptionNotices(t, store, depID)
			if !tt.wantQueued {
				if err == nil || build.Status != state.BuildFailed || build.FailureClass != state.FailureInfra || notices != 0 || len(vm.cancels()) != 0 {
					t.Fatalf("err %v, build %s (%s), notices %d, VM stops %v; want an infra failure, no notice, no VM stop",
						err, build.Status, build.FailureClass, notices, vm.cancels())
				}
				return
			}
			if err != nil || build.Status != state.BuildQueued || build.FailureClass != "" || dep.Status == state.DeployFailed {
				t.Fatalf("err %v, build %s (%s), deployment %s; want the build queued and the deployment in flight",
					err, build.Status, build.FailureClass, dep.Status)
			}
			if notices != 1 {
				t.Fatalf("interruption notices = %d, want 1", notices)
			}
			if got := vm.cancels(); len(got) != 1 || got[0] != buildID {
				t.Fatalf("leftover builder VM stops = %v, want one for %s", got, buildID)
			}
		})
	}
}

// builderd shutting down during the retry wait (a rollout restarts builderd
// seconds after vmmd) leaves the build to the cancellation path, which
// requeues it; the build does not fail.
func TestProcessOneVMMDWentAwayThenBuilderdStops(t *testing.T) {
	withVMMInterruptionDelay(t, time.Hour)
	store := state.NewMemStore()
	src := filepath.Join(t.TempDir(), "src.tar.gz")
	makeTarballWithName(t, src, []string{"package.json"})
	buildID, depID, _ := seedDeployment(t, store, src)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	vm := &vmmGoneVM{}
	vm.waitErr = fmt.Errorf("builderd: destroy: %w", vmmdGoaway)
	vm.waitHook = func() { time.AfterFunc(20*time.Millisecond, stop) }
	b := newVMMGoneBuilderd(t, store, vm)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = b.ProcessOne(ctx, buildID)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ProcessOne kept waiting after builderd stopped")
	}
	build, _ := store.BuildByID(context.Background(), buildID)
	if build.Status != state.BuildQueued || build.FailureClass != "" {
		t.Fatalf("build %s (%s); want queued without a failure", build.Status, build.FailureClass)
	}
	if n := interruptionNotices(t, store, depID); n != 1 {
		t.Fatalf("interruption notices = %d, want 1", n)
	}
}

// The bound trips BuildVMMInterruptionMaxWait after the first interruption,
// and a build that tripped it starts over if it ever runs again.
func TestRequeueAfterVMMInterruptionStopsAtRetryBound(t *testing.T) {
	withVMMInterruptionDelay(t, time.Millisecond)
	vm := &vmmGoneVM{}
	b := newVMMGoneBuilderd(t, state.NewMemStore(), vm)
	claim := state.Build{ID: "build-flapping", DeploymentID: "dep", EnqueuedAt: time.Now()}
	b.vmmInterruptions.firstAt(claim.ID, time.Now().Add(-api.BuildVMMInterruptionMaxWait-time.Minute))
	if b.requeueAfterVMMInterruption(context.Background(), claim, "wait", vmmdGoaway) {
		t.Fatal("a build past the retry bound was requeued")
	}
	if got := vm.cancels(); len(got) != 0 {
		t.Fatalf("leftover builder VM stops = %v, want none", got)
	}
	now := time.Now()
	if got := b.vmmInterruptions.firstAt(claim.ID, now); !got.Equal(now) {
		t.Fatalf("first interruption after the bound tripped = %v, want a new window at %v", got, now)
	}
}

func TestVMMInterruptionTracker(t *testing.T) {
	var tr vmmInterruptionTracker
	now := time.Now()
	first := now.Add(-time.Minute)
	if got := tr.firstAt("a", first); !got.Equal(first) {
		t.Fatalf("first interruption = %v, want %v", got, first)
	}
	if got := tr.firstAt("a", now); !got.Equal(first) {
		t.Fatalf("second interruption moved the window to %v, want %v", got, first)
	}
	tr.firstAt("old", now.Add(-2*api.BuildVMMInterruptionMaxWait-time.Second))
	tr.firstAt("b", now)
	if _, ok := tr.first["old"]; ok {
		t.Fatal("an entry older than twice the bound was kept")
	}
	if _, ok := tr.first["a"]; !ok {
		t.Fatal("a recent entry was dropped")
	}
	tr.forget("a")
	if got := tr.firstAt("a", now); !got.Equal(now) {
		t.Fatalf("interruption after forget = %v, want %v", got, now)
	}
}

func TestVMMDWentAway(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "goaway wrapped", err: fmt.Errorf("builderd: destroy: %w", vmmdGoaway), want: true},
		{name: "internal", err: status.Error(codes.Internal, "x"), want: false},
		{name: "deadline", err: context.DeadlineExceeded, want: false},
		{name: "plain error", err: fmt.Errorf("builderd: VMMDriver not wired"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := vmmdWentAway(tt.err); got != tt.want {
				t.Fatalf("vmmdWentAway(%v) = %t, want %t", tt.err, got, tt.want)
			}
		})
	}
}
