//go:build linux

package main

// adr: 20261212122259 — file_watch reports a workspace directory's changes
// once it is ready, follows new directories when recursive, ends when the
// directory goes away, and never watches through a link out of the
// workspace.

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

type watchRun struct {
	ready  chan struct{}
	events chan sandboxproto.WatchEvent
	done   chan struct{}
	result sandboxproto.WatchResult
	err    error
}

// startWatch runs file_watch and waits until it is ready.
func (f *sandboxFixture) startWatch(t *testing.T, req sandboxproto.Request) *watchRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	host, guest := net.Pipe()
	go f.srv.serve(ctx, guest)
	t.Cleanup(func() { _ = host.Close() })
	c, err := sandboxproto.Start(ctx, host, req)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	w := &watchRun{ready: make(chan struct{}), events: make(chan sandboxproto.WatchEvent, 1024), done: make(chan struct{})}
	go func() {
		defer close(w.done)
		raw, err := c.Wait(ctx, func(frameType uint32, body []byte) error {
			var fr sandboxproto.WatchFrame
			if frameType != sandboxproto.FrameEvent || json.Unmarshal(body, &fr) != nil {
				return errors.New("unexpected frame")
			}
			if fr.Ready {
				close(w.ready)
			}
			for _, ev := range fr.Events {
				w.events <- ev
			}
			return nil
		})
		w.err = err
		if err == nil {
			w.err = json.Unmarshal(raw, &w.result)
		}
	}()
	select {
	case <-w.ready:
	case <-w.done:
		t.Fatalf("watch ended before ready: %v", w.err)
	}
	return w
}

// waitFor reads events until want is seen.
func (w *watchRun) waitFor(t *testing.T, want sandboxproto.WatchEvent) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-w.events:
			if ev == want {
				return
			}
		case <-deadline:
			t.Fatalf("no %+v", want)
		}
	}
}

func (w *watchRun) wait(t *testing.T) {
	t.Helper()
	select {
	case <-w.done:
	case <-time.After(10 * time.Second):
		t.Fatal("watch did not end")
	}
}

func watchReq(path string, recursive bool, timeout time.Duration) sandboxproto.Request {
	return sandboxproto.Request{Op: sandboxproto.OpFileWatch, Path: path, Recursive: recursive, TimeoutMillis: timeout.Milliseconds()}
}

