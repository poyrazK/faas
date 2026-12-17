// adr: 159 — The first capture must restore independently of earlier memory images.
package fcvm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestSparseInitBootGate(t *testing.T) {
	for _, tc := range []struct {
		version       string
		enabled, want bool
	}{
		{"1.17.0", false, false}, {"", true, false}, {"unknown", true, false},
		{"1.10.1", true, false}, {"1.14.0-rc.1", true, false},
		{"1.14.0", true, true}, {"1.17.0", true, true},
	} {
		v := (&JailerVMM{}).WithSparseInitSnapshots(tc.enabled, tc.version)
		for _, mode := range []string{"", api.ExecutionModeRequest, api.ExecutionModeService} {
			track := v.trackInitPages(Lease{}, ColdBootSpec{ExecutionMode: mode})
			raw, err := json.Marshal(Machine{TrackDirtyPages: track})
			if err != nil || track != tc.want || bytes.Contains(raw, []byte("track_dirty_pages")) != tc.want {
				t.Fatalf("gate %+v mode %q returned %s, err=%v", tc, mode, raw, err)
			}
		}
	}
	v := (&JailerVMM{}).WithSparseInitSnapshots(true, "1.17.0")
	for _, s := range []ColdBootSpec{{SkipReady: true}, {AppTask: true}, {Networkless: true}, {ExecutionGuest: true},
		{FunctionRunner: true}, {AgentInput: true}, {SandboxVolume: "session"}, {SandboxLayerBytes: 1 << 20},
		{ExecutionMode: api.ExecutionModeWorker}, {ExecutionMode: api.ExecutionModeJob}} {
		if v.trackInitPages(Lease{}, s) {
			t.Fatalf("unexpected tracking for %+v", s)
		}
	}
	for _, l := range []Lease{{IsBuilder: true}, {Networkless: true}, {SandboxManifest: "{}"}} {
		if v.trackInitPages(l, ColdBootSpec{}) {
			t.Fatal("builder, networkless or sandbox lease tracked")
		}
	}
	v.nativeRecovery = &nativeProcessRecoveryRuntime{}
	if v.trackInitPages(Lease{}, ColdBootSpec{}) {
		t.Fatal("native recovery opted in")
	}
}

func TestSparseInitOnlyOncePerProcess(t *testing.T) {
	v := NewJailerVMM(t.TempDir(), time.Second).WithSparseInitSnapshots(true, "1.17.0")
	v.recs["vm"] = &instanceRecord{firstSnapshotBytes: 1 << 20}
	var claims atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if v.takeFirstSnapshotBytes("vm") > 0 {
				claims.Add(1)
			}
		})
	}
	wg.Wait()
	if claims.Load() != 1 {
		t.Fatalf("got %d first captures", claims.Load())
	}
	for _, rec := range []*instanceRecord{nil, {}, {exited: true, firstSnapshotBytes: 1}, {stopping: true, firstSnapshotBytes: 1}} {
		v.recs["vm"] = rec
		if v.takeFirstSnapshotBytes("vm") != 0 {
			t.Fatal("replacement or inactive process inherited eligibility")
		}
	}
}

func writeInitFixture(root string, size int64) error {
	mem := filepath.Join(root, "mem")
	if err := os.WriteFile(mem, []byte("guest"), 0600); err != nil {
		return err
	}
	if err := os.Truncate(mem, size); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, "vmstate"), []byte("devices"), 0600)
}

