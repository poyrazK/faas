package volbackup_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// adr: 20261117190000 amendment 3 — a store whose access is granted creates
// an object and never replaces it: a backup tried again, or beside another
// node's, still ends stored.

type createOnly struct {
	storage.StorageBackend
	// hidden is a key whose object the first look does not find: another
	// node stores it meanwhile.
	hidden string
}

func (s *createOnly) Exists(ctx context.Context, key string) (bool, error) {
	if key == s.hidden {
		s.hidden = ""
		return false, nil
	}
	exists, _, err := storage.Exists(ctx, s.StorageBackend, key)
	return exists, err
}

var errExists = errors.New("the object exists")

func (s *createOnly) Put(ctx context.Context, key string, r io.Reader) error {
	if rc, err := s.StorageBackend.Get(ctx, key); err == nil {
		_ = rc.Close()
		return errExists
	}
	return s.StorageBackend.Put(ctx, key, r)
}

// noProbe is a store without a cheap existence check.
type noProbe struct{ *createOnly }

func (noProbe) Exists(context.Context, string) (bool, error) {
	return false, storage.ErrExistenceUnsupported
}

func TestBackupToACreateOnlyStore(t *testing.T) {
	ctx := context.Background()
	store := &createOnly{StorageBackend: newStore(t)}
	path := filepath.Join(t.TempDir(), "v")
	if err := os.WriteFile(path, randomBytes(t, volbackup.ChunkBytes+10), 0o600); err != nil {
		t.Fatal(err)
	}
	const id = "33333333-3333-4333-8333-333333333333"
	first, _, err := volbackup.Backup(ctx, store, account, sandbox, id, path, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// The answer was lost: the same backup again keeps what is stored.
	again, _, err := volbackup.Backup(ctx, store, account, sandbox, id, path, nil, nil, time.Now())
	if err != nil || !again.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("again = %v, %v; want the first of %v", again.CreatedAt, err, first.CreatedAt)
	}
	if _, _, err := volbackup.Backup(ctx, noProbe{store}, account, sandbox, id, path, nil, nil, time.Now()); err != nil {
		t.Fatalf("without an existence check: %v", err)
	}
	// Another node stored a chunk after this one looked.
	store.hidden = volbackup.ChunkKey(account, first.Chunks[0])
	if _, _, err := volbackup.Backup(ctx, store, account, sandbox, "44444444-4444-4444-8444-444444444444", path, nil, nil, time.Now()); err != nil {
		t.Fatalf("beside another node: %v", err)
	}
	if store.hidden != "" {
		t.Fatal("the backup never looked for its chunk")
	}
	// Other contents under that ID are refused.
	writeAt(t, path, 0, []byte("changed"))
	if _, _, err := volbackup.Backup(ctx, store, account, sandbox, id, path, nil, nil, time.Now()); !errors.Is(err, errExists) {
		t.Fatalf("another backup of that ID: %v", err)
	}
}
