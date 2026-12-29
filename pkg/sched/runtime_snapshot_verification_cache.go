package sched

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

const (
	// runtimeSnapshotVerifiedFor bounds how long one full read of a template
	// is trusted. The template loop reads every template in full each minute,
	// so on a node that captures templates a claim rarely finds a stale check.
	runtimeSnapshotVerifiedFor = 5 * time.Minute
	// runtimeSnapshotVerifiedMax bounds the remembered checks. A node holds a
	// few templates per runtime; superseded ones are forgotten with the rest.
	runtimeSnapshotVerifiedMax = 256
)

// RuntimeSnapshotVerificationCache lets a claim reuse a recent full digest
// check of a template whose files have not changed since (ADR-171 amendment
// 13). Hashing the memory file and frozen drive takes a few hundred
// milliseconds, and every restored Run waited for it.
//
// Only objects served straight from local files are remembered: any other
// reader has no file version to compare, so it is hashed on every claim.
type RuntimeSnapshotVerificationCache struct {
	backend  storage.StorageBackend
	verifier *StorageRuntimeSnapshotVerifier
	now      func() time.Time

	mu       sync.Mutex
	verified map[string]verifiedRuntimeSnapshot
}

type verifiedRuntimeSnapshot struct {
	digest string
	files  []os.FileInfo
	at     time.Time
}

func NewRuntimeSnapshotVerificationCache(backend storage.StorageBackend) *RuntimeSnapshotVerificationCache {
	return &RuntimeSnapshotVerificationCache{
		backend: backend, verifier: NewStorageRuntimeSnapshotVerifier(backend),
		now: time.Now, verified: map[string]verifiedRuntimeSnapshot{},
	}
}

var _ RuntimeSnapshotVerifier = (*RuntimeSnapshotVerificationCache)(nil)

// VerifyRuntimeSnapshot accepts a template whose exact file versions passed a
// recent full check, and otherwise reads it in full.
func (c *RuntimeSnapshotVerificationCache) VerifyRuntimeSnapshot(ctx context.Context, snapshot RuntimeSnapshot) error {
	if c == nil || c.backend == nil {
		return ErrRuntimeSnapshotUnwired
	}
	c.mu.Lock()
	seen, ok := c.verified[snapshot.StorageKey]
	c.mu.Unlock()
	if ok && seen.digest == snapshot.SnapshotDigest && c.now().Sub(seen.at) < runtimeSnapshotVerifiedFor &&
		snapshot.Validate() == nil && sameRuntimeSnapshotFiles(seen.files, c.files(ctx, snapshot)) {
		return nil
	}
	return c.Reverify(ctx, snapshot)
}

// Reverify always reads the template in full. It replaces what claims may
// reuse, and a failed check leaves nothing to reuse.
func (c *RuntimeSnapshotVerificationCache) Reverify(ctx context.Context, snapshot RuntimeSnapshot) error {
	if c == nil || c.backend == nil {
		return ErrRuntimeSnapshotUnwired
	}
	at := c.now()
	before := c.files(ctx, snapshot)
	err := c.verifier.VerifyRuntimeSnapshot(ctx, snapshot)
	// Files that changed while they were read were not the ones checked.
	stable := err == nil && sameRuntimeSnapshotFiles(before, c.files(ctx, snapshot))
	c.mu.Lock()
	defer c.mu.Unlock()
	if !stable {
		delete(c.verified, snapshot.StorageKey)
		return err
	}
	if len(c.verified) >= runtimeSnapshotVerifiedMax {
		clear(c.verified)
	}
	c.verified[snapshot.StorageKey] = verifiedRuntimeSnapshot{digest: snapshot.SnapshotDigest, files: before, at: at}
	return nil
}

// files describes the file version behind each bundle object, or nil when any
// of them is missing or is not served from a plain local file.
func (c *RuntimeSnapshotVerificationCache) files(ctx context.Context, snapshot RuntimeSnapshot) []os.FileInfo {
	if !bundledRuntimeSnapshotFormat(snapshot.Identity.FormatVersion) {
		return nil
	}
	snap := state.Snapshot{StorageKey: snapshot.StorageKey}
	keys := []string{snap.StorageKey, state.SnapshotVMStateKey(snap), state.SnapshotDriveKey(snap), state.SnapshotBackingKey(snap)}
	files := make([]os.FileInfo, 0, len(keys))
	for _, key := range keys {
		reader, err := c.backend.Get(ctx, key)
		if err != nil || reader == nil {
			return nil
		}
		// Only a bare file: a wrapping reader may combine several objects.
		file, ok := reader.(*os.File)
		if !ok {
			_ = reader.Close()
			return nil
		}
		info, err := file.Stat()
		_ = file.Close()
		if err != nil {
			return nil
		}
		files = append(files, info)
	}
	return files
}

// sameRuntimeSnapshotFiles compares inode, size and modification time. The
// change time is left out on purpose: hard-linking a template into a jail
// moves it without touching the contents.
func sameRuntimeSnapshotFiles(a, b []os.FileInfo) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	for i := range a {
		if !os.SameFile(a[i], b[i]) || a[i].Size() != b[i].Size() || !a[i].ModTime().Equal(b[i].ModTime()) {
			return false
		}
	}
	return true
}
