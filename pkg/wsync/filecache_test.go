package wsync

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// readCounter counts the files a scan had to read.
type readCounter struct {
	*FileCache
	puts int
}

func (c *readCounter) Put(k StatKey, h string) {
	c.puts++
	c.FileCache.Put(k, h)
}

// scanWithFileCache scans dir as a new process would and answers the
// manifest and how many files were read.
func scanWithFileCache(t *testing.T, dir, file string) (Index, int) {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	c := &readCounter{FileCache: OpenFileCache(file)}
	res, err := Scan(context.Background(), root, ".", ScanOptions{Cache: c, Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	return NewIndex(res.Entries), c.puts
}

// settle makes the files old enough for their hashes to be saved. Only the
// kernel sets a change time, so this waits.
func settle() { time.Sleep(fileCacheSettle + 50*time.Millisecond) }

func TestFileCacheReadsOnlyWhatChanged(t *testing.T) {
	dir, file := t.TempDir(), filepath.Join(t.TempDir(), "sub", "hashes")
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a", "one")
	write("b", "two")
	write("gone", "three")

	// Files just written are hashed again by the next run: a write in the
	// same clock tick would look the same.
	if _, reads := scanWithFileCache(t, dir, file); reads != 3 {
		t.Fatalf("the first scan read %d files, want 3", reads)
	}
	if _, reads := scanWithFileCache(t, dir, file); reads != 3 {
		t.Fatalf("a scan right after the writes read %d files, want 3", reads)
	}
	if statKeyHasNoChangeTime(t, dir) {
		t.Skip("no change times here: hashes are never saved")
	}
	settle()
	before, _ := scanWithFileCache(t, dir, file)
	if after, reads := scanWithFileCache(t, dir, file); reads != 0 || after["a"] != before["a"] || len(after) != 3 {
		t.Fatalf("an unchanged tree: read %d files, %v", reads, after)
	}

	// The same size and modification time do not hide a change.
	info, err := os.Stat(filepath.Join(dir, "a"))
	if err != nil {
		t.Fatal(err)
	}
	write("a", "ONE")
	if err := os.Chtimes(filepath.Join(dir, "a"), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "gone")); err != nil {
		t.Fatal(err)
	}
	after, reads := scanWithFileCache(t, dir, file)
	if reads != 1 || after["a"].Hash == before["a"].Hash || after["b"] != before["b"] || len(after) != 2 {
		t.Fatalf("after an edit and a delete: read %d files, %v", reads, after)
	}
	if n := len(OpenFileCache(file).saved); n != 1 {
		t.Errorf("the file holds %d hashes, want b's only", n)
	}
}

func statKeyHasNoChangeTime(t *testing.T, dir string) bool {
	t.Helper()
	info, err := os.Stat(filepath.Join(dir, "a"))
	if err != nil {
		t.Fatal(err)
	}
	return statKey("a", info).CtimeNs == 0
}

func TestFileCacheIgnoresADamagedFile(t *testing.T) {
	dir, file := t.TempDir(), filepath.Join(t.TempDir(), "hashes")
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("not a cache"), 0o600); err != nil {
		t.Fatal(err)
	}
	if idx, reads := scanWithFileCache(t, dir, file); reads != 1 || len(idx) != 1 {
		t.Fatalf("read %d files, %v", reads, idx)
	}
}
