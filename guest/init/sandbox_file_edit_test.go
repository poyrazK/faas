package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func fileEditRequest(path, old, replacement string) sandboxproto.Request {
	return sandboxproto.Request{Op: sandboxproto.OpFileEdit, Edit: &api.SandboxFileEditRequest{Path: path, OldText: old, NewText: &replacement}}
}

func assertEditedFile(t *testing.T, name, want string) {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil || string(data) != want {
		t.Fatalf("%s: got %d bytes, want %d, err %v", name, len(data), len(want), err)
	}
	entries, err := os.ReadDir(filepath.Dir(name))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".gregale-edit-") {
			t.Fatalf("staging file left behind: %s", entry.Name())
		}
	}
}

func TestSandboxFileEditPreviewAndPublish(t *testing.T) {
	f := newSandboxFixture(t)
	const initial = "café\r\nset(item)\r\n"
	const changed = "café\r\nset($1)\r\n"
	writeSearchFile(t, f, "src/script", initial)
	name := filepath.Join(f.workspace, "src/script")
	if err := os.Chmod(name, 0o751); err != nil {
		t.Fatal(err)
	}
	fd, err := os.Open(name) //nolint:forbidigo // A test file the test itself created.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fd.Close() }()
	original, err := fd.Stat()
	if err != nil {
		t.Fatal(err)
	}
	req := fileEditRequest("src/script", "set(item)", "set($1)")
	req.Edit.DryRun = true
	var preview, result api.SandboxFileEditResult
	res := f.call(t, req, nil, nil)
	res.decode(t, &preview)
	if preview.Applied || preview.Matches != 1 || preview.BeforeBytes != len(initial) || preview.AfterBytes != len(changed) ||
		preview.BeforeSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(initial))) || preview.AfterSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(changed))) ||
		strings.Contains(string(res.raw), "set(") || res.data.Len() != 0 {
		t.Fatalf("preview: %s", res.raw)
	}
	assertEditedFile(t, name, initial)
	if info, err := os.Stat(name); err != nil || !os.SameFile(info, original) {
		t.Fatal("preview replaced the file")
	}
	req.Edit.DryRun = false
	req.Edit.ExpectedSHA256 = strings.ToUpper(preview.BeforeSHA256)
	f.call(t, req, nil, nil).decode(t, &result)
	preview.Applied = true
	if result != preview {
		t.Fatalf("edit %+v, want %+v", result, preview)
	}
	assertEditedFile(t, name, changed)
	current, err := os.Stat(name)
	if err != nil || os.SameFile(original, current) || current.Mode().Perm() != 0o751 {
		t.Fatalf("file metadata: %+v %v", current, err)
	}
	if old, err := io.ReadAll(fd); err != nil || string(old) != initial {
		t.Fatal("a reader of the original inode saw the replacement")
	}
	if again := f.call(t, req, nil, nil); again.code() != sandboxproto.CodeFileConflict {
		t.Fatalf("stale request: %v", again.err)
	}
	assertEditedFile(t, name, changed)
}

func TestSandboxFileEditConflictsAndDeletion(t *testing.T) {
	f := newSandboxFixture(t)
	const contents = "aaa\naaa"
	writeSearchFile(t, f, "notes", contents)
	name := filepath.Join(f.workspace, "notes")
	for _, text := range []string{"absent", "aaa", "aa\na", "aa"} {
		req := fileEditRequest("notes", text, "replacement")
		if text == "aa\na" {
			req.Edit.ExpectedSHA256 = strings.Repeat("0", 64)
		}
		if got := f.call(t, req, nil, nil); got.code() != sandboxproto.CodeFileConflict {
			t.Fatalf("conflict for %q: %v", text, got.err)
		}
		assertEditedFile(t, name, contents)
	}
	req := fileEditRequest("notes", "aaa", "")
	req.Edit.ExpectedMatches = 2
	var result api.SandboxFileEditResult
	f.call(t, req, nil, nil).decode(t, &result)
	if !result.Applied || result.Matches != 2 || result.AfterBytes != 1 {
		t.Fatalf("deletion %+v", result)
	}
	assertEditedFile(t, name, "\n")
	req = fileEditRequest("notes", "\n", "")
	f.call(t, req, nil, nil).decode(t, &result)
	assertEditedFile(t, name, "")
}

