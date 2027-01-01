package sched_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

// flipTemplateByte changes one byte of an object. With hidden set it puts the
// modification time back, which only a full read of the object can notice.
func flipTemplateByte(t *testing.T, path string, hidden bool) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte{0xff}, 1); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	at := info.ModTime()
	if !hidden {
		at = at.Add(time.Second)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func publishedTemplate(t *testing.T) (*state.MemStore, *templateCapturer, sched.ExecutionTemplateSpec, sched.RuntimeSnapshot) {
	t.Helper()
	store, capture, spec := templatePublicationFixture(t)
	entry, err := sched.NewExecutionTemplatePublisher(store, capture.backend, capture).Ensure(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	return store, capture, spec, entry
}

// adr: 171 — amendment 13: a claim reuses a recent full check of the same
// files, and any change to any of them is read in full again.
func TestRuntimeSnapshotVerificationCacheReusesOnlyUnchangedFiles(t *testing.T) {
	objects := map[string]func(state.Snapshot) string{
		"mem":     func(s state.Snapshot) string { return s.StorageKey },
		"vmstate": state.SnapshotVMStateKey,
		"drive":   state.SnapshotDriveKey,
		"backing": state.SnapshotBackingKey,
	}
	for name, key := range objects {
		t.Run(name, func(t *testing.T) {
			_, capture, _, entry := publishedTemplate(t)
			path := filepath.Join(capture.root, key(state.Snapshot{StorageKey: entry.StorageKey}))
			cache := sched.NewRuntimeSnapshotVerificationCache(capture.backend)
			if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); err != nil {
				t.Fatal(err)
			}
			flipTemplateByte(t, path, true)
			if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); err != nil {
				t.Fatalf("an unchanged file version was read again: %v", err)
			}
			flipTemplateByte(t, path, false)
			if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); !errors.Is(err, sched.ErrRuntimeSnapshotCorrupt) {
				t.Fatalf("a changed %s was trusted: %v", name, err)
			}
		})
	}
}

func TestRuntimeSnapshotVerificationCacheChecksReplacedAndMissingFiles(t *testing.T) {
	_, capture, _, entry := publishedTemplate(t)
	cache := sched.NewRuntimeSnapshotVerificationCache(capture.backend)
	if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(capture.root, state.SnapshotVMStateKey(state.Snapshot{StorageKey: entry.StorageKey}))
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Same path, size and time, but another file.
	if err := os.WriteFile(path+".new", []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Chtimes(path+".new", info.ModTime(), info.ModTime()), os.Rename(path+".new", path)); err != nil {
		t.Fatal(err)
	}
	if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); !errors.Is(err, sched.ErrRuntimeSnapshotCorrupt) {
		t.Fatalf("a replaced file was trusted: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); !errors.Is(err, sched.ErrRuntimeSnapshotCorrupt) {
		t.Fatalf("a missing file was trusted: %v", err)
	}
}

func TestRuntimeSnapshotVerificationCacheExpiresAndBindsTheDigest(t *testing.T) {
	_, capture, _, entry := publishedTemplate(t)
	cache := sched.NewRuntimeSnapshotVerificationCache(capture.backend)
	now := time.Now()
	cache.SetNow(func() time.Time { return now })
	if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); err != nil {
		t.Fatal(err)
	}
	other := entry
	other.SnapshotDigest = "0" + entry.SnapshotDigest[1:]
	if other.SnapshotDigest == entry.SnapshotDigest {
		other.SnapshotDigest = "1" + entry.SnapshotDigest[1:]
	}
	if err := cache.VerifyRuntimeSnapshot(t.Context(), other); !errors.Is(err, sched.ErrRuntimeSnapshotCorrupt) {
		t.Fatalf("a check of another digest was reused: %v", err)
	}
	if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); err != nil {
		t.Fatal(err)
	}
	flipTemplateByte(t, filepath.Join(capture.root, entry.StorageKey), true)
	now = now.Add(4 * time.Minute)
	if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); err != nil {
		t.Fatalf("a recent check was not reused: %v", err)
	}
	now = now.Add(time.Minute)
	if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); !errors.Is(err, sched.ErrRuntimeSnapshotCorrupt) {
		t.Fatalf("an old check was still trusted: %v", err)
	}
}

// The template loop's full read is what claims reuse, and corruption it finds
// stops the next claim from restoring.
func TestExecutionTemplateLoopSharesItsChecksWithClaims(t *testing.T) {
	store, capture, spec, entry := publishedTemplate(t)
	cache := sched.NewRuntimeSnapshotVerificationCache(capture.backend)
	publisher := sched.NewExecutionTemplatePublisher(store, capture.backend, capture).WithVerificationCache(cache)
	if _, err := publisher.Ensure(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	flipTemplateByte(t, filepath.Join(capture.root, entry.StorageKey), true)
	if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); err != nil {
		t.Fatalf("a claim did not reuse the loop's check: %v", err)
	}
	if _, err := publisher.Ensure(t.Context(), spec); !errors.Is(err, sched.ErrRuntimeSnapshotCorrupt) {
		t.Fatalf("the loop reused a check instead of reading the template: %v", err)
	}
	if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); !errors.Is(err, sched.ErrRuntimeSnapshotCorrupt) {
		t.Fatalf("a claim trusted a template the loop found corrupt: %v", err)
	}
}

// opaqueTemplateBackend serves readers with no file version to compare.
type opaqueTemplateBackend struct{ backend storage.StorageBackend }

func (b opaqueTemplateBackend) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	reader, err := b.backend.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	return struct{ io.ReadCloser }{reader}, nil
}

func (b opaqueTemplateBackend) Put(ctx context.Context, key string, r io.Reader) error {
	return b.backend.Put(ctx, key, r)
}

func (b opaqueTemplateBackend) Delete(ctx context.Context, key string) error {
	return b.backend.Delete(ctx, key)
}

func TestRuntimeSnapshotVerificationCacheAlwaysReadsOtherBackends(t *testing.T) {
	_, capture, _, entry := publishedTemplate(t)
	cache := sched.NewRuntimeSnapshotVerificationCache(opaqueTemplateBackend{capture.backend})
	if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); err != nil {
		t.Fatal(err)
	}
	flipTemplateByte(t, filepath.Join(capture.root, entry.StorageKey), true)
	if err := cache.VerifyRuntimeSnapshot(t.Context(), entry); !errors.Is(err, sched.ErrRuntimeSnapshotCorrupt) {
		t.Fatalf("a check without file versions was reused: %v", err)
	}
}
