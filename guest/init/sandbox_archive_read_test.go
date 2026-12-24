package main

// adr: 20261218142233, as built slice 2 (files)

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func keepAll(string, fs.DirEntry) (bool, bool) { return false, false }

func archiveRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func writeTestFile(t *testing.T, name string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, body, 0o640); err != nil {
		t.Fatal(err)
	}
}

// The archive holds every entry in walk order with its own bytes, whether
// it was read ahead or streamed.
func TestReadArchiveEntriesKeepsWalkOrder(t *testing.T) {
	dir := t.TempDir()
	want := map[string][]byte{"keep/empty": {}, "keep/large": bytes.Repeat([]byte("large"), archiveSmallFile),
		"keep/edge": bytes.Repeat([]byte("e"), archiveSmallFile)}
	for i := range 20 * archiveReadAhead {
		want[fmt.Sprintf("keep/d%d/f%04d", i%7, i)] = fmt.Appendf(nil, "file %d", i)
	}
	for name, body := range want {
		writeTestFile(t, filepath.Join(dir, name), body)
	}
	writeTestFile(t, filepath.Join(dir, "keep", "skipped", "x"), []byte("no"))
	writeTestFile(t, filepath.Join(dir, "outside"), []byte("no"))
	if err := os.Symlink("../outside", filepath.Join(dir, "keep", "link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "keep", "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := archiveRoot(t, dir)
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	if err := readArchiveEntries(root, "keep", func(name string, _ fs.DirEntry) (bool, bool) {
		return name == "keep/skipped", name == "keep/skipped"
	}, func(e *archiveEntry) error { _, err := e.write(root, tw); return err }); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	var order, walked []string
	files := 0
	for tr := tar.NewReader(&out); ; {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		order = append(order, strings.TrimSuffix(hdr.Name, "/"))
		switch hdr.Typeflag {
		case tar.TypeReg:
			files++
			got, err := io.ReadAll(tr)
			if err != nil || !bytes.Equal(got, want["keep/"+hdr.Name]) {
				t.Fatalf("%s holds %d bytes (%v), want %d", hdr.Name, len(got), err, len(want["keep/"+hdr.Name]))
			}
		case tar.TypeSymlink:
			if hdr.Name != "link" || hdr.Linkname != "../outside" {
				t.Fatalf("link %q to %q", hdr.Name, hdr.Linkname)
			}
		case tar.TypeDir:
		default:
			t.Fatalf("%s has type %c", hdr.Name, hdr.Typeflag)
		}
	}
	if files != len(want) {
		t.Fatalf("%d files archived, want %d", files, len(want))
	}
	if err := fs.WalkDir(root.FS(), "keep", func(name string, _ fs.DirEntry, err error) error {
		if name == "keep/skipped" {
			return fs.SkipDir
		}
		if name != "keep" && name != "keep/fifo" {
			walked = append(walked, strings.TrimPrefix(name, "keep/"))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(order, walked) {
		t.Fatal("the archive is not in walk order")
	}
}

// An error ends the archive at its place in walk order, with every reader
// stopped, however far ahead they were.
func TestReadArchiveEntriesStopsAtTheFirstError(t *testing.T) {
	dir := t.TempDir()
	for i := range 20 * archiveReadAhead {
		writeTestFile(t, filepath.Join(dir, fmt.Sprintf("f%04d", i)), []byte("x"))
	}
	root := archiveRoot(t, dir)
	full := errors.New("archive full")
	written := 0
	if err := readArchiveEntries(root, ".", keepAll, func(*archiveEntry) error {
		if written++; written == 40 {
			return full
		}
		return nil
	}); !errors.Is(err, full) || written != 40 {
		t.Fatalf("stopped after %d entries with %v", written, err)
	}

	// f0010 is listed, then gone when it is read.
	written = 0
	err := readArchiveEntries(root, ".", func(name string, _ fs.DirEntry) (bool, bool) {
		if name == "f0010" {
			if err := root.Remove(name); err != nil {
				t.Error(err)
			}
		}
		return false, false
	}, func(*archiveEntry) error { written++; return nil })
	if !errors.Is(err, fs.ErrNotExist) || written != 10 {
		t.Fatalf("a file that went stopped the archive after %d entries with %v", written, err)
	}
	if err := readArchiveEntries(root, "missing", keepAll, func(*archiveEntry) error { return nil }); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("archiving a missing directory: %v", err)
	}
}
