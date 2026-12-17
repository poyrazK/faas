package apidsource

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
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

func TestDeliveryRateAfterFailedSourceUpload(t *testing.T) {
	ctx, store := t.Context(), state.NewMemStore()
	app := mustSeedApp(t, store)
	path, size := stageSource(t, t.TempDir())
	now := time.Now().UTC()
	p := EnqueueParams{AppID: app.ID, Kind: state.DeploymentKindGitHub, DeliveryID: "same-push",
		SourcePath: path, SourceBytes: size, LogSpool: t.TempDir(), Log: quietLogger(),
		AdmitDelivery: func(ctx context.Context, p *EnqueueParams) (context.Context, error) {
			id, _ := GitHubDeliveryIDs(p.DeliveryID, p.AppID)
			return state.ContextWithDeliveryRate(ctx, id, app.AccountID, 1, now), nil
		},
	}
	backend := newMemBackend()
	backend.putErr = errors.New("storage temporarily unavailable")
	for want := 0; want < 2; want++ {
		result, err := enqueueWithSourceStorage(ctx, store, &recordingNotifier{}, p, backend)
		if want == 0 && (err == nil || result.DeploymentID != "") || want == 1 && (err != nil || result.BuildID == "") {
			t.Fatalf("attempt %d: %+v, %v", want, result, err)
		}
		if rate, err := store.ReadAccountDeployRate(ctx, app.AccountID, 1, now); err != nil || rate.Used != want {
			t.Fatalf("attempt %d: rate %+v, %v", want, rate, err)
		}
		backend.putErr = nil
	}
}
