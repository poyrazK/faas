package volbackup_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// hookStore runs a hook before chosen calls, to interleave a backup and a
// collection.
type hookStore struct {
	storage.StorageBackend
	mu     sync.Mutex
	before func(op, key string)
}

func (s *hookStore) call(op, key string) {
	s.mu.Lock()
	h := s.before
	s.mu.Unlock()
	if h != nil {
		h(op, key)
	}
}

func (s *hookStore) Put(ctx context.Context, key string, r io.Reader) error {
	s.call("put", key)
	return s.StorageBackend.Put(ctx, key, r)
}

func (s *hookStore) Delete(ctx context.Context, key string) error {
	s.call("delete", key)
	return s.StorageBackend.Delete(ctx, key)
}

func (s *hookStore) Exists(ctx context.Context, key string) (bool, error) {
	exists, _, err := storage.Exists(ctx, s.StorageBackend, key)
	return exists, err
}

func (s *hookStore) List(ctx context.Context, prefix string) ([]string, error) {
	return s.StorageBackend.(storage.LocalArtifactLister).List(ctx, prefix)
}

// nodeStore is a compute node's store: it can neither list nor delete.
type nodeStore struct{ storage.StorageBackend }

func (s nodeStore) Exists(ctx context.Context, key string) (bool, error) {
	exists, _, err := storage.Exists(ctx, s.StorageBackend, key)
	return exists, err
}

func (s nodeStore) Delete(context.Context, string) error { return storage.ErrGrantedStoreCannotDelete }

func chunkExists(t *testing.T, store storage.StorageBackend, hash string) bool {
	t.Helper()
	ok, supported, err := storage.Exists(context.Background(), store, volbackup.ChunkKey(account, hash))
	if err != nil || !supported {
		t.Fatalf("exists: %v, supported %v", err, supported)
	}
	return ok
}

// twoBackups stores b1 and b2 of a volume whose chunk 1 changed between
// them, and deletes b1's manifest: b1's chunk 1 is left over.
func twoBackups(t *testing.T, store storage.StorageBackend) (path string, b1, b2 volbackup.Manifest) {
	t.Helper()
	ctx := context.Background()
	path = volumeOf(t, 3)
	b1, _, err := volbackup.Backup(ctx, store, account, sandbox, "b1", path, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, path, volbackup.ChunkBytes, []byte("changed"))
	b2, _, err = volbackup.Backup(ctx, store, account, sandbox, "b2", path, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, volbackup.ManifestKey(account, sandbox, "b1")); err != nil {
		t.Fatal(err)
	}
	return path, b1, b2
}

