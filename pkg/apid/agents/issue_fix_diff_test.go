// adr: 20261226173000
package agents

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"testing"
)

// The run's checkout counts files alone, so an archive's headers and padding
// must not make a repository unreadable here that a run could fix.
func TestReadSourceFilesCountsOnlyFileBytes(t *testing.T) {
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	for i := range 50 {
		if err := tw.WriteHeader(&tar.Header{Name: fmt.Sprintf("top/f%d", i), Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	read := func(max int64) error {
		files, err := readSourceFiles(t.Context(), bytes.NewReader(archive.Bytes()), map[string]bool{"f49": true}, max)
		if err == nil && string(files["f49"].content) != "x" {
			t.Fatalf("files %+v", files)
		}
		return err
	}
	if err := read(50); err != nil {
		t.Fatalf("50 bytes of files: %v", err)
	}
	if read(49) == nil {
		t.Fatal("read past the limit")
	}
}
