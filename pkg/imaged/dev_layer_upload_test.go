package imaged

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

// gatedParent is a shared store whose uploads wait for open and fail while
// failing is set.
type gatedParent struct {
	mu      sync.Mutex
	objects map[string][]byte
	open    chan struct{}
	failing atomic.Bool
	puts    atomic.Int32
}

func newGatedParent() *gatedParent {
	return &gatedParent{objects: map[string][]byte{}, open: make(chan struct{})}
}

func (p *gatedParent) Put(ctx context.Context, key string, r io.Reader) error {
	p.puts.Add(1)
	select {
	case <-p.open:
	case <-ctx.Done():
		return ctx.Err()
	}
	if p.failing.Load() {
		return errors.New("store unavailable")
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.objects[key] = b
	return nil
}

func (p *gatedParent) Get(_ context.Context, key string) (io.ReadCloser, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b, ok := p.objects[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (p *gatedParent) Delete(_ context.Context, key string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.objects, key)
	return nil
}

func (p *gatedParent) has(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.objects[key]
	return ok
}

type devLayerFixture struct {
	store  *state.MemStore
	parent *gatedParent
	cache  *storage.LocalCacheBackend
	h      *Handler
	flag   *atomic.Bool
	app    state.App
	dep    state.Deployment
	node   state.ComputeNode
	key    string
}

func newDevLayerFixture(t *testing.T) devLayerFixture {
	t.Helper()
	ctx := t.Context()
	st := state.NewMemStore()
	node, err := st.CreateComputeNode(ctx, state.ComputeNode{Name: "node-a", TargetURL: "tcp://127.0.0.1:1", AdmissionCeilingMB: 1024, VCPUBudget: 2, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	acct, err := st.CreateAccount(ctx, "dev-layer@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "dev-env", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, PreviewOfSlug: "web", NodeID: node.ID})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployImaging})
	if err != nil {
		t.Fatal(err)
	}
	parent := newGatedParent()
	cache, err := storage.NewLocalCacheBackend(parent, t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	flag := &atomic.Bool{}
	flag.Store(true)
	h := New(st, &fakeNotifier{}, nil, nil, "", t.TempDir(), silentLogger()).
		WithStorage(cache).WithNodeName(node.Name).WithDevLayerUploadAsync(flag)
	h.devLayerUploads.retryMin, h.devLayerUploads.retryMax = time.Millisecond, 2*time.Millisecond
	t.Cleanup(func() {
		select {
		case <-parent.open:
		default:
			close(parent.open)
		}
		parent.failing.Store(false)
		h.WaitDevLayerUploads()
	})
	return devLayerFixture{store: st, parent: parent, cache: cache, h: h, flag: flag, app: app, dep: dep, node: node, key: "apps/dev-env/" + dep.ID + ".ext4"}
}

// build writes the layer as the rootfs builder does and holds its upload.
func (f devLayerFixture) build(t *testing.T) bool {
	t.Helper()
	ctx := t.Context()
	buildCtx, node := f.h.devLayerBuildContext(ctx, f.cache, f.app, f.dep, f.key)
	put := make(chan error, 1)
	go func() { put <- f.cache.Put(buildCtx, f.key, strings.NewReader("layer")) }()
	if node == "" {
		// Uploaded first: the put waits for the shared store.
		close(f.parent.open)
	}
	if err := <-put; err != nil {
		t.Fatalf("put layer: %v", err)
	}
	pending, err := f.h.holdDevLayerUpload(ctx, f.cache, f.dep.ID, node, f.key)
	if err != nil {
		t.Fatalf("holdDevLayerUpload: %v", err)
	}
	return pending
}

// adr: 20261204195146 — a developer layer built on its owner's node is handed
// off before the shared store has it, recorded as pending on the node, and
// uploaded in the background through failures; the record is cleared after.
func TestDevLayerHandedOffBeforeItsUpload(t *testing.T) {
	f := newDevLayerFixture(t)
	f.parent.failing.Store(true)
	if !f.build(t) {
		t.Fatal("the layer is not pending")
	}
	if f.parent.has(f.key) || !storage.LocalOnly(f.cache, f.key) {
		t.Fatal("the hand-off waited for the shared store")
	}
	rec, err := f.store.DeploymentLayerUpload(t.Context(), f.dep.ID)
	if err != nil || rec.State != state.DeploymentLayerPending || rec.NodeID != f.node.ID || rec.LayerKey != f.key {
		t.Fatalf("pending record = %+v, %v", rec, err)
	}
	// The shared store comes back after failed attempts.
	close(f.parent.open)
	for f.parent.puts.Load() < 3 {
		time.Sleep(time.Millisecond)
	}
	f.parent.failing.Store(false)
	f.h.WaitDevLayerUploads()
	if !f.parent.has(f.key) || storage.LocalOnly(f.cache, f.key) {
		t.Fatal("the layer was not uploaded")
	}
	if _, err := f.store.DeploymentLayerUpload(t.Context(), f.dep.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("record after the upload: %v; want ErrNotFound", err)
	}
}

// adr: 20261204195146 — with the setting off, for a build on another node, or
// for a production deployment, the layer is uploaded before the hand-off.
func TestDevLayerUploadedFirstOtherwise(t *testing.T) {
	for name, change := range map[string]func(*devLayerFixture){
		"setting off":        func(f *devLayerFixture) { f.flag.Store(false) },
		"built on another":   func(f *devLayerFixture) { f.h.nodeName = "node-b" },
		"production deploy":  func(f *devLayerFixture) { f.app.PreviewOfSlug = "" },
		"environment branch": func(f *devLayerFixture) { f.dep.Reason = state.EnvironmentBranchDeploymentReason },
	} {
		t.Run(name, func(t *testing.T) {
			f := newDevLayerFixture(t)
			change(&f)
			if f.build(t) {
				t.Fatal("the layer is pending")
			}
			if !f.parent.has(f.key) || storage.LocalOnly(f.cache, f.key) {
				t.Fatal("the layer was not uploaded before the hand-off")
			}
			if _, err := f.store.DeploymentLayerUpload(t.Context(), f.dep.ID); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("record: %v; want ErrNotFound", err)
			}
		})
	}
}

// adr: 20261204195146 — an upload that keeps failing past its window marks
// the layer lost and leaves the node's copy to eviction; a restarted imaged
// resumes the uploads pending on its node.
func TestDevLayerUploadGivesUpOrResumes(t *testing.T) {
	t.Run("gives up", func(t *testing.T) {
		f := newDevLayerFixture(t)
		f.h.devLayerUploads.giveUp = 20 * time.Millisecond
		f.parent.failing.Store(true)
		close(f.parent.open)
		if !f.build(t) {
			t.Fatal("the layer is not pending")
		}
		f.h.WaitDevLayerUploads()
		rec, err := f.store.DeploymentLayerUpload(t.Context(), f.dep.ID)
		if err != nil || rec.State != state.DeploymentLayerLost {
			t.Fatalf("record = %+v, %v; want lost", rec, err)
		}
		if storage.LocalOnly(f.cache, f.key) {
			t.Fatal("a lost layer is still pinned")
		}
	})
	t.Run("resumes", func(t *testing.T) {
		f := newDevLayerFixture(t)
		ctx := t.Context()
		if err := f.cache.PutLocal(ctx, f.key, strings.NewReader("layer")); err != nil {
			t.Fatal(err)
		}
		if err := f.store.MarkDeploymentLayerPending(ctx, f.dep.ID, f.node.ID, f.key); err != nil {
			t.Fatal(err)
		}
		close(f.parent.open)
		if n, err := f.h.ResumeDevLayerUploads(ctx); err != nil || n != 1 {
			t.Fatalf("ResumeDevLayerUploads = %d, %v; want 1", n, err)
		}
		f.h.WaitDevLayerUploads()
		if !f.parent.has(f.key) {
			t.Fatal("the resumed upload did not reach the shared store")
		}
		if _, err := f.store.DeploymentLayerUpload(ctx, f.dep.ID); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("record after the resumed upload: %v; want ErrNotFound", err)
		}
	})
}
