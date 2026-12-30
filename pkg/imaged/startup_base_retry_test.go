// adr: 20261026181418 — a starting imaged stages a base again when another
// node's release changed it, instead of exiting.
package imaged

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/imagechain"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// fakeStartupClock advances by every wait, which then returns fail.
type fakeStartupClock struct {
	t     time.Time
	waits int
	fail  error
}

func (c *fakeStartupClock) retry() *startupBaseRetry {
	c.t = time.Date(2026, 12, 24, 11, 31, 23, 0, time.UTC)
	return &startupBaseRetry{now: func() time.Time { return c.t }, wait: func(_ context.Context, d time.Duration) error {
		c.waits++
		c.t = c.t.Add(d)
		return c.fail
	}}
}

// spec: §4.6
func TestRetryStaleBase(t *testing.T) {
	stale := fmt.Errorf("imaged: stage runtime base node24: %w", state.ErrApplicationStandardRuntimeStale)
	other := errors.New("imaged: pull base manifest: 503")
	tests := []struct {
		name string
		// results are the errors of the successive attempts; the last repeats.
		results   []error
		took      time.Duration
		waitErr   error
		noRetry   bool
		wantErr   error
		wantCalls int
	}{
		{name: "staged at once", results: []error{nil}, wantCalls: 1},
		{name: "another node changed the base twice", results: []error{stale, stale, nil}, wantCalls: 3},
		{name: "another failure is not retried", results: []error{other}, wantErr: other, wantCalls: 1},
		{name: "another failure after a conflict", results: []error{stale, other}, wantErr: other, wantCalls: 2},
		{name: "conflicts past the window", results: []error{stale}, took: startupBaseRetryWindow / 2, wantErr: stale, wantCalls: 3},
		{name: "imaged stops while it waits", results: []error{stale}, waitErr: context.Canceled, wantErr: stale, wantCalls: 1},
		{name: "no retry budget", results: []error{stale}, noRetry: true, wantErr: stale, wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := &fakeStartupClock{fail: tt.waitErr}
			h := &Handler{log: silentLogger()}
			retry := clock.retry()
			if !tt.noRetry {
				h.startupBaseRetry = retry
			}
			calls := 0
			err := h.RetryStaleBase(t.Context(), "node24", func() error {
				result := tt.results[min(calls, len(tt.results)-1)]
				calls++
				clock.t = clock.t.Add(tt.took)
				return result
			})
			if !errors.Is(err, tt.wantErr) || calls != tt.wantCalls {
				t.Fatalf("err=%v calls=%d, want err=%v calls=%d", err, calls, tt.wantErr, tt.wantCalls)
			}
		})
	}
}

