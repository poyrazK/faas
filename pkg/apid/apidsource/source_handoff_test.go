package apidsource

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type inspectingSourceBackend struct {
	*memBackend
	beforePut func(string)
}

func (b inspectingSourceBackend) Put(ctx context.Context, key string, r io.Reader) error {
	b.beforePut(key)
	return b.memBackend.Put(ctx, key, r)
}
func TestEnqueuePublishesSourceBeforeDurableWork(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "upload-failure"}[fail], func(t *testing.T) {
			ctx := context.Background()
			s := state.NewMemStore()
			app := mustSeedApp(t, s)
			path, n := stageSource(t, t.TempDir())
			notif := &recordingNotifier{}
			be := newMemBackend()
			if fail {
				be.putErr = errors.New("registry unavailable")
			}
			var key string
			backend := inspectingSourceBackend{be, func(k string) {
				key = k
				if _, err := s.LatestDeployment(ctx, app.ID); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("deployment visible during upload: %v", err)
				}
				if _, err := s.ClaimNextQueuedBuild(ctx); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("build visible during upload: %v", err)
				}
			}}
			result, err := enqueueWithSourceStorage(ctx, s, notif, EnqueueParams{AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: path, SourceBytes: n, LogSpool: t.TempDir(), Log: quietLogger(), OperationID: "source-handoff"}, backend)
			if fail {
				if err == nil || result.DeploymentID != "" || result.DeploymentAcceptanceUncertain {
					t.Fatalf("upload failure crossed the acceptance boundary: %+v %v", result, err)
				}
				if _, err := s.LatestDeployment(ctx, app.ID); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("orphan deployment: %v", err)
				}
				if notif.callCount() != 0 {
					t.Fatal("notified failed upload")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if key != "sources/"+result.BuildID+".tar.gz" {
				t.Fatalf("source ID mismatch %s", key)
			}
			build, err := s.ClaimNextQueuedBuild(ctx)
			if err != nil || build.ID != result.BuildID {
				t.Fatalf("claim: %+v %v", build, err)
			}
		})
	}
}

type absentSourceBackend struct{ *memBackend }

func (absentSourceBackend) Exists(context.Context, string) (bool, error) { return false, nil }

func TestDeliveryRateAfterFailedSourceUpload(t *testing.T) {
	ctx, store := t.Context(), state.NewMemStore()
	app := mustSeedApp(t, store)
	path, size := stageSource(t, t.TempDir())
	now := time.Now().UTC()
	p := EnqueueParams{AppID: app.ID, Kind: state.DeploymentKindGitHub, DeliveryID: "same-push",
		SourcePath: path, SourceBytes: size, LogSpool: t.TempDir(), Log: quietLogger(),
		DeliveryRate: &state.DeliveryRate{AccountID: app.AccountID, Limit: 1, Now: now},
	}
	backend := absentSourceBackend{newMemBackend()}
	backend.putErr = errors.New("storage temporarily unavailable")
	for want := 0; want < 2; want++ {
		result, err := enqueueWithSourceStorage(ctx, store, &recordingNotifier{}, p, backend)
		if want == 0 && (err == nil || result.DeploymentID != "") || want == 1 && (err != nil || result.BuildID == "") {
			t.Fatalf("attempt %d: %+v, %v", want, result, err)
		}
		if rate, err := store.ReadAccountDeployRate(ctx, app.AccountID, 1, now); err != nil || rate.Used != want {
			t.Fatalf("attempt %d: rate %+v, %v", want, rate, err)
		}
		if want == 0 {
			_, id := GitHubDeliveryIDs(p.DeliveryID, p.AppID)
			if ok, err := state.SourceArchiveCollectible(ctx, store, "sources/"+id+".tar.gz", now.Add(48*time.Hour), time.Hour); err != nil || ok {
				t.Fatalf("absent upload retained a receipt: %v %v", ok, err)
			}
		}
		backend.putErr = nil
	}
}

func TestDeliveryOverlappingSourceAndQuota(t *testing.T) {
	t.Run("webhook", func(t *testing.T) { testOverlappingSourceAndQuota(t, false) })
	t.Run("actions", func(t *testing.T) { testOverlappingSourceAndQuota(t, true) })
}