func collect(t *testing.T, store storage.StorageBackend, now time.Time, expect ...string) volbackup.Collected {
	t.Helper()
	c, err := volbackup.Collect(context.Background(), store, account, expect, now)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCollectDeletesOnlyLongUnreferencedChunks(t *testing.T) {
	store := newStore(t)
	_, b1, b2 := twoBackups(t, store)
	now := time.Now()
	if c := collect(t, store, now); c.Unreferenced != 1 || c.Deleted != 0 {
		t.Fatalf("first collection: %+v", c)
	}
	if c := collect(t, store, now.Add(23*time.Hour)); c.Deleted != 0 {
		t.Fatalf("within the grace: %+v", c)
	}
	if c := collect(t, store, now.Add(25*time.Hour)); c.Deleted != 1 {
		t.Fatalf("after the grace: %+v", c)
	}
	if chunkExists(t, store, b1.Chunks[1]) {
		t.Fatal("the unreferenced chunk is still stored")
	}
	if err := volbackup.Restore(context.Background(), store, account, b2, filepath.Join(t.TempDir(), "v")); err != nil {
		t.Fatalf("the kept backup no longer restores: %v", err)
	}
	keys, _ := store.(storage.LocalArtifactLister).List(context.Background(), "sandbox-volumes/"+account+"/gc/fence-")
	if len(keys) != 0 {
		t.Fatalf("fences left: %v", keys)
	}
}

func TestCollectRefusesAnIncompleteListing(t *testing.T) {
	store := newStore(t)
	_, b1, _ := twoBackups(t, store)
	now := time.Now()
	collect(t, store, now)
	missing := volbackup.ManifestKey(account, sandbox, "b9")
	if _, err := volbackup.Collect(context.Background(), store, account, []string{missing}, now.Add(48*time.Hour)); err == nil {
		t.Fatal("collected although a known manifest is not listed")
	}
	if !chunkExists(t, store, b1.Chunks[1]) {
		t.Fatal("a chunk went")
	}
}

// A chunk due for deletion is taken up by a backup at the worst moments of
// the collection: the backup must restore whichever way they interleave.
func TestCollectAndBackupOfTheSameChunk(t *testing.T) {
	for _, at := range []string{"before the fence", "before the delete"} {
		t.Run(at, func(t *testing.T) {
			ctx := context.Background()
			store := &hookStore{StorageBackend: newStore(t)}
			_, b1, _ := twoBackups(t, store)
			now := time.Now()
			collect(t, store, now)
			// The volume's content goes back to what b1 held.
			restored := filepath.Join(t.TempDir(), "b1")
			if err := volbackup.Restore(ctx, store, account, b1, restored); err != nil {
				t.Fatal(err)
			}
			var once sync.Once
			type result struct {
				m   volbackup.Manifest
				err error
			}
			backedUp := make(chan result, 1)
			store.before = func(op, key string) {
				fence := op == "put" && strings.Contains(key, "/gc/fence-")
				chunk := op == "delete" && strings.HasSuffix(key, b1.Chunks[1])
				if at == "before the fence" && !fence || at == "before the delete" && !chunk {
					return
				}
				once.Do(func() {
					started := make(chan struct{})
					var manifest sync.Once
					store.mu.Lock()
					store.before = func(op, key string) {
						if op == "put" && strings.HasSuffix(key, "/backups/b3.json") {
							manifest.Do(func() { close(started) })
						}
					}
					store.mu.Unlock()
					go func() {
						m, _, err := volbackup.Backup(ctx, nodeStore{store}, account, sandbox, "b3", restored, nil, nil, time.Now())
						backedUp <- result{m, err}
					}()
					<-started // it found the chunk stored and is about to name it
				})
			}
			collect(t, store, now.Add(25*time.Hour))
			r := <-backedUp
			if r.err != nil {
				t.Fatal(r.err)
			}
			out := filepath.Join(t.TempDir(), "v")
			if err := volbackup.Restore(ctx, store, account, r.m, out); err != nil {
				t.Fatalf("the backup lost a chunk to the collection: %v", err)
			}
			want, _ := os.ReadFile(restored)
			if got, _ := os.ReadFile(out); !bytes.Equal(want, got) {
				t.Fatal("the backup restores something else")
			}
		})
	}
}

// A collection's fence outlives the process that died holding it, for a
// little while only.
func TestBackupPassesADeadCollectionsFence(t *testing.T) {
	ctx := context.Background()
	store := newStore(t)
	slot := time.Now().Add(-10*time.Minute).Unix() / 60
	if err := store.Put(ctx, fmt.Sprintf("sandbox-volumes/%s/gc/fence-%d", account, slot), strings.NewReader("{}")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, _, err := volbackup.Backup(ctx, store, account, sandbox, "b1", volumeOf(t, 1), nil, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// Whatever way a backup came to name a chunk, it checks it is there once its
// manifest is, unless the previous backup still vouches for it.
func TestBackupConfirmsEveryChunkItNames(t *testing.T) {
	ctx := context.Background()
	restores := func(t *testing.T, store storage.StorageBackend, m volbackup.Manifest, path string) {
		t.Helper()
		out := filepath.Join(t.TempDir(), "v")
		if err := volbackup.Restore(ctx, store, account, m, out); err != nil {
			t.Fatal(err)
		}
		want, _ := os.ReadFile(path)
		if got, _ := os.ReadFile(out); !bytes.Equal(want, got) {
			t.Fatal("the backup restores something else")
		}
	}
	t.Run("one it uploaded", func(t *testing.T) {
		store := &hookStore{StorageBackend: newStore(t)}
		path := volumeOf(t, 2)
		store.before = func(op, key string) {
			if op != "put" || !strings.HasSuffix(key, "/backups/b1.json") {
				return
			}
			keys, _ := store.List(ctx, "sandbox-volumes/"+account+"/chunks/")
			for _, k := range keys {
				_ = store.StorageBackend.Delete(ctx, k)
			}
		}
		m, _, err := volbackup.Backup(ctx, store, account, sandbox, "b1", path, nil, nil, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		restores(t, store, m, path)
	})
	t.Run("one of a deleted base", func(t *testing.T) {
		store := newStore(t)
		path := volumeOf(t, 2)
		b1, _, err := volbackup.Backup(ctx, store, account, sandbox, "b1", path, nil, nil, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{volbackup.ManifestKey(account, sandbox, "b1"), volbackup.ChunkKey(account, b1.Chunks[0])} {
			if err := store.Delete(ctx, k); err != nil {
				t.Fatal(err)
			}
		}
		m, _, err := volbackup.Backup(ctx, store, account, sandbox, "b2", path, &b1, []storage.Range{}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		restores(t, store, m, path)
	})
	t.Run("one the volume lacks", func(t *testing.T) {
		if _, _, err := volbackup.BackupPartial(ctx, newStore(t), account, sandbox, "b1", volumeOf(t, 2), nil, nil,
			map[int]string{0: strings.Repeat("a", 64)}, time.Now()); err == nil {
			t.Fatal("stored a backup that names a chunk nobody has")
		}
	})
}
