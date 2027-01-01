//go:build unix

package rootfs

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func timedLayer(t *testing.T, entries ...tar.Header) *tar.Reader {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, hdr := range entries {
		hdr.Format = tar.FormatPAX
		if hdr.Mode == 0 {
			hdr.Mode = 0o755
		}
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(make([]byte, hdr.Size)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return tar.NewReader(&buf)
}

func wantTime(t *testing.T, path string, want time.Time) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(want) {
		t.Errorf("%s: time %s, want %s", path, info.ModTime().UTC(), want.UTC())
	}
}

func TestLayerKeepsModificationTimes(t *testing.T) {
	old := time.Date(2025, 8, 30, 12, 0, 0, 0, time.UTC)
	newer := old.Add(24 * time.Hour)
	epoch := time.Unix(0, 0)
	for _, overlay := range []bool{false, true} {
		dst := t.TempDir()
		opts := layerApplyOptions{preserveWhiteouts: overlay}
		first := timedLayer(t,
			tar.Header{Name: "./", Typeflag: tar.TypeDir, ModTime: old},
			tar.Header{Name: "lists/", Typeflag: tar.TypeDir, ModTime: old},
			tar.Header{Name: "lists/InRelease", Typeflag: tar.TypeReg, Size: 3, ModTime: old},
			tar.Header{Name: "lists/epoch", Typeflag: tar.TypeReg, Size: 1, ModTime: epoch},
			tar.Header{Name: "lists/hard", Typeflag: tar.TypeLink, Linkname: "lists/InRelease", ModTime: newer},
			tar.Header{Name: "lists/dangling", Typeflag: tar.TypeSymlink, Linkname: "/no/such/file", ModTime: old},
		)
		if err := applyLayer(dst, first, opts); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]time.Time{
			"": old, "lists": old, "lists/InRelease": old, "lists/epoch": epoch, "lists/hard": old, "lists/dangling": old,
		} {
			wantTime(t, filepath.Join(dst, name), want)
		}
		second := timedLayer(t,
			tar.Header{Name: "lists/", Typeflag: tar.TypeDir, ModTime: newer},
			tar.Header{Name: "lists/InRelease", Typeflag: tar.TypeReg, Size: 4, ModTime: newer},
		)
		if err := applyLayer(dst, second, opts); err != nil {
			t.Fatal(err)
		}
		wantTime(t, filepath.Join(dst, "lists"), newer)
		wantTime(t, filepath.Join(dst, "lists/InRelease"), newer)
		wantTime(t, filepath.Join(dst, "lists/epoch"), epoch)
	}
}

// A hostile layer declares directories, then swaps one for a link to a host
// path. Neither the link's target nor what lies below it may be dated.
func TestLayerTimesStayInsideTheRoot(t *testing.T) {
	host := t.TempDir()
	if err := os.Mkdir(filepath.Join(host, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	marker := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, p := range []string{filepath.Join(host, "sub"), host} {
		if err := os.Chtimes(p, marker, marker); err != nil {
			t.Fatal(err)
		}
	}
	times := layerTimes{dirs: []layerDirTime{{name: "a", at: time.Unix(0, 0)}, {name: "a/sub", at: time.Unix(0, 0)}, {name: "gone", at: time.Unix(0, 0)}}}
	dst := t.TempDir()
	if err := os.Symlink(host, filepath.Join(dst, "a")); err != nil {
		t.Fatal(err)
	}
	if err := times.finish(dst); err != nil {
		t.Fatal(err)
	}
	wantTime(t, host, marker)
	wantTime(t, filepath.Join(host, "sub"), marker)
}
