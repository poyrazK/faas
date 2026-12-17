// adr: 159 — A published capture must describe one immutable pause boundary.
package fcvm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

type snapshotPutProbe struct {
	storage.StorageBackend
	put func(context.Context, string, io.Reader) error
}

func (p snapshotPutProbe) Put(ctx context.Context, key string, r io.Reader) error {
	return p.put(ctx, key, r)
}

func initUploadFixture(t *testing.T) (SnapshotSpec, snapshotUpload) {
	t.Helper()
	t.Setenv("FAAS_STORAGE_BACKEND", "gcs")
	snap := state.Snapshot{StorageKey: state.SnapshotCaptureMemKey(uuid.NewString(), state.SnapshotTierInit, uuid.NewString())}
	spec := SnapshotSpec{StorageKey: snap.StorageKey, VMStateStorageKey: state.SnapshotVMStateKey(snap)}
	dir := t.TempDir()
	u := snapshotUpload{
		memoryPath: filepath.Join(dir, "memory"),
		drivePath:  filepath.Join(dir, "drive"), driveKey: state.SnapshotDriveKey(snap), driveBase: "apps/web/dep.ext4",
	}
	for path, body := range map[string]string{u.memoryPath: "memory", u.drivePath: "drive"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return spec, u
}

func TestSnapshotUploadOverlapAndFailureJoin(t *testing.T) {
	for _, fail := range []string{"", "memory", "drive"} {
		t.Run("fail_"+fail, func(t *testing.T) {
			spec, upload := initUploadFixture(t)
			store, err := storage.NewLocalStorageBackend(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := store.Put(ctx, spec.VMStateStorageKey, strings.NewReader("state")); err != nil {
				t.Fatal(err)
			}
			var started, finished atomic.Int32
			both := make(chan struct{})
			failure := errors.New("upload failed")
			upload.store = snapshotPutProbe{StorageBackend: store, put: func(ctx context.Context, key string, r io.Reader) error {
				defer finished.Add(1)
				name := "memory"
				switch key {
				case upload.driveKey:
					name = "drive"
					if source, ok := r.(storage.DriveDeltaSource); !ok || source.BaseKey != upload.driveBase {
						return errors.New("lost drive delta source")
					}
				case spec.StorageKey:
				default:
					return fmt.Errorf("unexpected key %s", key)
				}
				if started.Add(1) == 2 {
					close(both)
				}
				select {
				case <-both:
				case <-ctx.Done():
					return ctx.Err()
				}
				if name == fail {
					return failure
				}
				if fail != "" {
					<-ctx.Done()
					// Model a backend that completes a pending write on cancellation.
					// The caller must join it before removing all three keys.
					return store.Put(context.WithoutCancel(ctx), key, r)
				}
				return store.Put(ctx, key, r)
			}}
			v := &JailerVMM{storage: upload.store}
			timer := newCaptureTimer(nil)
			err = v.publishSnapshotData(ctx, spec, upload, timer)
			if finished.Load() != 2 || ctx.Err() != nil || len(timer.phases) != 2 || timer.phases[0] != "publish_mem_drive_ms" {
				t.Fatalf("expected two joined uploads, finished=%d err=%v phases=%v", finished.Load(), err, timer.phases)
			}
			if fail != "" {
				if !errors.Is(err, failure) {
					t.Fatalf("lost storage failure: %v", err)
				}
				v.cleanupFailedSnapshotCapture(ctx, spec)
			} else if err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]string{upload.driveKey: "drive", spec.StorageKey: "memory", spec.VMStateStorageKey: "state"} {
				rc, err := store.Get(ctx, key)
				if fail != "" && storage.IsNotFound(err) {
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(rc)
				_ = rc.Close()
				if fail != "" || err != nil || string(data) != want {
					t.Fatalf("unexpected stored %s: %q %v", key, data, err)
				}
			}
		})
	}
}

func TestSnapshotUploadFallback(t *testing.T) {
	spec, upload := initUploadFixture(t)
	v := &JailerVMM{}
	var calls atomic.Int32
	upload.store = snapshotPutProbe{put: func(_ context.Context, key string, _ io.Reader) error {
		if calls.Add(1) == 1 && key != spec.StorageKey {
			return errors.New("drive before memory")
		}
		return nil
	}}
	v.overlapSnapshotUpload.Lock()
	defer v.overlapSnapshotUpload.Unlock()
	timer := newCaptureTimer(nil)
	if err := v.publishSnapshotData(t.Context(), spec, upload, timer); err != nil || calls.Load() != 2 ||
		len(timer.phases) != 4 || timer.phases[0] != "publish_mem_ms" || timer.phases[2] != "publish_drive_ms" {
		t.Fatalf("busy fallback: %v, calls=%d phases=%v", err, calls.Load(), timer.phases)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := v.publishSnapshotData(ctx, spec, upload, timer); !errors.Is(err, context.Canceled) || calls.Load() != 2 {
		t.Fatalf("cancelled capture wrote data: %v", err)
	}
	for _, kind := range []string{"s3", "oci", "gcs", "local", ""} {
		t.Setenv("FAAS_STORAGE_BACKEND", kind)
		if upload.canOverlap(spec) != storage.IsRemoteBackendKind(kind) {
			t.Errorf("wrong concurrency for %q", kind)
		}
	}
	t.Setenv("FAAS_STORAGE_BACKEND", "gcs")
	for _, change := range []func(*SnapshotSpec){
		func(s *SnapshotSpec) { s.Storage = upload.store },
		func(s *SnapshotSpec) { s.VMStateStorageKey = "other" },
		func(s *SnapshotSpec) { s.StorageKey = state.SnapMemKey("dep") },
		func(s *SnapshotSpec) { s.ResumeBeforePublish = true },
		func(s *SnapshotSpec) { s.memDeltaBase = "sandbox" },
		func(s *SnapshotSpec) { s.whilePaused = func() error { return nil } },
	} {
		changed := spec
		change(&changed)
		if upload.canOverlap(changed) {
			t.Error("special capture selected parallel upload")
		}
	}
	for _, key := range []string{
		state.SnapshotCaptureMemKey(uuid.NewString(), state.SnapshotTierWarm, uuid.NewString()),
		state.SnapshotCaptureMemKey(uuid.NewString(), state.SnapshotTierInit, "legacy"),
		state.SnapshotCaptureMemKey(uuid.Nil.String(), state.SnapshotTierInit, uuid.NewString()),
		state.SnapshotCaptureMemKey("sandbox-preset", state.SnapshotTierInit, uuid.NewString()),
	} {
		snap := state.Snapshot{StorageKey: key}
		upload.driveKey = state.SnapshotDriveKey(snap)
		if upload.canOverlap(SnapshotSpec{StorageKey: key, VMStateStorageKey: state.SnapshotVMStateKey(snap)}) {
			t.Errorf("unexpected overlap for %s", key)
		}
	}
}