func testOverlappingSourceAndQuota(t *testing.T, operation bool) {
	ctx, store := t.Context(), state.NewMemStore()
	app := mustSeedApp(t, store)
	path, n := writeHandlerOnlyTarball(t)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The same commit may arrive with a different gzip MTIME.
	raw[4]++
	other, _ := writeHandlerOnlyTarball(t)
	if err = os.WriteFile(other, raw, 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	notify, backend := &recordingNotifier{}, newMemBackend()
	settings := 0
	p := EnqueueParams{DeliveryID: "push", Kind: state.DeploymentKindGitHub, AppID: app.ID, CommitSHA: "identical",
		SourcePath: path, SourceBytes: n, LogSpool: t.TempDir(), Log: quietLogger(),
		DeliveryRate: &state.DeliveryRate{AccountID: app.AccountID, Limit: 1, Now: now},
		AdmitDelivery: func(c context.Context, _ *EnqueueParams) (context.Context, error) {
			settings++
			// A competing deploy cannot steal the last slot during settings.
			if r, e := store.ConsumeAccountDeployRate(c, app.AccountID, 1, now); e != nil || r.Allowed {
				t.Fatalf("slot still available during settings: %+v, %v", r, e)
			}
			return c, nil
		}}
	resume := resumeDelivery
	if operation {
		p.DeliveryID, p.OperationID = "", "actions-run"
		resume = resumeOperation
	}
	q := p
	q.SourcePath = other
	overlap := inspectingSourceBackend{backend, func(_ string) {
		if prior, e := resume(ctx, store, notify, q); e != nil || prior.DeploymentID != "" {
			t.Fatalf("expected initial replay miss: %+v, %v", prior, e)
		}
		if _, e := enqueueWithSourceStorage(ctx, store, notify, q, backend); !errors.Is(e, state.ErrDeliveryInProgress) {
			t.Fatalf("overlap: %v", e)
		}
	}}
	first, err := enqueueWithSourceStorage(ctx, store, notify, p, overlap)
	if err != nil {
		t.Fatal(err)
	}
	again, err := enqueueWithSourceStorage(ctx, store, notify, q, backend)
	if err != nil || first.BuildID == "" || again.BuildID != first.BuildID || settings != 1 {
		t.Fatalf("replay=%+v settings=%d err=%v", again, settings, err)
	}
	d, err := store.DeploymentByID(ctx, first.DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	actual := fmt.Sprintf("%x", sha256.Sum256(backend.puts["sources/"+first.BuildID+".tar.gz"]))
	if actual != d.SourceSHA256 {
		t.Fatalf("published %s, accepted %s", actual, d.SourceSHA256)
	}
	if operation {
		q.OperationID = "different"
	} else {
		q.DeliveryID = "different"
	}
	var limit *state.DeliveryRateLimitError
	if _, err = enqueueWithSourceStorage(ctx, store, notify, q, backend); !errors.As(err, &limit) || settings != 1 || len(backend.puts) != 1 {
		t.Fatalf("full window reached staging: settings=%d puts=%d err=%v", settings, len(backend.puts), err)
	}
}

func TestDeliveryFailedPreparationRetention(t *testing.T) {
	ctx, store := t.Context(), state.NewMemStore()
	app := mustSeedApp(t, store)
	path, n := stageSource(t, t.TempDir())
	backend := newMemBackend()
	p := EnqueueParams{AppID: app.ID, Kind: state.DeploymentKindGitHub, DeliveryID: "preparation", SourcePath: path, SourceBytes: n, LogSpool: t.TempDir(), Log: quietLogger()}
	id, buildID := GitHubDeliveryIDs(p.DeliveryID, app.ID)
	key := "sources/" + buildID + ".tar.gz"
	later := time.Now().Add(7 * 24 * time.Hour)
	check := func(want bool) {
		t.Helper()
		if got, err := state.SourceArchiveCollectible(ctx, store, key, later, time.Hour); err != nil || got != want {
			t.Fatalf("collectible %v, want %v: %v", got, want, err)
		}
	}
	p.AdmitDelivery = func(context.Context, *EnqueueParams) (context.Context, error) { return nil, errors.New("refused") }
	if _, err := enqueueWithSourceStorage(ctx, store, &recordingNotifier{}, p, backend); err == nil || len(backend.puts) != 0 {
		t.Fatal("admission refusal reached storage")
	}
	check(false)
	p.AdmitDelivery = nil
	p.PrepareBuild = func(context.Context, state.Deployment) error {
		check(false)
		return errors.New("staging failed")
	}
	result, err := enqueueWithSourceStorage(ctx, store, &recordingNotifier{}, p, backend)
	if err == nil || result.DeploymentID != id || len(backend.puts[key]) == 0 {
		t.Fatalf("failed handoff: %+v %v", result, err)
	}
	check(true)
}

type rejectedDeliveryStore struct{ MemStore *state.MemStore }

func (s *rejectedDeliveryStore) CreateDeployment(context.Context, state.Deployment) (state.Deployment, error) {
	return state.Deployment{}, state.ErrInvalidArgument
}

func TestDeliveryAbandonedUpload(t *testing.T) {
	ctx, store := t.Context(), statetest.NewMem(&rejectedDeliveryStore{MemStore: state.NewMemStore()})
	app := mustSeedApp(t, store.MemStore)
	path, size := writeHandlerOnlyTarball(t)
	now := time.Now().UTC()
	backend := newMemBackend()
	p := EnqueueParams{DeliveryID: "rejected", Kind: state.DeploymentKindGitHub, AppID: app.ID, SourcePath: path, SourceBytes: size,
		LogSpool: t.TempDir(), Log: quietLogger(), DeliveryRate: &state.DeliveryRate{AccountID: app.AccountID, Limit: 1, Now: now}}
	id, buildID := GitHubDeliveryIDs(p.DeliveryID, p.AppID)
	undone := false
	p.UndoDelivery = func(c context.Context) {
		undone = true
		if _, err := store.BeginDelivery(c, id, buildID, p.DeliveryRate); !errors.Is(err, state.ErrDeliveryInProgress) {
			t.Fatalf("redelivery entered during rollback: %v", err)
		}
	}
	_, err := enqueueWithSourceStorage(ctx, store, &recordingNotifier{}, p, backend)
	key := "sources/" + buildID + ".tar.gz"
	if !errors.Is(err, state.ErrInvalidArgument) || !undone || len(backend.puts[key]) == 0 {
		t.Fatalf("rejection=%v undo=%v", err, undone)
	}
	if r, e := store.ReadAccountDeployRate(ctx, app.AccountID, 1, now); e != nil || r.Used != 0 {
		t.Fatalf("charged rejected upload: %+v, %v", r, e)
	}
	if ok, e := state.SourceArchiveCollectible(ctx, store, key, now.Add(365*24*time.Hour), time.Hour); e != nil || !ok {
		t.Fatalf("abandoned upload retained: %v", e)
	}
}
