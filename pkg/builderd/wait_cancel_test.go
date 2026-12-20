package builderd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type waitContextCancelVM struct {
	waitStarted chan struct{}
	cancelCalls chan string
	startOnce   sync.Once
}

func (v *waitContextCancelVM) Spawn(_ context.Context, req VMRequest) (BuildHandle, error) {
	return BuildHandle{BuildID: req.BuildID, Instance: "wait-cancel-test", TimeoutSec: 30}, nil
}

func (v *waitContextCancelVM) WaitForCompletion(ctx context.Context, _ BuildHandle) (BuildOutcome, error) {
	v.startOnce.Do(func() { close(v.waitStarted) })
	<-ctx.Done()
	return BuildOutcome{}, ctx.Err()
}

func (v *waitContextCancelVM) Cancel(_ context.Context, buildID string) error {
	select {
	case v.cancelCalls <- buildID:
	default:
	}
	return nil
}

func TestProcessOne_CancelledWaitStopsVMAndRequeuesClaim(t *testing.T) {
	store := state.NewMemStore()
	source := filepath.Join(t.TempDir(), "source.tar.gz")
	makeTarballWithName(t, source, []string{"package.json", "index.js"})
	buildID, deploymentID, _ := seedDeployment(t, store, source)

	vm := &waitContextCancelVM{
		waitStarted: make(chan struct{}),
		cancelCalls: make(chan string, 1),
	}
	b := New(store, nil, vm, NewCache(t.TempDir()), NewDetector(), nil, Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	buildCtx, cancelBuild := context.WithCancel(context.Background())
	processDone := make(chan error, 1)
	go func() {
		_, err := b.ProcessOne(buildCtx, buildID)
		processDone <- err
	}()

	select {
	case <-vm.waitStarted:
	case <-time.After(time.Second):
		t.Fatal("build did not reach VM wait")
	}
	cancelBuild()

	select {
	case err := <-processDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ProcessOne error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ProcessOne did not finish after wait context cancellation")
	}

	select {
	case got := <-vm.cancelCalls:
		if got != buildID {
			t.Fatalf("cancelled build = %q, want %q", got, buildID)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled wait did not explicitly stop the VM")
	}

	build, err := store.BuildByID(context.Background(), buildID)
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != state.BuildQueued || build.DeploymentID != deploymentID || build.FailureClass != "" {
		t.Fatalf("want original build queued without a failure, got %s for %s (%s)", build.Status, build.DeploymentID, build.FailureClass)
	}
	// Deployment-log customers can see what happened even when the release
	// never received a failing build step and moved to another builder.
	logs, _, err := store.ListDeploymentLogs(context.Background(), deploymentID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	notices := 0
	for _, row := range logs {
		if row.Stream == "build" && strings.Contains(row.Line, "The builder was interrupted") &&
			strings.Contains(row.Line, "automatic retry") {
			notices++
		}
	}
	if notices != 1 {
		t.Fatalf("want one interruption notice, got %d from %v", notices, logs)
	}
}

type failedCancellationRequeueStore struct {
	MemStore *state.MemStore
	err      error
}

func (s failedCancellationRequeueStore) RequeueInterruptedBuild(context.Context, state.Build, string) error {
	return s.err
}

func TestCancellationRecoveryDoesNotAnnounceUnconfirmedRequeue(t *testing.T) {
	for name, requeueErr := range map[string]error{
		"claim lost during requeue": state.ErrNotFound,
		"queue write failed":        errors.New("queue write failed"),
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			store := failedCancellationRequeueStore{MemStore: state.NewMemStore(), err: requeueErr}
			buildID, deploymentID, _ := seedDeployment(t, store.MemStore, "unused.tar.gz")
			claim, err := store.MemStore.ClaimQueuedBuild(ctx, buildID)
			if err != nil {
				t.Fatal(err)
			}
			notifier := &fakeNotifier{}
			b := New(statetest.NewMem(&store), notifier, nil, NewCache(t.TempDir()), NewDetector(), nil, Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			cancelledCtx, cancel := context.WithCancel(ctx)
			cancel()
			b.requeueClaimAfterCancellation(cancelledCtx, claim)
			logs, _, err := store.MemStore.ListDeploymentLogs(ctx, deploymentID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			if len(logs) != 0 || len(notifier.calls) != 0 {
				t.Fatalf("unconfirmed requeue must not be announced: logs=%v notifications=%v", logs, notifier.calls)
			}
		})
	}
}
