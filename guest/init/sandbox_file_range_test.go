package main

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxFileRange(t *testing.T) {
	f := newSandboxFixture(t)
	log := filepath.Join(f.workspace, "log")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(log, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(offset, limit int64, tail bool, size, start int64, want string) int64 {
		t.Helper()
		res := f.call(t, sandboxproto.Request{Op: sandboxproto.OpFileRange, Path: "log", Offset: offset, MaxBytes: limit, Tail: tail}, nil, nil)
		var page sandboxproto.FileRange
		res.decode(t, &page)
		if res.data.Len() != 0 || page.Data == nil || !bytes.Equal(page.Data, []byte(want)) ||
			page.Offset != start || page.NextOffset != start+int64(len(want)) || page.Size != size {
			t.Fatalf("range = %+v, streamed %d bytes", page, res.data.Len())
		}
		return page.NextOffset
	}
	write("")
	read(0, 5, true, 0, 0, "")
	write("ab\x00\xffcd")
	next := read(0, 3, false, 6, 0, "ab\x00")
	next = read(next, 5, false, 6, 3, "\xffcd")
	read(next, 1, false, 6, 6, "")
	read(0, 2, true, 6, 4, "cd")
	read(0, 8, true, 6, 0, "ab\x00\xffcd")
	write("ab\x00\xffcd++")
	read(next, 10, false, 8, 6, "++")
	write("x")
	if err := syscall.Mkfifo(filepath.Join(f.workspace, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	for path, code := range map[string]string{
		"log": sandboxproto.CodeInvalidRequest, ".": sandboxproto.CodeIsADirectory,
		"pipe": sandboxproto.CodeUnsupported, "missing": sandboxproto.CodeNotFound,
	} {
		r := f.call(t, sandboxproto.Request{Op: sandboxproto.OpFileRange, Path: path, Offset: next, MaxBytes: 2}, nil, nil)
		if r.code() != code || r.data.Len() != 0 {
			t.Errorf("%s: got %v, want %s", path, r.err, code)
		}
	}
}
