package workspacearchive

// adr: 20261215080439 amendment 9 — the same files give the same archive, so
// a run's upload is reused, and a file that changed while it was read is an
// error.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"testing"
)

func memFile(name, body string) File {
	return File{Name: name, Size: int64(len(body)), Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader([]byte(body))), nil }}
}

func TestWriteFiles(t *testing.T) {
	a, b := memFile("invoices/a.pdf", "first"), memFile("orders.csv", "id\n1\n")
	var one, other bytes.Buffer
	if err := WriteFiles(&one, []File{b, a}); err != nil {
		t.Fatal(err)
	}
	if err := WriteFiles(&other, []File{a, b}); err != nil || !bytes.Equal(one.Bytes(), other.Bytes()) {
		t.Fatalf("the order changed the archive: %v", err)
	}
	gz, err := gzip.NewReader(&one)
	if err != nil {
		t.Fatal(err)
	}
	tr, got := tar.NewReader(gz), map[string]string{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(tr)
		if err != nil || h.Mode != 0o644 {
			t.Fatalf("%s: mode %o, %v", h.Name, h.Mode, err)
		}
		got[h.Name] = string(body)
	}
	if len(got) != 2 || got["invoices/a.pdf"] != "first" || got["orders.csv"] != "id\n1\n" {
		t.Errorf("archive = %v", got)
	}
}

func TestWriteFilesRefusesAChangedFile(t *testing.T) {
	for name, size := range map[string]int64{"grew": 3, "shrank": 9} {
		f := memFile("a", "12345")
		f.Size = size
		if err := WriteFiles(io.Discard, []File{f}); err == nil {
			t.Errorf("a file that %s was archived", name)
		}
	}
	gone := File{Name: "a", Open: func() (io.ReadCloser, error) { return nil, errors.New("gone") }}
	if err := WriteFiles(io.Discard, []File{gone}); err == nil {
		t.Error("a file that is gone was archived")
	}
}
