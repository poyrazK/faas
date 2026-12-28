package imaged

// adr: 736

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
)

// releaseBuilder records which runtime each staging build is for, and lets a
// test hold, fail or react to one runtime's build.
type releaseBuilder struct {
	*fakeBuilder
	mu     sync.Mutex
	builds []string
	hook   func(ctx context.Context, runtime string) error
}

func (b *releaseBuilder) BuildBase(ctx context.Context, in rootfs.BaseBuildInput) (rootfs.BaseBuildResult, error) {
	runtime := strings.TrimPrefix(in.StorageKey, "base/release-staging-runner-")
	runtime = runtime[:strings.Index(runtime, "-amd64-")]
	b.mu.Lock()
	b.builds = append(b.builds, runtime)
	b.mu.Unlock()
	if b.hook != nil {
		if err := b.hook(ctx, runtime); err != nil {
			return rootfs.BaseBuildResult{}, err
		}
	}
	if err := beforeBasePublish(ctx, in); err != nil {
		return rootfs.BaseBuildResult{}, err
	}
	if err := in.Storage.Put(ctx, in.StorageKey, strings.NewReader("ext4 of "+runtime)); err != nil {
		return rootfs.BaseBuildResult{}, err
	}
	return rootfs.BaseBuildResult{ImageKey: in.StorageKey}, nil
}

func (b *releaseBuilder) built() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.builds)
}

type lockedManifestPuller struct {
	*minimalManifestPuller
	mu sync.Mutex
}

func (p *lockedManifestPuller) PullManifest(ctx context.Context, ref string) (oci.Manifest, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.minimalManifestPuller.PullManifest(ctx, ref)
}

type prestageHarness struct {
	*baseHarness
	store   *state.MemStore
	builder *releaseBuilder
}

