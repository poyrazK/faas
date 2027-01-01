package agentcontexts

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"slices"
	"testing"
)

// The limit can fall exactly between two files, where a cut archive looks
// like a complete one.
func TestWalkArchiveRefusesEveryCut(t *testing.T) {
	var plain bytes.Buffer
	tw := tar.NewWriter(&plain)
	for _, name := range []string{"r/a.md", "r/b.md"} {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	if _, err := zw.Write(plain.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	walk := func(max int64) (files int, err error) {
		err = walkArchive(t.Context(), bytes.NewReader(packed.Bytes()), "", max, func(string, *tar.Header, io.Reader) error {
			files++
			return nil
		})
		return files, err
	}
	// Each file takes a header block and a data block of 512 bytes.
	for _, max := range []int64{100, 512, 1023, 1024, 1500, 2047} {
		if files, err := walk(max); !errors.Is(err, errArchiveSize) {
			t.Errorf("limit %d: %d files, %v", max, files, err)
		}
	}
	if files, err := walk(int64(plain.Len())); err != nil || files != 2 {
		t.Errorf("at the exact size: %d files, %v", files, err)
	}
}

// A link that leads into itself makes ever longer paths.
func TestLookForEndsOnALinkLoop(t *testing.T) {
	x := &extractor{looked: map[string]bool{}, want: map[string]bool{}, parents: map[string]bool{},
		links: map[string]string{"loop": "loop/a"}, fresh: []string{"loop"}}
	x.lookFor([]string{"loop/x.md"})
	if n := len(x.reads); n < 2 || n > extractorLooksMax {
		t.Fatalf("%d paths looked for", n)
	}
	x.lookFor([]string{"loop/x.md"})
	if x.lookFor([]string{"loop/x.md"}) {
		t.Fatal("the same path is looked for again")
	}
}

// A link out of the package's directory is met again by every level of
// imports that goes through it.
func TestReadArchiveWithALinkOutOfTheDirectory(t *testing.T) {
	for _, target := range []string{"../../docs", "/docs"} {
		var archive bytes.Buffer
		zw := gzip.NewWriter(&archive)
		tw := tar.NewWriter(zw)
		for _, f := range [][2]string{
			{"docs/a.md", "A"}, {"docs/b.md", "B"}, {"pkg/agent/AGENTS.md", "Rules. @docs/a.md @notes.md"}, {"pkg/agent/notes.md", "Notes. @docs/b.md"},
		} {
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "r/" + f[0], Size: int64(len(f[1]))}); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(tw, f[1]); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "r/pkg/agent/docs", Linkname: target}); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(tw.Close(), zw.Close()); err != nil {
			t.Fatal(err)
		}
		tree, err := readRepositoryArchive(t.Context(), bytes.NewReader(archive.Bytes()), "shop", "pkg/agent", t.TempDir()+"/tree", 1<<20)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if len(tree.Bundle.Files) != 2 || !slices.Contains(tree.Reads, "docs") {
			t.Fatalf("%s: %d files, reads %v", target, len(tree.Bundle.Files), tree.Reads)
		}
	}
}
