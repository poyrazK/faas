package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// outside is a files request on absolute paths.
func outside(op, path string) sandboxproto.Request {
	return sandboxproto.Request{Op: op, Path: path, Filesystem: true}
}

// adr: 20270101094500 — the files operations work outside the workspace, of
// any size, and follow the absolute links a root filesystem has.
func TestSandboxFilesAnywhere(t *testing.T) {
	f := newSandboxFixture(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := func(names ...string) string { return filepath.Join(append([]string{dir}, names...)...) }
	content := bytes.Repeat([]byte("0123456789abcdef"), 64<<10)

	req := outside(sandboxproto.OpFileWrite, p("a", "b", "big"))
	if r := f.call(t, req, bytes.NewReader(content), nil); r.code() != sandboxproto.CodeNotFound {
		t.Fatalf("a write without parents: %v", r.err)
	}
	req.Parents, req.Mode = true, 0o600
	var moved sandboxproto.TransferResult
	f.call(t, req, bytes.NewReader(content), nil).decode(t, &moved)
	if moved.Bytes != int64(len(content)) {
		t.Fatalf("wrote %d bytes, want %d", moved.Bytes, len(content))
	}
	if err := os.Symlink(p("a"), p("link")); err != nil {
		t.Fatal(err)
	}
	r := f.call(t, outside(sandboxproto.OpFileRead, p("link", "b", "big")), nil, nil)
	r.decode(t, &moved)
	if !bytes.Equal(r.data.Bytes(), content) {
		t.Fatalf("read %d bytes through a link, want what was written", r.data.Len())
	}
	// A shorter write leaves nothing of the longer file.
	f.call(t, req, strings.NewReader("short"), nil).decode(t, &moved)
	if got, err := os.ReadFile(p("a", "b", "big")); err != nil || string(got) != "short" {
		t.Fatalf("after a shorter write: %q, %v", got, err)
	}

	var info sandboxproto.FileInfo
	f.call(t, outside(sandboxproto.OpFileStat, p("a", "b", "big")), nil, nil).decode(t, &info)
	if info.Path != p("a", "b", "big") || info.Size != 5 || info.Mode != 0o600 || info.Owner == "" || info.Group == "" {
		t.Errorf("stat %+v", info)
	}
	f.call(t, outside(sandboxproto.OpFileStat, p("link")), nil, nil).decode(t, &info)
	if info.Type != sandboxproto.TypeSymlink || info.LinkTarget != p("a") {
		t.Errorf("stat of a link %+v", info)
	}

	var list sandboxproto.FileList
	f.call(t, outside(sandboxproto.OpFileList, dir), nil, nil).decode(t, &list)
	if got, want := entryPaths(list), p("a")+" "+p("link"); got != want {
		t.Errorf("list: %s, want %s", got, want)
	}
	// A link's entries keep the path the caller named.
	deep := outside(sandboxproto.OpFileList, p("link"))
	deep.Depth = 5
	f.call(t, deep, nil, nil).decode(t, &list)
	if got, want := entryPaths(list), p("link", "b")+" "+p("link", "b", "big"); got != want {
		t.Errorf("list through a link: %s, want %s", got, want)
	}

	mkdir := outside(sandboxproto.OpFileMkdir, p("x", "y"))
	mkdir.Parents = true
	f.call(t, mkdir, nil, nil).decode(t, &struct{}{})
	rename := outside(sandboxproto.OpFileRename, p("a", "b", "big"))
	rename.To = filepath.Join(f.workspace, "big")
	f.call(t, rename, nil, nil).decode(t, &struct{}{})
	if got, err := os.ReadFile(filepath.Join(f.workspace, "big")); err != nil || string(got) != "short" {
		t.Errorf("renamed into the workspace: %q, %v", got, err)
	}
	remove := outside(sandboxproto.OpFileRemove, p("x"))
	if r := f.call(t, remove, nil, nil); r.code() != sandboxproto.CodeNotEmpty {
		t.Errorf("removing a full directory: %v", r.err)
	}
	remove.Recursive = true
	f.call(t, remove, nil, nil).decode(t, &struct{}{})
	if r := f.call(t, remove, nil, nil); r.code() != sandboxproto.CodeNotFound {
		t.Errorf("removing it again: %v", r.err)
	}
}

func TestSandboxFilesAnywhereRefusals(t *testing.T) {
	f := newSandboxFixture(t)
	dir := t.TempDir()
	fifo, file := filepath.Join(dir, "fifo"), filepath.Join(dir, "file")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		req  sandboxproto.Request
		code string
	}{
		"reading a directory": {outside(sandboxproto.OpFileRead, dir), sandboxproto.CodeIsADirectory},
		"reading a FIFO":      {outside(sandboxproto.OpFileRead, fifo), sandboxproto.CodeUnsupported},
		"writing to a FIFO":   {outside(sandboxproto.OpFileWrite, fifo), sandboxproto.CodeUnsupported},
		"writing to a device": {outside(sandboxproto.OpFileWrite, "/dev/null"), sandboxproto.CodeUnsupported},
		"listing a file":      {outside(sandboxproto.OpFileList, file), sandboxproto.CodeNotADirectory},
		"removing /":          {outside(sandboxproto.OpFileRemove, "/"), sandboxproto.CodeInvalidRequest},
		"removing / by ..":    {outside(sandboxproto.OpFileRemove, "/tmp/.."), sandboxproto.CodeInvalidRequest},
		"a missing file":      {outside(sandboxproto.OpFileRead, filepath.Join(dir, "no")), sandboxproto.CodeNotFound},
	} {
		if r := f.call(t, tc.req, strings.NewReader("x"), nil); r.code() != tc.code {
			t.Errorf("%s: %v, want %s", name, r.err, tc.code)
		}
	}
}
