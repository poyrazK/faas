package workspacearchive_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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

func TestArchiveFilesAndExportWithSymlinks(t *testing.T) {
	const report = "<testsuite/>"
	archive := archiveWithReportLink(t, "../reports/./junit.xml", report)
	page, err := workspacearchive.ListFiles(bytes.NewReader(archive), 0, 10, 1<<20, 10)
	want := []workspacearchive.FileEntry{{Path: "reports/junit.xml", SizeBytes: int64(len(report))}}
	if err != nil || !slices.Equal(page.Files, want) || page.NextOffset != 0 {
		t.Fatalf("artifact listing = %+v, %v", page, err)
	}
	data, size, err := workspacearchive.ReadFilePrefix(bytes.NewReader(archive), "reports/junit.xml", 128, 1<<20, 10)
	if err != nil || string(data) != report || size != int64(len(report)) {
		t.Fatalf("report read = %q, %d, %v", data, size, err)
	}
	if _, _, err := workspacearchive.ReadFilePrefix(bytes.NewReader(archive), "aliases/latest.xml", 128, 1<<20, 10); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the report reader followed the alias: %v", err)
	}
	if err := workspacearchive.Validate(bytes.NewReader(archive), 1<<20, 10); err == nil {
		t.Fatal("a source upload accepted a symlink")
	}

	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := workspacearchive.Extract(bytes.NewReader(archive), root, 1<<20, 10); err != nil {
		t.Fatal(err)
	}
	if target, err := root.Readlink("aliases/latest.xml"); err != nil || filepath.ToSlash(target) != "../reports/./junit.xml" {
		t.Fatalf("exported alias = %q, %v", target, err)
	}
	if data, err := root.ReadFile("aliases/latest.xml"); err != nil || string(data) != report {
		t.Fatalf("exported alias content = %q, %v", data, err)
	}
}

func TestArchiveReportReadingIgnoresAnAbsoluteGuestSymlink(t *testing.T) {
	const report = "<testsuite/>"
	archive := archiveWithReportLink(t, "/workspace/reports/junit.xml", report)
	data, _, err := workspacearchive.ReadFilePrefix(bytes.NewReader(archive), "reports/junit.xml", 128, 1<<20, 10)
	if err != nil || string(data) != report {
		t.Fatalf("report read with guest-only link = %q, %v", data, err)
	}
	if err := workspacearchive.ValidateSnapshot(bytes.NewReader(archive), int64(len(report)), 10); err != nil {
		t.Fatalf("snapshot check rejected an archive with a guest-only link: %v", err)
	}

	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := workspacearchive.Extract(bytes.NewReader(archive), root, 1<<20, 10); err == nil {
		t.Fatal("the local export accepted a guest-only link")
	}
	if _, err := root.Lstat("aliases/latest.xml"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("absolute link was installed: %v", err)
	}
}

func TestArchiveExportRejectsAmbiguousLinkTarget(t *testing.T) {
	archive := archiveWithReportLink(t, "old/../../reports/junit.xml", "<testsuite/>")
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := workspacearchive.Extract(bytes.NewReader(archive), root, 1<<20, 10); err == nil {
		t.Fatal("local export rewrote an ambiguous link target")
	}
	if _, err := root.Lstat("aliases/latest.xml"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ambiguous link was installed: %v", err)
	}
}

func archiveWithReportLink(t *testing.T, target, report string) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "aliases/latest.xml", Typeflag: tar.TypeSymlink, Linkname: target, Mode: 0o777}); err != nil {
		t.Fatal(err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: "reports/junit.xml", Typeflag: tar.TypeReg, Size: int64(len(report)), Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(report)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