// The window belongs to the start, not to each base, so many conflicting
// bases cannot outlast the unit's TimeoutStartSec.
func TestRetryStaleBaseSharesOneWindow(t *testing.T) {
	clock := &fakeStartupClock{}
	h := &Handler{log: silentLogger(), startupBaseRetry: clock.retry()}
	first := true
	if err := h.RetryStaleBase(t.Context(), "node24", func() error {
		if first {
			first = false
			return state.ErrApplicationStandardRuntimeStale
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	clock.t = clock.t.Add(startupBaseRetryWindow)
	calls := 0
	err := h.RetryStaleBase(t.Context(), "python312", func() error {
		calls++
		return state.ErrApplicationStandardRuntimeStale
	})
	if !errors.Is(err, state.ErrApplicationStandardRuntimeStale) || calls != 1 {
		t.Fatalf("err=%v calls=%d, want the spent window to end the start", err, calls)
	}
}

// refPuller serves several images, each by its own reference.
type refPuller struct {
	*minimalManifestPuller
	images map[string]oci.ImageResolution
}

func (p *refPuller) ResolveImage(_ context.Context, ref string, _ *oci.BasicAuth) (oci.ImageResolution, error) {
	image, ok := p.images[ref]
	if !ok {
		return oci.ImageResolution{}, fmt.Errorf("no such image in fake: %s", ref)
	}
	return image, nil
}

// add registers an image whose layers hold the given files, one per layer,
// and returns its reference.
func (p *refPuller) add(t *testing.T, name string, contents ...string) string {
	t.Helper()
	var diffs []string
	manifest := oci.Manifest{SchemaVersion: 2, MediaType: "application/vnd.oci.image.manifest.v1+json"}
	for i, body := range contents {
		layer := gzTar(t, map[string]string{fmt.Sprintf("usr/share/layer%d", i): body})
		p.layers[imagechain.Digest(layer)] = layer
		diffs = append(diffs, imagechain.Digest(layerPlainBytes(t, layer)))
		manifest.Layers = append(manifest.Layers, oci.Descriptor{Digest: imagechain.Digest(layer), Size: int64(len(layer))})
	}
	config, err := json.Marshal(map[string]any{"os": "linux", "architecture": "amd64", "rootfs": map[string]any{"type": "layers", "diff_ids": diffs}})
	if err != nil {
		t.Fatal(err)
	}
	manifest.Config = oci.Descriptor{Digest: imagechain.Digest(config), Size: int64(len(config))}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	digest := imagechain.Digest(raw)
	ref := "registry.example/" + name + "@" + digest
	p.images[ref] = oci.ImageResolution{SourceReference: ref, Reference: ref, SourceDigest: digest, Digest: digest,
		Evidence: &imagechain.Evidence{SourceManifest: raw, Config: config}}
	return ref
}

// parentHook materializes a parent, and first runs before for each call: what
// another node does while this one builds a child.
type parentHook struct {
	VMMClientIface
	calls  int
	before func(call int) error
}

func (m *parentHook) MaterializeVerifiedParentExt4(_ context.Context, want imagechain.ParentMaterialization) (imagechain.ParentMaterialization, error) {
	m.calls++
	return want, m.before(m.calls)
}

// production-us, 2026-12-24 11:30:53, rc.421 rollout: bhs-2 (rc.421) was
// building runner-node24 on the Debian parent it had just published when a
// deploy on bhs-3 (rc.420, which pins another parent image) published rc.420's
// parent. bhs-2's node24 publication was refused ("runtime inputs changed
// after admission"), its imaged exited and the rollout stopped.
//
// spec: §4.6
func TestStartupStagesAChildAgainAfterAnotherReleaseReplacedItsParent(t *testing.T) {
	const arch = "amd64"
	for _, tt := range []struct {
		name string
		// refused: vmmd already found the other node's bytes under the
		// parent's key and refused them.
		refused bool
	}{
		{name: "parent replaced while the child is built"},
		{name: "vmmd refuses the replaced parent", refused: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h, store, _, _, _ := verifiedBaseFixture(t, "complete")
			puller := &refPuller{minimalManifestPuller: &minimalManifestPuller{layers: map[string][]byte{}}, images: map[string]oci.ImageResolution{}}
			h.oci = puller
			parentRef := puller.add(t, "parent", "rc.421")
			childRef := puller.add(t, "node24", "rc.421", "node 24")
			otherParentRef := puller.add(t, "parent", "rc.420")
			env := map[string]string{"FAAS_DEPLOY_BASE_REF_DEBIAN_PARENT": parentRef, "FAAS_DEPLOY_BASE_REF_NODE24": childRef}
			lookup := func(key string) string { return env[key] }
			parentKey, childKey := storagekey.BaseForArch(RuntimeDebianParent, arch), storagekey.BaseForArch(RuntimeNode24, arch)

			otherNode := New(store, &fakeNotifier{}, puller, h.builder, h.guestInitPath, t.TempDir(), silentLogger()).
				WithStorage(mustLocalStorage(t, t.TempDir()))
			// The other node publishes its parent during the first two of
			// this node's builds.
			vmmd := &parentHook{before: func(call int) error {
				if call > 2 {
					return nil
				}
				if _, err := otherNode.EnsureBaseExt4(t.Context(), otherParentRef, parentKey, storagekey.BaseDigestForArch(RuntimeDebianParent, arch), "", "", ""); err != nil {
					t.Errorf("the other node stages its parent: %v", err)
				}
				if tt.refused {
					return errors.New("vmmd: parent artifact does not match")
				}
				return nil
			}}
			h.vmmClient = vmmd

			if _, err := h.EnsureRuntimeBase(t.Context(), RuntimeNode24, arch, lookup); !errors.Is(err, state.ErrApplicationStandardRuntimeStale) {
				t.Fatalf("one attempt = %v, want the conflict that stopped rc.421", err)
			}
			clock := &fakeStartupClock{}
			h.startupBaseRetry = clock.retry()
			if err := h.stageBaseAtStartup(t.Context(), RuntimeNode24, arch, lookup); err != nil {
				t.Fatalf("startup did not outlast the other release: %v", err)
			}
			if clock.waits != 1 || vmmd.calls != 3 {
				t.Fatalf("waits=%d child builds=%d, want one conflict and then a clean build", clock.waits, vmmd.calls)
			}
			child, err := store.GetCurrentBaseImageProducer(t.Context(), childKey)
			if err != nil || child.Input.SourceReference != childRef {
				t.Fatalf("current node24 = %q, %v; want this release's %q", child.Input.SourceReference, err, childRef)
			}
			parent, err := store.GetBaseImageProducerByID(t.Context(), child.Input.ParentProducerID)
			if err != nil || parent.Input.SourceReference != parentRef {
				t.Fatalf("node24's parent = %q, %v; want this release's %q", parent.Input.SourceReference, err, parentRef)
			}
		})
	}
}

// A parent another release published between a base's parent and child stage
// is the same conflict, and a vmmd failure with the parent unchanged is not.
//
// spec: §4.6
func TestChildBaseConflictsAreMarkedStale(t *testing.T) {
	h, _, _, _, _ := verifiedBaseFixture(t, "complete")
	puller := &refPuller{minimalManifestPuller: &minimalManifestPuller{layers: map[string][]byte{}}, images: map[string]oci.ImageResolution{}}
	h.oci = puller
	parentRef, otherRef := puller.add(t, "parent", "rc.421"), puller.add(t, "parent", "rc.420")
	childRef := puller.add(t, "node24", "rc.421", "node 24")
	child := func() error {
		_, err := h.EnsureBaseExt4(t.Context(), childRef, "base/child.ext4", "base/child.digest", "", parentRef, "base/parent.ext4")
		return err
	}
	h.vmmClient = &parentHook{before: func(int) error { return errors.New("vmmd: disk full") }}

	if _, err := h.EnsureBaseExt4(t.Context(), otherRef, "base/parent.ext4", "base/parent.digest", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := child(); !errors.Is(err, state.ErrApplicationStandardRuntimeStale) {
		t.Fatalf("child on another release's parent = %v, want a stale base", err)
	}
	if _, err := h.EnsureBaseExt4(t.Context(), parentRef, "base/parent.ext4", "base/parent.digest", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := child(); err == nil || errors.Is(err, state.ErrApplicationStandardRuntimeStale) || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("vmmd failure on the unchanged parent = %v, want it unmarked", err)
	}
}