// Run the actual pause, create and local publication path against a Unix
// socket. Only the first terminal init may publish a standalone Diff.
func TestSparseInitPublication(t *testing.T) {
	for _, tc := range []struct {
		name, want        string
		terminal, tracked bool
	}{
		{"initial", "Diff", true, true}, {"restored", "Full", true, false},
		{"keep_alive", "Full", false, true}, {"operator", "Full", true, true},
		{"warm", "Full", true, true}, {"disabled", "Full", true, true}, {"failure", "Diff", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FAAS_STORAGE_BACKEND", "local")
			tier := state.SnapshotTierInit
			if tc.name == "warm" {
				tier = state.SnapshotTierWarm
			}
			snap := state.Snapshot{StorageKey: state.SnapshotCaptureMemKey(uuid.NewString(), tier, uuid.NewString())}
			spec := SnapshotSpec{StorageKey: snap.StorageKey, VMStateStorageKey: state.SnapshotVMStateKey(snap)}
			if tc.name == "operator" {
				spec.operatorGeneration = "generation"
			}
			storeRoot := t.TempDir()
			if err := os.Mkdir(filepath.Join(storeRoot, "snap"), 0770); err != nil {
				t.Fatal(err)
			}
			store, err := storage.NewLocalStorageBackend(storeRoot)
			if err != nil {
				t.Fatal(err)
			}
			v := NewJailerVMM(shortBase(t), time.Second).WithStorage(store).WithSparseInitSnapshots(tc.name != "disabled", "1.17.0")
			l := Lease{Instance: "si"}
			const size = 1 << 20
			v.recs[l.Instance] = &instanceRecord{}
			if tc.tracked {
				v.recs[l.Instance].firstSnapshotBytes = size
			}
			root := v.chrootRoot(l.Instance)
			var creates atomic.Int32
			bindTestSocket(t, v.socketPath(l.Instance), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/vm":
				case "/snapshot/create":
					creates.Add(1)
					var payload map[string]string
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["snapshot_type"] != tc.want || payload["mem_file_path"] != "mem" || payload["snapshot_path"] != "vmstate" {
						t.Errorf("unexpected create %v, err=%v", payload, err)
					}
					if tc.name == "failure" {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					if err := writeInitFixture(root, size); err != nil {
						t.Error(err)
					}
				default:
					t.Errorf("unexpected API path %s", r.URL.Path)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			if err := os.WriteFile(filepath.Join(root, layerImageName), []byte("drive"), 0600); err != nil {
				t.Fatal(err)
			}
			info, err := v.captureSnapshot(t.Context(), l, spec, tc.terminal)
			if tc.name == "failure" {
				if err == nil || !info.IsZero() || creates.Load() != 1 || v.takeFirstSnapshotBytes(l.Instance) != 0 {
					t.Fatalf("ambiguous failure allowed publication or retry: %+v %v", info, err)
				}
				for _, key := range []string{spec.StorageKey, spec.VMStateStorageKey, state.SnapshotDriveKey(snap)} {
					f, getErr := store.Get(t.Context(), key)
					if getErr == nil {
						_ = f.Close()
						t.Fatalf("published %q after failed capture", key)
					}
					if !storage.IsNotFound(getErr) {
						t.Fatal(getErr)
					}
				}
				return
			}
			if err != nil || info.MemBytes != size || creates.Load() != 1 || v.takeFirstSnapshotBytes(l.Instance) != 0 {
				t.Fatalf("capture=%+v creates=%d error=%v", info, creates.Load(), err)
			}
			mem := make([]byte, size)
			copy(mem, "guest")
			for key, want := range map[string][]byte{
				spec.StorageKey:              mem,
				spec.VMStateStorageKey:       []byte("devices"),
				state.SnapshotDriveKey(snap): []byte("drive"),
			} {
				f, err := store.Get(t.Context(), key)
				if err != nil {
					t.Fatal(err)
				}
				got, err := io.ReadAll(f)
				_ = f.Close()
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("corrupt publication of %s, err=%v", key, err)
				}
			}
		})
	}
}

func TestSparseInitRetry(t *testing.T) {
	for _, tc := range []struct {
		name           string
		retry, success bool
	}{
		{"rejected", true, true}, {"short", true, true}, {"missing_state", true, true},
		{"empty", true, true}, {"short_full", true, false}, {"failed_full", true, false},
		{"timeout", false, false}, {"cancel", false, false}, {"server_error", false, false},
		{"symlink", false, false}, {"preexisting", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			const size = 1 << 20
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.name == "preexisting" {
				if err := writeInitFixture(root, size); err != nil {
					t.Fatal(err)
				}
			}
			var kinds []string
			mode, err := createSparseInit(ctx, "test", root, size, func(kind string) error {
				kinds = append(kinds, kind)
				if kind == "Full" {
					for _, name := range []string{"mem", "vmstate"} {
						if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
							t.Fatal("retry reused partial file")
						}
					}
					switch tc.name {
					case "short_full":
						return writeInitFixture(root, 1)
					case "failed_full":
						return io.ErrUnexpectedEOF
					}
					return writeInitFixture(root, size)
				}
				switch tc.name {
				case "short":
					return writeInitFixture(root, size-1)
				case "timeout":
					return context.DeadlineExceeded
				case "server_error":
					return &fcAPIError{statusCode: 500}
				case "symlink":
					return os.Symlink("target", filepath.Join(root, "mem"))
				case "cancel":
					cancel()
				case "empty":
					return os.WriteFile(filepath.Join(root, "mem"), nil, 0600)
				case "missing_state":
					if err := writeInitFixture(root, size); err != nil {
						return err
					}
					return os.Remove(filepath.Join(root, "vmstate"))
				}
				if err := writeInitFixture(root, 1); err != nil {
					return err
				}
				return &fcAPIError{statusCode: 400}
			})
			want := []string{"Diff"}
			if tc.retry {
				want = append(want, "Full")
			}
			if tc.name == "preexisting" {
				want = nil
			}
			if !slices.Equal(kinds, want) || (err == nil) != tc.success || (mode == "full_retry") != tc.retry {
				t.Fatalf("calls=%v mode=%s err=%v", kinds, mode, err)
			}
		})
	}
}
