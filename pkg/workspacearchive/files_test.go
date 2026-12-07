package workspacearchive_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestListFilesBoundsPagePathsAndPreservesOffsets(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "reports/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	var want []workspacearchive.FileEntry
	for _, name := range []string{"1.xml", "2.xml", "3.xml", "4.xml", "5.xml"} {
		path := "reports/" + strings.Repeat(strings.Repeat("a", 99)+"/", 39) + name
		if err := tw.WriteHeader(&tar.Header{Name: path, Mode: 0o600, Typeflag: tar.TypeReg, Size: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("a")); err != nil {
			t.Fatal(err)
		}
		want = append(want, workspacearchive.FileEntry{Path: path, SizeBytes: 1})
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	first, err := workspacearchive.ListFiles(bytes.NewReader(buf.Bytes()), 0, 100, 1<<20, 10)
	if err != nil || first.NextOffset != 4 || !slices.Equal(first.Files, want[:4]) {
		t.Fatalf("first listing returned %d files, next offset %d, error %v", len(first.Files), first.NextOffset, err)
	}
	second, err := workspacearchive.ListFiles(bytes.NewReader(buf.Bytes()), first.NextOffset, 100, 1<<20, 10)
	if err != nil || second.NextOffset != 0 || !slices.Equal(second.Files, want[4:]) {
		t.Fatalf("second listing returned %d files, next offset %d, error %v", len(second.Files), second.NextOffset, err)
	}
}
