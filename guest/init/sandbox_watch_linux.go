//go:build linux

package main

// Files watch (ADR-20261212122259): inotify on a workspace directory.
// Every directory is opened through the workspace's os.Root and watched by
// its /proc/self/fd path, so no symlink can point a watch outside the
// workspace.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// watchBatchWindow is how long events gather before one frame carries them.
const watchBatchWindow = 50 * time.Millisecond

const watchMask = unix.IN_CREATE | unix.IN_MODIFY | unix.IN_ATTRIB | unix.IN_DELETE | unix.IN_MOVED_FROM |
	unix.IN_MOVED_TO | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_EXCL_UNLINK | unix.IN_ONLYDIR

// fileWatch runs file_watch until its timeout, until the directory goes
// away, or until the host closes the connection.
func (s *sandboxServer) fileWatch(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	if n := s.watches.Add(1); n > sandboxproto.MaxWatches {
		s.watches.Add(-1)
		return nil, sandboxError(sandboxproto.CodeLimit, "the session runs at most %d watches at once", sandboxproto.MaxWatches)
	}
	defer s.watches.Add(-1)
	root, rel, err := s.openWorkspace("path", req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, fileError(rel, err)
	}
	if !info.IsDir() {
		return nil, sandboxError(sandboxproto.CodeNotADirectory, "%s is not a directory", rel)
	}
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, sandboxError(sandboxproto.CodeInternal, "start the watch: %v", err)
	}
	w := &dirWatcher{root: root, base: rel, recursive: req.Recursive, fd: fd, file: os.NewFile(uintptr(fd), "inotify"),
		dirs: map[int]string{}}
	defer func() { _ = w.file.Close() }()
	if err := w.addTree(".", false); err != nil {
		return nil, err
	}
	w.rootWD = w.wdOf(".")
	if err := call.Event(sandboxproto.WatchFrame{Ready: true}); err != nil {
		return nil, err
	}
	stop := w.stopOn(ctx, call, time.Duration(req.TimeoutMillis)*time.Millisecond)
	defer stop()
	return w.run(call)
}

// dirWatcher is one watch: an inotify instance and the directories it
// follows, by watch descriptor, relative to base.
type dirWatcher struct {
	root      *os.Root
	base      string
	recursive bool
	fd        int
	file      *os.File
	dirs      map[int]string
	rootWD    int

	mu     sync.Mutex
	reason string

	events, dropped int64
	batchStart      time.Time
	pending         []sandboxproto.WatchEvent
	last            map[string]sandboxproto.WatchEvent // last event queued per name in this batch
	batchDropped    int
	unwatched       int
}

// stopOn closes the inotify file when the watch must end, which ends run.
func (w *dirWatcher) stopOn(ctx context.Context, call *sandboxproto.Call, timeout time.Duration) func() {
	done := make(chan struct{})
	go func() {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		reason := ""
		select {
		case <-timer.C:
			reason = sandboxproto.WatchEndTimeout
		case <-ctx.Done():
			reason = sandboxproto.WatchEndClosed
		case <-hostClosed(call):
			reason = sandboxproto.WatchEndClosed
		case <-done:
			return
		}
		w.end(reason)
		_ = w.file.SetReadDeadline(time.Now())
	}()
	return func() { close(done) }
}

// hostClosed is closed when the host has closed its side.
func hostClosed(call *sandboxproto.Call) <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		for range call.Inbound() {
		}
		close(ch)
	}()
	return ch
}

// end records why the watch ends; the first reason wins.
func (w *dirWatcher) end(reason string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.reason == "" {
		w.reason = reason
	}
}

func (w *dirWatcher) ended() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reason
}