func TestSandboxFileEditRefusals(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "src/one", "aaa")
	writeSearchFile(t, f, "binary", "a\x00b")
	writeSearchFile(t, f, "invalid", "a\xff")
	writeSearchFile(t, f, "large", strings.Repeat("a", api.SandboxFileEditMaxBytes+1))
	writeSearchFile(t, f, "expand", strings.Repeat("a", 17))
	writeSearchFile(t, f, "hard", "a")
	if err := os.Link(filepath.Join(f.workspace, "hard"), filepath.Join(f.workspace, "second")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(f.workspace, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	for alias, target := range map[string]string{"inside": "src/one", "parent": "src", "outside": filepath.Dir(f.workspace)} {
		if err := os.Symlink(target, filepath.Join(f.workspace, alias)); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{
		"missing": sandboxproto.CodeNotFound, "src": sandboxproto.CodeIsADirectory,
		"binary": sandboxproto.CodeUnsupported, "invalid": sandboxproto.CodeUnsupported,
		"pipe": sandboxproto.CodeUnsupported, "hard": sandboxproto.CodeUnsupported,
		"large": sandboxproto.CodeTooLarge, "expand": sandboxproto.CodeTooLarge,
		"inside": sandboxproto.CodeOutsideWorkspace, "outside/x": sandboxproto.CodeOutsideWorkspace,
		"parent/one": sandboxproto.CodeOutsideWorkspace, "../x": sandboxproto.CodeOutsideWorkspace,
		"src/one": sandboxproto.CodeFileConflict,
	} {
		req := fileEditRequest(name, "a", "b")
		switch name {
		case "expand":
			req = fileEditRequest(name, "a", strings.Repeat("b", api.SandboxFileEditMaxTextBytes))
			req.Edit.ExpectedMatches = 17
		case "src/one":
			req = fileEditRequest(name, "aa", "b") // Two overlapping candidates.
		}
		if got := f.call(t, req, nil, nil); got.code() != want {
			t.Errorf("%q: got %v, want %s", name, got.err, want)
		}
	}
	assertEditedFile(t, filepath.Join(f.workspace, "src/one"), "aaa")
	assertEditedFile(t, filepath.Join(f.workspace, "expand"), strings.Repeat("a", 17))
}

func TestSandboxFileEditInterrupted(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "file", "keep")
	name := filepath.Join(f.workspace, "file")
	req := fileEditRequest("file", "keep", "changed")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.srv.handle(ctx, req, &sandboxproto.Call{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled edit: %v", err)
	}
	assertEditedFile(t, name, "keep")
	f.srv.workspaceWrites.RLock()
	busy := f.call(t, req, nil, nil)
	f.srv.workspaceWrites.RUnlock()
	if busy.code() != sandboxproto.CodeFileConflict {
		t.Fatalf("edit overlapping an upload: %v", busy.err)
	}
	assertEditedFile(t, name, "keep")
}

func TestSandboxFileEditExternalChanges(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "file", "original")
	root, err := os.OpenRoot(f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	src, err := root.Open("file")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	info, err := src.Stat()
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("original")))
	checkConflict := func() {
		t.Helper()
		err := verifyFileEdit(root, "file", src, info, digest)
		var ge *sandboxproto.GuestError
		if !errors.As(err, &ge) || ge.Code != sandboxproto.CodeFileConflict {
			t.Fatalf("expected external change conflict, got %v", err)
		}
	}
	// An in-place edit can leave size and modification time unchanged.
	writeSearchFile(t, f, "file", "modified")
	if err := root.Chtimes("file", info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	checkConflict()
	// Replacing the path with identical content must still invalidate it.
	writeSearchFile(t, f, "file", "original")
	writeSearchFile(t, f, "other", "original")
	if err := root.Rename("other", "file"); err != nil {
		t.Fatal(err)
	}
	checkConflict()
}

func TestSandboxFileEditConcurrent(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "file", "original")
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			req := fileEditRequest("file", "original", "original!")
			req.Edit.ExpectedSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("original")))
			_, err := f.srv.handle(t.Context(), req, &sandboxproto.Call{})
			results <- err
		}()
	}
	close(start)
	successes := 0
	for range 2 {
		var ge *sandboxproto.GuestError
		if err := <-results; err == nil {
			successes++
		} else if !errors.As(err, &ge) || ge.Code != sandboxproto.CodeFileConflict {
			t.Errorf("unexpected error %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("got %d successful edits", successes)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "file"), "original!")
}