func TestSandboxWatchRecursive(t *testing.T) {
	f := newSandboxFixture(t)
	w := f.startWatch(t, watchReq("", true, 3*time.Second))
	file := filepath.Join(f.workspace, "a.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, sandboxproto.WatchEvent{Name: "a.txt", Type: sandboxproto.WatchCreate})
	if err := os.Mkdir(filepath.Join(f.workspace, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, sandboxproto.WatchEvent{Name: "sub", Type: sandboxproto.WatchCreate, IsDir: true})
	if err := os.WriteFile(filepath.Join(f.workspace, "sub", "b.txt"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, sandboxproto.WatchEvent{Name: "sub/b.txt", Type: sandboxproto.WatchCreate})
	if err := os.Rename(file, filepath.Join(f.workspace, "c.txt")); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, sandboxproto.WatchEvent{Name: "a.txt", Type: sandboxproto.WatchRename})
	w.waitFor(t, sandboxproto.WatchEvent{Name: "c.txt", Type: sandboxproto.WatchCreate})
	if err := os.Remove(filepath.Join(f.workspace, "c.txt")); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, sandboxproto.WatchEvent{Name: "c.txt", Type: sandboxproto.WatchRemove})
	w.wait(t)
	if w.err != nil || w.result.Reason != sandboxproto.WatchEndTimeout || w.result.Events < 6 {
		t.Fatalf("result = %+v, %v", w.result, w.err)
	}
}

func TestSandboxWatchNotRecursive(t *testing.T) {
	f := newSandboxFixture(t)
	if err := os.Mkdir(filepath.Join(f.workspace, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := f.startWatch(t, watchReq("", false, time.Second))
	if err := os.WriteFile(filepath.Join(f.workspace, "sub", "deep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.workspace, "top.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, sandboxproto.WatchEvent{Name: "top.txt", Type: sandboxproto.WatchCreate})
	w.wait(t)
	var names []string
	for len(w.events) > 0 {
		names = append(names, (<-w.events).Name)
	}
	if slices.Contains(names, "sub/deep.txt") {
		t.Fatalf("a watch that is not recursive saw %v", names)
	}
}

func TestSandboxWatchEndsWhenTheDirectoryGoes(t *testing.T) {
	f := newSandboxFixture(t)
	dir := filepath.Join(f.workspace, "gone")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w := f.startWatch(t, watchReq("gone", true, 10*time.Second))
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	w.wait(t)
	if w.err != nil || w.result.Reason != sandboxproto.WatchEndRemoved {
		t.Fatalf("result = %+v, %v", w.result, w.err)
	}
}

func TestSandboxWatchRefusals(t *testing.T) {
	f := newSandboxFixture(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(f.workspace, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.workspace, "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, code string }{
		{"link", sandboxproto.CodeNotADirectory},
		{"file", sandboxproto.CodeNotADirectory},
		{"missing", sandboxproto.CodeNotFound},
		{"/etc", sandboxproto.CodeOutsideWorkspace},
	} {
		if got := f.call(t, watchReq(tc.path, true, time.Second), nil, nil).code(); got != tc.code {
			t.Errorf("%s: code = %q, want %q", tc.path, got, tc.code)
		}
	}
}

// A recursive watch never follows a link out of the workspace: a link
// created under it is reported, and changes behind it are not.
func TestSandboxWatchDoesNotFollowLinks(t *testing.T) {
	f := newSandboxFixture(t)
	outside := t.TempDir()
	w := f.startWatch(t, watchReq("", true, 2*time.Second))
	if err := os.Symlink(outside, filepath.Join(f.workspace, "link")); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, sandboxproto.WatchEvent{Name: "link", Type: sandboxproto.WatchCreate})
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.wait(t)
	for len(w.events) > 0 {
		if ev := <-w.events; ev.Name == "link/secret" {
			t.Fatalf("watched through a link: %+v", ev)
		}
	}
}

// A batch keeps the order of a name's changes: only an event that repeats
// the name's last one is collapsed, so create, remove, create ends created.
func TestSandboxWatchQueueKeepsLastState(t *testing.T) {
	w := &dirWatcher{last: map[string]sandboxproto.WatchEvent{}}
	for _, typ := range []string{sandboxproto.WatchCreate, sandboxproto.WatchRemove, sandboxproto.WatchCreate, sandboxproto.WatchWrite, sandboxproto.WatchWrite} {
		w.queue(sandboxproto.WatchEvent{Name: "f", Type: typ})
	}
	var got []string
	for _, ev := range w.pending {
		got = append(got, ev.Type)
	}
	want := []string{sandboxproto.WatchCreate, sandboxproto.WatchRemove, sandboxproto.WatchCreate, sandboxproto.WatchWrite}
	if !slices.Equal(got, want) {
		t.Fatalf("pending = %v, want %v", got, want)
	}
}

// Entries made in a new directory before its watch is in place are
// reported as created.
func TestSandboxWatchReportsWhatANewDirectoryHolds(t *testing.T) {
	f := newSandboxFixture(t)
	w := f.startWatch(t, watchReq("", true, 3*time.Second))
	if err := os.MkdirAll(filepath.Join(f.workspace, "a", "b", "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.workspace, "a", "b", "c", "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, sandboxproto.WatchEvent{Name: "a", Type: sandboxproto.WatchCreate, IsDir: true})
	w.waitFor(t, sandboxproto.WatchEvent{Name: "a/b", Type: sandboxproto.WatchCreate, IsDir: true})
	w.waitFor(t, sandboxproto.WatchEvent{Name: "a/b/c", Type: sandboxproto.WatchCreate, IsDir: true})
	w.waitFor(t, sandboxproto.WatchEvent{Name: "a/b/c/f", Type: sandboxproto.WatchCreate})
	w.wait(t)
}