// run reads events and sends them in batches until the watch ends.
func (w *dirWatcher) run(call *sandboxproto.Call) (any, error) {
	buf := make([]byte, 64<<10)
	w.last = map[string]sandboxproto.WatchEvent{}
	for {
		if reason := w.ended(); reason != "" {
			if err := w.flush(call); err != nil && reason != sandboxproto.WatchEndClosed {
				return nil, err
			}
			return sandboxproto.WatchResult{Reason: reason, Events: w.events, Dropped: w.dropped}, nil
		}
		// A batch goes out one window after its first event, even while
		// events keep coming.
		deadline := time.Now().Add(watchBatchWindow)
		if w.hasPending() {
			deadline = w.batchStart.Add(watchBatchWindow)
		}
		_ = w.file.SetReadDeadline(deadline)
		n, err := w.file.Read(buf)
		switch {
		case err == nil:
			if !w.hasPending() {
				w.batchStart = time.Now()
			}
			w.parse(buf[:n])
			if time.Since(w.batchStart) < watchBatchWindow {
				continue
			}
		case errors.Is(err, os.ErrDeadlineExceeded):
		default:
			return nil, sandboxError(sandboxproto.CodeInternal, "read the watch: %v", err)
		}
		if err := w.flush(call); err != nil {
			return nil, err
		}
	}
}

func (w *dirWatcher) hasPending() bool {
	return len(w.pending) > 0 || w.batchDropped > 0 || w.unwatched > 0
}

// flush sends the pending batch, if any.
func (w *dirWatcher) flush(call *sandboxproto.Call) error {
	if !w.hasPending() {
		return nil
	}
	f := sandboxproto.WatchFrame{Events: w.pending, Dropped: w.batchDropped, Unwatched: w.unwatched}
	w.events += int64(len(w.pending))
	w.dropped += int64(w.batchDropped)
	w.pending, w.batchDropped, w.unwatched = nil, 0, 0
	clear(w.last)
	return call.Event(f)
}

// parse handles the events in one read.
func (w *dirWatcher) parse(b []byte) {
	// struct inotify_event: int32 wd, uint32 mask, uint32 cookie, uint32
	// len, then len bytes of NUL-padded name, in the host's byte order.
	for len(b) >= unix.SizeofInotifyEvent {
		wd := int32(binary.NativeEndian.Uint32(b[0:4]))
		mask := binary.NativeEndian.Uint32(b[4:8])
		nameLen := binary.NativeEndian.Uint32(b[12:16])
		end := unix.SizeofInotifyEvent + int(nameLen)
		if end > len(b) {
			return
		}
		name := strings.TrimRight(string(b[unix.SizeofInotifyEvent:end]), "\x00")
		b = b[end:]
		w.handle(int(wd), mask, name)
	}
}

// handle maps one inotify event and keeps the followed directories.
func (w *dirWatcher) handle(wd int, mask uint32, name string) {
	if mask&unix.IN_Q_OVERFLOW != 0 {
		w.batchDropped++
		return
	}
	if mask&unix.IN_IGNORED != 0 {
		delete(w.dirs, wd)
		if wd == w.rootWD {
			w.end(sandboxproto.WatchEndRemoved)
		}
		return
	}
	if mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) != 0 {
		if wd == w.rootWD {
			w.end(sandboxproto.WatchEndRemoved)
		}
		return
	}
	dir, ok := w.dirs[wd]
	if !ok || name == "" {
		return
	}
	rel := path.Join(dir, name)
	isDir := mask&unix.IN_ISDIR != 0
	var kind string
	switch {
	case mask&unix.IN_CREATE != 0, mask&unix.IN_MOVED_TO != 0:
		w.queue(sandboxproto.WatchEvent{Name: rel, Type: sandboxproto.WatchCreate, IsDir: isDir})
		if isDir && w.recursive {
			w.follow(rel)
		}
		return
	case mask&unix.IN_MOVED_FROM != 0:
		kind = sandboxproto.WatchRename
		if isDir {
			w.forget(rel)
		}
	case mask&unix.IN_DELETE != 0:
		kind = sandboxproto.WatchRemove
	case mask&unix.IN_MODIFY != 0:
		kind = sandboxproto.WatchWrite
	case mask&unix.IN_ATTRIB != 0:
		kind = sandboxproto.WatchChmod
	default:
		return
	}
	w.queue(sandboxproto.WatchEvent{Name: rel, Type: kind, IsDir: isDir})
}

