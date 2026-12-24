package dbarchive

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const unfinishedDB = "0f8fad5b-d9cb-469f-a165-70867728950e"

// A node that crashed while WAL and a backup arrived starts with neither
// leftover, and keeps what had arrived.
func TestNewLocalStoreClearsUnfinishedFiles(t *testing.T) {
	dir := t.TempDir()
	wal, base := filepath.Join(dir, unfinishedDB, "wal"), filepath.Join(dir, unfinishedDB, "base")
	files := map[string]bool{ // path: kept
		filepath.Join(wal, "000000010000000000000001"):          true,
		filepath.Join(wal, ".000000010000000000000002.123.tmp"): false,
		filepath.Join(base, "20261224T100000Z.json"):            true,
		filepath.Join(base, "20261224T100000Z.tar.zst"):         true,
		filepath.Join(base, ".20261224T110000Z.456.tmp"):        false,
	}
	for path := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := NewLocalStore(dir); err != nil {
		t.Fatal(err)
	}
	for path, kept := range files {
		if _, err := os.Stat(path); (err == nil) != kept {
			t.Errorf("%s: %v, want kept %v", filepath.Base(path), err, kept)
		}
	}
}

// A manifest that cannot be written leaves no backup behind, and a manifest
// without data does not hold back the next backup's upload.
func TestABackupIsStoredWholeOrNotAtAll(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := NewLocalStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	tar := baseTar(t, "0/2000028", "000000010000000000000002", at, "payload")
	base := filepath.Join(dir, unfinishedDB, "base")
	// A directory in the manifest's place fails its rename.
	if err := os.MkdirAll(filepath.Join(base, "20261224T100000Z.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutBackup(ctx, unfinishedDB, bytes.NewReader(tar), at); err == nil {
		t.Fatal("a backup without its manifest was reported stored")
	}
	entries, err := os.ReadDir(base)
	if err != nil || len(entries) != 1 {
		t.Fatalf("left behind: %v, %v", entries, err)
	}
	if err := os.Remove(filepath.Join(base, "20261224T100000Z.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "20261224T100000Z.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutBackup(ctx, unfinishedDB, bytes.NewReader(tar), at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	remote := &FileRemote{Dir: t.TempDir()}
	if n, err := (&Uploader{Store: store, Remote: remote, Prefix: "p"}).RunOnce(ctx); err != nil || n != 2 {
		t.Fatalf("uploaded %d, %v; want the good backup's two files", n, err)
	}
}