func newPrestageHarness(t *testing.T) prestageHarness {
	t.Helper()
	puller := newTwoLayerPuller(t)
	b := &releaseBuilder{fakeBuilder: &fakeBuilder{}}
	f := newBaseHarness(t, puller, b)
	guest := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(guest, []byte("this release's PID 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := state.NewMemStore()
	f.h.oci = &lockedManifestPuller{minimalManifestPuller: puller}
	f.h.guestInitPath = guest
	f.h.store = store
	f.h.runtimeBaseStagingEnabled = true
	return prestageHarness{baseHarness: f, store: store, builder: b}
}

// releaseRefEnv pins every runtime's ref, as a production node does.
func releaseRefEnv(key string) string {
	for i, row := range DefaultRuntimeBaseRefs {
		if row.EnvOverride == key {
			return releaseRef(i)
		}
	}
	return ""
}

func releaseRef(i int) string {
	return "ghcr.io/test/runner@sha256:" + strings.Repeat(string(rune('1'+i)), 64)
}

func releaseRefFor(t *testing.T, runtime string) string {
	t.Helper()
	ref, err := ResolveDeployBaseRef(runtime, releaseRefEnv)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// seedRelease publishes a release of runtime whose bytes are body.
func (f prestageHarness) seedRelease(ctx context.Context, t *testing.T, runtime, ref, guestSHA, body string) state.RuntimeRelease {
	t.Helper()
	sum := sha256.Sum256([]byte(body))
	r := state.RuntimeRelease{Runtime: runtime, Architecture: "amd64", SourceRef: ref, GuestInitSHA256: guestSHA, LayoutVersion: baseLayoutVersion, BaseSHA256: hex.EncodeToString(sum[:])}
	r.ID = r.Identity()
	if err := f.be.Put(ctx, r.BaseKey(), strings.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	published, err := f.store.PublishRuntimeRelease(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	return published
}

func (f prestageHarness) guestSHA(t *testing.T) string {
	t.Helper()
	digest, err := guestInitBinaryDigest(f.h.guestInitPath)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimPrefix(digest, "sha256:")
}

func (f prestageHarness) published(t *testing.T, runtime string) bool {
	t.Helper()
	_, err := f.store.FindRuntimeRelease(t.Context(), state.RuntimeRelease{Runtime: runtime, Architecture: "amd64", SourceRef: releaseRefFor(t, runtime), GuestInitSHA256: f.guestSHA(t), LayoutVersion: baseLayoutVersion})
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		t.Fatal(err)
	}
	return err == nil
}

func TestPrestageRuntimeReleases(t *testing.T) {
	previousGuest := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name     string
		deployed []string // runtimes with a release of the previous guest-init
		current  []string // runtimes another node already published for this one
		failing  string
		off      bool
		built    []string
		ready    []string
	}{
		{
			name:     "runtimes deployed before are published, the others stay lazy",
			deployed: []string{"node22", "python312"},
			built:    []string{"node22", "python312"},
			ready:    []string{"node22", "python312"},
		},
		{
			name:     "a release another node published is not built again",
			deployed: []string{"node22", "python312"},
			current:  []string{"python312"},
			built:    []string{"node22"},
			ready:    []string{"node22", "python312"},
		},
		{
			name:     "a failed runtime does not stop the next one",
			deployed: []string{"node22", "python312", "go124"},
			failing:  "python312",
			built:    []string{"node22", "python312", "go124"},
			ready:    []string{"node22", "go124"},
		},
		{name: "nothing has been deployed"},
		{name: "base staging is off", deployed: []string{"node22"}, off: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPrestageHarness(t)
			f.h.runtimeBaseStagingEnabled = !tc.off
			f.builder.hook = func(_ context.Context, runtime string) error {
				if runtime == tc.failing {
					return errors.New("registry unavailable")
				}
				return nil
			}
			for _, runtime := range tc.deployed {
				f.seedRelease(t.Context(), t, runtime, releaseRefFor(t, runtime), previousGuest, "previous "+runtime)
			}
			for _, runtime := range tc.current {
				f.seedRelease(t.Context(), t, runtime, releaseRefFor(t, runtime), f.guestSHA(t), "current "+runtime)
			}
			f.h.PrestageRuntimeReleases(t.Context(), "amd64", releaseRefEnv)
			if got := f.builder.built(); !slices.Equal(got, tc.built) {
				t.Errorf("built %v, want %v", got, tc.built)
			}
			for _, runtime := range api.FunctionRuntimes {
				if runtime == api.FunctionRuntimeBinary {
					continue
				}
				if got, want := f.published(t, runtime), slices.Contains(tc.ready, runtime); got != want {
					t.Errorf("%s ready = %v, want %v", runtime, got, want)
				}
			}
		})
	}
}

// The first python312 deploy after rc.418 held the staging lock for almost
// seven minutes. A deploy of another runtime must not wait for that, and a
// second python312 deploy must join the staging instead of repeating it.
func TestRuntimeReleaseStagingBlocksOnlyItsOwnRuntime(t *testing.T) {
	f := newPrestageHarness(t)
	f.seedRelease(t.Context(), t, "python312", releaseRefFor(t, "python312"), strings.Repeat("a", 64), "previous python312")
	started, release := make(chan struct{}), make(chan struct{})
	f.builder.hook = func(ctx context.Context, runtime string) error {
		if runtime != "python312" {
			return nil
		}
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	prestaged := make(chan struct{})
	go func() {
		defer close(prestaged)
		f.h.PrestageRuntimeReleases(t.Context(), "amd64", releaseRefEnv)
	}()
	<-started

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := f.h.ensureRuntimeRelease(ctx, f.store, "node22", "amd64", releaseRefFor(t, "node22")); err != nil {
		t.Fatalf("node22 deploy while python312 is staged: %v", err)
	}

	gone, stop := context.WithCancel(t.Context())
	stop()
	if _, err := f.h.ensureRuntimeRelease(gone, f.store, "python312", "amd64", releaseRefFor(t, "python312")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled python312 deploy returned %v, want it to stop waiting", err)
	}

	joined := make(chan error, 1)
	go func() {
		_, err := f.h.ensureRuntimeRelease(ctx, f.store, "python312", "amd64", releaseRefFor(t, "python312"))
		joined <- err
	}()
	select {
	case err := <-joined:
		t.Fatalf("python312 deploy returned %v before its base was staged", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-joined; err != nil {
		t.Fatalf("python312 deploy after the staging: %v", err)
	}
	<-prestaged
	if got := f.builder.built(); !slices.Equal(got, []string{"python312", "node22"}) {
		t.Fatalf("built %v, want each runtime once", got)
	}
	if n := len(f.h.runtimeReleaseLocks.locks); n != 0 {
		t.Fatalf("%d release locks left behind", n)
	}
}

// Nodes that restart together stage the same input together. The one that
// finishes second uses the first one's release and leaves no object behind.
func TestRuntimeReleaseStagingYieldsToAnotherNodesPublication(t *testing.T) {
	f := newPrestageHarness(t)
	ref := releaseRefFor(t, "node22")
	var winner state.RuntimeRelease
	f.builder.hook = func(ctx context.Context, _ string) error {
		winner = f.seedRelease(ctx, t, "node22", ref, f.guestSHA(t), "the other node's node22")
		return nil
	}
	got, err := f.h.ensureRuntimeRelease(t.Context(), f.store, "node22", "amd64", ref)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != winner.ID {
		t.Fatalf("release %s, want the published %s", got.ID, winner.ID)
	}
	sum := sha256.Sum256([]byte("ext4 of node22"))
	loser := winner
	loser.BaseSHA256 = hex.EncodeToString(sum[:])
	loser.ID = loser.Identity()
	if rc, err := f.be.Get(t.Context(), loser.BaseKey()); err == nil {
		_ = rc.Close()
		t.Fatal("the losing build was published under a release key nothing references")
	}
}