// queue adds an event to the batch. Only an event that repeats the last one
// queued for the same name is dropped (a burst of writes): create, remove,
// create keeps all three, so the batch ends in the name's real state.
// Events past MaxWatchBatch are counted.
func (w *dirWatcher) queue(ev sandboxproto.WatchEvent) {
	if prev, ok := w.last[ev.Name]; ok && prev == ev {
		return
	}
	if len(w.pending) >= sandboxproto.MaxWatchBatch {
		w.batchDropped++
		return
	}
	w.last[ev.Name] = ev
	w.pending = append(w.pending, ev)
}

// follow watches a directory created or moved in under a recursive watch,
// with what is already in it. Entries made before its watch was in place
// raised no event of their own, so each is reported as created.
func (w *dirWatcher) follow(rel string) {
	if err := w.addTree(rel, true); err != nil {
		var ge *sandboxproto.GuestError
		if errors.As(err, &ge) && ge.Code == sandboxproto.CodeLimit {
			w.unwatched++
		}
	}
}

// forget stops following a directory moved away, and those under it.
func (w *dirWatcher) forget(rel string) {
	for wd, dir := range w.dirs {
		if wd != w.rootWD && (dir == rel || strings.HasPrefix(dir, rel+"/")) {
			_, _ = unix.InotifyRmWatch(w.fd, uint32(wd))
			delete(w.dirs, wd)
		}
	}
}

// addTree watches rel and, for a recursive watch, every directory under
// it. Symlinks are not followed. More than MaxWatchDirs is CodeLimit. With
// announce, every entry it lists is queued as created.
func (w *dirWatcher) addTree(rel string, announce bool) error {
	queue := []string{rel}
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		if len(w.dirs) >= sandboxproto.MaxWatchDirs {
			return sandboxError(sandboxproto.CodeLimit, "a watch follows at most %d directories", sandboxproto.MaxWatchDirs)
		}
		entries, err := w.add(dir)
		if err != nil {
			if dir == rel {
				return err
			}
			continue // gone or unreadable since it was listed
		}
		if !w.recursive {
			return nil
		}
		for _, e := range entries {
			isDir := e.Type()&fs.ModeType == fs.ModeDir
			if announce {
				w.queue(sandboxproto.WatchEvent{Name: path.Join(dir, e.Name()), Type: sandboxproto.WatchCreate, IsDir: isDir})
			}
			if isDir {
				queue = append(queue, path.Join(dir, e.Name()))
			}
		}
	}
	return nil
}

// add watches one directory and lists it.
func (w *dirWatcher) add(rel string) ([]fs.DirEntry, error) {
	//nolint:forbidigo // os.Root.Open stays inside the workspace root, as every files op does
	d, err := w.root.Open(path.Join(w.base, rel))
	if err != nil {
		return nil, fileError(rel, err)
	}
	defer func() { _ = d.Close() }()
	wd, err := unix.InotifyAddWatch(w.fd, fmt.Sprintf("/proc/self/fd/%d", d.Fd()), watchMask)
	if err != nil {
		if errors.Is(err, unix.ENOSPC) {
			return nil, sandboxError(sandboxproto.CodeLimit, "the guest's inotify watch limit is reached")
		}
		return nil, sandboxError(sandboxproto.CodeInternal, "watch %s: %v", rel, err)
	}
	w.dirs[wd] = rel
	if !w.recursive {
		return nil, nil
	}
	entries, err := d.ReadDir(-1)
	if err != nil {
		return nil, fileError(rel, err)
	}
	return entries, nil
}

// wdOf is the watch descriptor of a followed directory.
func (w *dirWatcher) wdOf(rel string) int {
	for wd, dir := range w.dirs {
		if dir == rel {
			return wd
		}
	}
	return -1
}
