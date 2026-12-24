package builderd

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/state"
)

// scanRefusal is vmmd's boot gate refusal as builderd's Spawn returns it.
func scanRefusal(title string) error {
	return fmt.Errorf("builderd: cold boot: %w", grpcerr.ToStatus(api.NewProblem(
		http.StatusServiceUnavailable, api.CodeScanCritical, title, `base image "base/runner-builder-amd64.ext4"`)))
}

func withBaseScanDelay(t *testing.T, d time.Duration) {
	t.Helper()
	previous := buildBaseScanRetryDelay
	buildBaseScanRetryDelay = d
	t.Cleanup(func() { buildBaseScanRetryDelay = previous })
}

func baseScanWaitLines(t *testing.T, store *state.MemStore, deploymentID string) int {
	t.Helper()
	logs, _, err := store.ListDeploymentLogs(context.Background(), deploymentID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, row := range logs {
		if row.Stream == "build" && strings.HasPrefix(row.Line, strings.TrimSpace(buildBaseScanWaitLine)) {
			n++
		}
	}
	return n
}

// A build that arrives while imaged scans a builder base it just replaced
// waits in the queue and completes once the scan is recorded. On 2026-12-23
// two customer builds failed as build_infrastructure_failed in that window on
// bhs-3.
func TestProcessOneCompletesABuildThatArrivedDuringTheBuilderBaseScan(t *testing.T) {
	withBaseScanDelay(t, time.Millisecond)
	ctx := context.Background()
	store := state.NewMemStore()
	src := filepath.Join(t.TempDir(), "src.tar.gz")
	makeTarballWithName(t, src, []string{"package.json"})
	buildID, depID, _ := seedDeployment(t, store, src)
	vm := &fakeVM{spawnErr: scanRefusal(api.ScanCriticalTitleScanUnavailable)}
	b := newVMMGoneBuilderd(t, store, vm)

	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := b.ProcessOne(ctx, buildID); err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		build, _ := store.BuildByID(ctx, buildID)
		dep, _ := store.DeploymentByID(ctx, depID)
		if build.Status != state.BuildQueued || build.FailureClass != "" || dep.Status == state.DeployFailed {
			t.Fatalf("attempt %d: build %s (%s), deployment %s; want the build queued and the deployment in flight",
				attempt, build.Status, build.FailureClass, dep.Status)
		}
	}
	if n := baseScanWaitLines(t, store, depID); n != 1 {
		t.Fatalf("wait lines in the build log = %d, want 1 for the whole wait", n)
	}

	image := filepath.Join(t.TempDir(), "produced.ext4")
	if err := os.WriteFile(image, []byte("produced layer"), 0o600); err != nil {
		t.Fatal(err)
	}
	vm.spawnErr = nil
	vm.out = BuildOutcome{OCIImage: image, ExitCode: 0, LogTailBytes: 14}
	if _, err := b.ProcessOne(ctx, buildID); err != nil {
		t.Fatalf("after the scan: %v", err)
	}
	if build, _ := store.BuildByID(ctx, buildID); build.Status != state.BuildSucceeded {
		t.Fatalf("build after the scan = %s (%s), want succeeded", build.Status, build.FailureClass)
	}
}

// Every other refusal, and a scan still missing past the bound, fails the
// build with the error it had before.
func TestProcessOneBuilderBaseRefusals(t *testing.T) {
	withBaseScanDelay(t, time.Millisecond)
	for _, tt := range []struct {
		name       string
		spawnErr   error
		refusedAgo time.Duration
		wantQueued bool
	}{
		{name: "refused again within the bound", spawnErr: scanRefusal(api.ScanCriticalTitleScanUnavailable), refusedAgo: api.BuildBaseScanMaxWait - time.Minute, wantQueued: true},
		{name: "scan failed: still refused past the bound", spawnErr: scanRefusal(api.ScanCriticalTitleScanUnavailable), refusedAgo: api.BuildBaseScanMaxWait + time.Minute},
		{name: "fixable CRITICAL in a finished scan", spawnErr: scanRefusal("Fixable CRITICAL vulnerability in base ext4")},
		{name: "other vmmd error", spawnErr: fmt.Errorf("builderd: cold boot: %w", status.Error(codes.Internal, api.ScanCriticalTitleScanUnavailable))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			store := state.NewMemStore()
			src := filepath.Join(t.TempDir(), "src.tar.gz")
			makeTarballWithName(t, src, []string{"package.json"})
			buildID, _, _ := seedDeployment(t, store, src)
			b := newVMMGoneBuilderd(t, store, &fakeVM{spawnErr: tt.spawnErr})
			if tt.refusedAgo > 0 {
				b.baseScanWaits.firstAt(buildID, time.Now().Add(-tt.refusedAgo))
			}
			_, err := b.ProcessOne(ctx, buildID)
			build, _ := store.BuildByID(ctx, buildID)
			if tt.wantQueued {
				if err != nil || build.Status != state.BuildQueued {
					t.Fatalf("err %v, build %s (%s); want queued", err, build.Status, build.FailureClass)
				}
				return
			}
			if err == nil || build.Status != state.BuildFailed || build.FailureClass != state.FailureInfra {
				t.Fatalf("err %v, build %s (%s); want an infrastructure failure", err, build.Status, build.FailureClass)
			}
		})
	}
}

// builderd stopping during the wait leaves the build to the cancellation
// path, which requeues it.
func TestProcessOneBuilderBaseScanThenBuilderdStops(t *testing.T) {
	withBaseScanDelay(t, time.Hour)
	store := state.NewMemStore()
	src := filepath.Join(t.TempDir(), "src.tar.gz")
	makeTarballWithName(t, src, []string{"package.json"})
	buildID, _, _ := seedDeployment(t, store, src)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	b := newVMMGoneBuilderd(t, store, &fakeVM{spawnErr: scanRefusal(api.ScanCriticalTitleScanUnavailable)})
	time.AfterFunc(50*time.Millisecond, stop)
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
	if build, _ := store.BuildByID(context.Background(), buildID); build.Status != state.BuildQueued || build.FailureClass != "" {
		t.Fatalf("build %s (%s); want queued without a failure", build.Status, build.FailureClass)
	}
}
