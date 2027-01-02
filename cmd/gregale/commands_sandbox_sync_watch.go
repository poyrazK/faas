package main

// `gregale sandbox session sync --watch` (ADR-20261218140941 slice 4): sync
// once, then again whenever either side changes, until interrupted.
//
// Local changes are heard with fsnotify (or, where watches cannot be added,
// by rescanning every few seconds); remote ones through a passive
// files:watch, which is not session activity: the session still freezes and
// pauses on its idle timers, and the watch ends or is refused while it does.
// A local change resumes a paused session and syncs; the remote watch then
// opens again, and each time it opens the directory is synced once, for
// what changed while nothing was listening. Echoes of the sync's own writes
// are suppressed: a local event syncs only when a rescan (hashes cached by
// stat) differs from the tree the last sync planned on and wrote, and a
// remote event for a path the last sync pushed is held for a short while,
// then checked by one sync, since a real change may hide among the echoes.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// Watch timings; tests shorten them.
var (
	// sandboxSyncDebounce waits for a burst of changes to settle.
	sandboxSyncDebounce = 300 * time.Millisecond
	// sandboxSyncEchoWindow ignores remote events for pushed paths.
	sandboxSyncEchoWindow = 3 * time.Second
	// sandboxSyncRemoteRetry is how long a remote watch that ended or was
	// refused (frozen, paused, unreachable) waits before opening again.
	sandboxSyncRemoteRetry = 15 * time.Second
	// sandboxSyncPollEvery rescans the local tree when fsnotify is
	// unavailable.
	sandboxSyncPollEvery = 2 * time.Second
)

// sandboxSyncWatchReady, when set, hears each time the remote watch is in
// place; tests use it to wait.
var sandboxSyncWatchReady func()

// resumeSandboxForSync resumes a paused (or pausing) session, so a local
// change under --watch reaches it.
func resumeSandboxForSync(ctx context.Context, client *Client, session api.Sandbox) (api.Sandbox, error) {
	return resumePausedSandbox(ctx, client, session, " for a local change")
}

// resumePausedSandbox resumes a paused (or pausing) session and waits for
// it; any other session is answered as it is.
func resumePausedSandbox(ctx context.Context, client *Client, session api.Sandbox, why string) (api.Sandbox, error) {
	switch session.State {
	case "pausing":
		s, err := waitSandboxSession(ctx, client, session.ID, "paused", time.Minute)
		if err != nil {
			return s, err
		}
		fallthrough
	case "paused":
		_, _ = fmt.Fprintf(osStderr, "Resuming sandbox %s%s.\n", session.ID, why)
		if _, err := client.ResumeSandbox(ctx, session.ID); err != nil {
			return session, err
		}
		return waitSandboxSession(ctx, client, session.ID, "ready", time.Minute)
	}
	return session, nil
}

// sandboxSyncWatch is one --watch run's state.
type sandboxSyncWatch struct {
	opts   sandboxSyncOptions
	client *Client
	root   *os.Root
	// rootMatcher holds the root's ignore files; each scan starts from it.
	// matcher is the last scan's, with the nested .gitignore patterns too:
	// the fsnotify goroutine reads it while the loop replaces it.
	rootMatcher *wsync.Matcher
	matcher     atomic.Pointer[wsync.Matcher]
	// unreadable are the paths a scan could not read. macOS says
	// nothing when a directory can be read again, so they are tried on a timer.
	unreadable atomic.Pointer[[]string]
	hashes     *wsync.FileCache
	// seen is the local tree as the last sync left it: what it planned on,
	// with what it pulled. An edit saved while it ran is not in it.
	seen wsync.Index
	// echoes are pushed paths whose remote events are held until then;
	// echoRecheck is when a held event is due the sync that checks it.
	echoes      map[string]time.Time
	echoRecheck time.Time
	// opened hears each time the remote watch is in place.
	opened chan struct{}
	// failed is set by a sync that stopped for a reason other than
	// conflicts (a dropped connection, a 5xx): it is tried again.
	failed bool
	// held names the deletes the last sync held, so they are told once.
	held string
	// kick reopens the remote watch after a sync.
	kick   chan struct{}
	remote chan api.SandboxWatchEvent
	local  chan string
}

func watchSandboxSync(ctx context.Context, client *Client, opts sandboxSyncOptions) int {
	root, err := os.OpenRoot(opts.Local)
	if err != nil {
		return printErr("Could not open the local directory", err)
	}
	defer func() { _ = root.Close() }()
	matcher, err := wsync.LocalMatcher(ctx, opts.Local)
	if err != nil {
		return printErr("Could not read the ignore files", err)
	}
	w := &sandboxSyncWatch{opts: opts, client: client, root: root, rootMatcher: matcher,
		hashes: openSandboxSyncHashes(opts.Local), echoes: map[string]time.Time{},
		kick: make(chan struct{}, 1), opened: make(chan struct{}, 1), remote: make(chan api.SandboxWatchEvent, 1024), local: make(chan string, 1024)}
	w.matcher.Store(matcher)
	w.opts.Resume, w.opts.HoldDeletes, w.opts.Hashes, w.opts.Told = true, true, w.hashes, new(string)
	defer saveSandboxSyncHashes(opts.Local, w.hashes)
	// A first sync that never reached the sandbox ends the watch; one that
	// stopped on conflicts waits for them to be resolved.
	if code, reached := w.sync(ctx, true); code != 0 && !reached {
		return code
	}
	switch {
	case opts.Brief:
	case jsonOutput:
		_, _ = fmt.Fprintln(osStderr, "Watching for changes; press Ctrl-C to stop.")
	default:
		_, _ = fmt.Fprintln(osStdout, "Watching for changes; press Ctrl-C to stop.")
	}
	poll := w.watchLocal(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.watchRemote(ctx)
	}()
	defer wg.Wait()
	var pollTick <-chan time.Time
	if poll {
		t := time.NewTicker(sandboxSyncPollEvery)
		defer t.Stop()
		pollTick = t.C
	}
	var settle, recheck <-chan time.Time
	// kick is false for a sync the watch's own opening asked for: were that
	// sync to reopen a watch that keeps ending, the two would spin.
	localDue, remoteDue, kick := false, false, true
	for {
		select {
		case <-ctx.Done():
			return 0
		case p := <-w.local:
			if !w.ignoredLocal(p) {
				localDue = true
				settle = time.After(sandboxSyncDebounce)
			}
		case ev := <-w.remote:
			if w.wantRemote(ev) {
				remoteDue = true
				settle = time.After(sandboxSyncDebounce)
			} else if !w.echoRecheck.IsZero() && recheck == nil {
				recheck = time.After(time.Until(w.echoRecheck))
			}
		case <-recheck:
			// The held events were echoes, or a change the sandbox made to
			// a file just pushed: a sync tells, and finds nothing to do for
			// an echo.
			recheck, w.echoRecheck = nil, time.Time{}
			remoteDue = true
			settle = time.After(0)
		case <-w.opened:
			// Nothing heard the sandbox while the watch was closed.
			remoteDue, kick = true, false
			settle = time.After(sandboxSyncDebounce)
		case <-pollTick:
			localDue = true
			settle = time.After(0)
		case <-settle:
			settle = nil
			if !remoteDue && (!localDue || !w.localChanged(ctx)) {
				localDue = false
				continue
			}
			localDue, remoteDue = false, false
			code, _ := w.sync(ctx, kick)
			kick = true
			if code != 0 && ctx.Err() == nil && w.ended(ctx) {
				return code
			}
			if w.failed && settle == nil {
				// Whatever the failed sync was carrying, either way.
				remoteDue = true
				settle = time.After(sandboxSyncRemoteRetry)
			}
		}
	}
}

// sync runs one sync and records what it left: the local tree, the paths
// it pushed (whose remote events are echoes) and, with kick, a kick for
// the remote watch, which may have ended while the session was paused.
func (w *sandboxSyncWatch) sync(ctx context.Context, kick bool) (code int, reached bool) {
	var report sandboxSyncReport
	o := w.opts
	o.Report = &report
	code = runSandboxSync(ctx, w.client, o)
	w.tellHeld(report)
	until := time.Now().Add(sandboxSyncEchoWindow)
	for _, op := range report.Planned {
		if op.Side == wsync.DirectionPush && report.Applied {
			w.echoes[op.Path] = until
		}
	}
	// A sync that failed sent nothing it can vouch for: seen stays as the
	// last good sync left it, so the edits it carried still count as
	// changes, and the loop tries again. One that stopped on conflicts
	// waits for them to be resolved, which is a change of its own.
	w.failed = code != 0 && !report.Applied && len(report.Conflicts) == 0
	if !w.failed {
		if idx, err := w.scanLocal(ctx); err == nil {
			w.seen = treeTheSyncLeft(idx, report)
		}
	}
	if kick {
		select {
		case w.kick <- struct{}{}:
		default:
		}
	}
	return code, report.SandboxID != ""
}

// tellHeld says which deletes the watch holds, once for each set: the rest
// keeps syncing, and the files stay on the side that still has them.
func (w *sandboxSyncWatch) tellHeld(report sandboxSyncReport) {
	if !report.Applied {
		return
	}
	var key strings.Builder
	for _, b := range report.HeldDeletes {
		_, _ = fmt.Fprintf(&key, "%s\x00%s\x00", b.Side, strings.Join(b.Paths, "\x00"))
	}
	if key.String() == w.held {
		return
	}
	w.held = key.String()
	for _, b := range report.HeldDeletes {
		_, _ = fmt.Fprintf(osStderr, "Holding deletes; everything else keeps syncing. %s.\n", sandboxSyncHeldText(b))
	}
	if len(report.HeldDeletes) > 0 {
		_, _ = fmt.Fprintf(osStderr, "To make them, run this once in another terminal: %s\n", w.allowCommand())
	}
}

// allowCommand is the one-time sync that makes the held deletes.
func (w *sandboxSyncWatch) allowCommand() string {
	to := "/workspace"
	if w.opts.Rel != "." {
		to += "/" + w.opts.Rel
	}
	return fmt.Sprintf("gregale sandbox session sync %s %q --to %q --direction %s --allow-deletes", w.opts.ID, w.opts.Local, to, w.opts.Direction)
}

// treeTheSyncLeft is the local tree as a sync left it: now, a scan taken
// after it, except where a path the sync did not write differs from the
// tree it planned on. That difference is an edit saved while the sync ran,
// which it did not send: kept out, the edit's own event finds it changed.
func treeTheSyncLeft(now wsync.Index, report sandboxSyncReport) wsync.Index {
	if report.scanned == nil {
		return now
	}
	wrote := map[string]bool{}
	for _, op := range report.Planned {
		if op.Side == wsync.DirectionPull {
			wrote[op.Path] = true
			if op.Op == wsync.OpMakeDir || op.Op == wsync.OpRemoveDir {
				wrote[op.Path+"/"] = true // as ScanResult.Tree names it
			}
		}
	}
	left := make(wsync.Index, len(now))
	for p, e := range now {
		left[p] = e
	}
	for p, planned := range report.scanned {
		if e, ok := now[p]; !wrote[p] && (!ok || e.Version() != planned.Version()) {
			left[p] = planned
		}
	}
	for p := range now {
		if _, ok := report.scanned[p]; !ok && !wrote[p] {
			delete(left, p)
		}
	}
	return left
}

// ended reports whether the session is gone, so watching cannot go on.
func (w *sandboxSyncWatch) ended(ctx context.Context) bool {
	s, err := w.client.GetSandbox(ctx, w.opts.ID)
	if err != nil {
		return apiErrorCode(err) == api.CodeSandboxNotFound
	}
	switch s.State {
	case "closed", "expired", "failed":
		return true
	}
	return s.CloseRequestedAt != nil
}

// noteUnreadable adds what a scan could not read. Only readableAgain takes a
// path off: a directory this scan could read again is not watched yet.
func (w *sandboxSyncWatch) noteUnreadable(skipped []wsync.Skipped) {
	var paths []string
	if was := w.unreadable.Load(); was != nil {
		paths = slices.Clone(*was)
	}
	for _, s := range skipped {
		if s.Reason == wsync.SkippedUnreadable && !slices.Contains(paths, s.Path) {
			paths = append(paths, s.Path)
		}
	}
	w.unreadable.Store(&paths)
}

// readableAgain takes the paths that can be read now off the unreadable ones.
func (w *sandboxSyncWatch) readableAgain() []string {
	was := w.unreadable.Load()
	if was == nil || len(*was) == 0 {
		return nil
	}
	var now, still []string
	for _, p := range *was {
		//nolint:forbidigo // confined to the synced directory by os.Root
		if f, err := w.root.Open(filepath.FromSlash(p)); err == nil {
			_ = f.Close()
			now = append(now, p)
		} else if !errors.Is(err, fs.ErrNotExist) {
			still = append(still, p)
		}
	}
	w.unreadable.CompareAndSwap(was, &still)
	return now
}

func (w *sandboxSyncWatch) scanLocal(ctx context.Context) (wsync.Index, error) {
	res, _, _, err := scanSandboxSyncLocal(ctx, w.root, w.opts.Local, w.rootMatcher, w.hashes, sandboxSyncBase{})
	if err != nil {
		return nil, err
	}
	w.noteUnreadable(res.Skipped)
	w.matcher.Store(res.Rules) // not Matcher: a file made readable is a change
	return res.Tree(), nil
}

// localChanged rescans the local tree (only changed files are hashed) and
// compares it with the tree the last sync left: the sync's own writes and
// events that changed nothing sync nothing.
func (w *sandboxSyncWatch) localChanged(ctx context.Context) bool {
	now, err := w.scanLocal(ctx)
	if err != nil {
		return true // let the sync report it
	}
	if len(now) != len(w.seen) {
		return true
	}
	for p, e := range now {
		s, ok := w.seen[p]
		if !ok || s.Version() != e.Version() {
			return true
		}
	}
	return false
}

func (w *sandboxSyncWatch) ignoredLocal(p string) bool {
	if p == "" || p == "." {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if strings.HasPrefix(part, wsync.StagingPrefix) || part == ".git" {
			return true
		}
	}
	info, err := w.root.Lstat(p)
	return w.matcher.Load().Ignored(p, err == nil && info.IsDir())
}

// wantRemote says whether a remote event needs a sync now: not an ignored
// or staging path, and not what may be an echo of a recent push, which
// sets echoRecheck for the loop to check once the echoes have passed.
func (w *sandboxSyncWatch) wantRemote(ev api.SandboxWatchEvent) bool {
	p := path.Clean(ev.Name)
	if p == "" || p == "." { // dropped events: the tree may have changed anywhere
		return true
	}
	for _, part := range strings.Split(p, "/") {
		if strings.HasPrefix(part, wsync.StagingPrefix) || part == ".git" {
			return false
		}
	}
	if w.matcher.Load().Ignored(p, ev.IsDir) {
		return false
	}
	if until, ok := w.echoes[p]; ok {
		if time.Now().Before(until) {
			if until.After(w.echoRecheck) {
				w.echoRecheck = until
			}
			return false
		}
		delete(w.echoes, p)
	}
	return true
}

// watchLocal watches the local tree's directories with fsnotify, adding new
// ones as they appear. It answers true when it cannot, and the tree is
// then rescanned on a timer instead.
func (w *sandboxSyncWatch) watchLocal(ctx context.Context) (poll bool) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "Cannot watch local files (%v); checking for changes every %s.\n", err, sandboxSyncPollEvery)
		return true
	}
	add := func(dir string) error {
		return filepath.WalkDir(filepath.Join(w.opts.Local, filepath.FromSlash(dir)), func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil //nolint:nilerr // a directory gone meanwhile is not watched
			}
			rel, _ := filepath.Rel(w.opts.Local, p)
			rel = filepath.ToSlash(rel)
			if rel != "." && w.ignoredLocal(rel) {
				return filepath.SkipDir
			}
			return fw.Add(p)
		})
	}
	if err := add("."); err != nil {
		_ = fw.Close()
		_, _ = fmt.Fprintf(osStderr, "Cannot watch local files (%v); checking for changes every %s.\n", err, sandboxSyncPollEvery)
		return true
	}
	go func() {
		defer func() { _ = fw.Close() }()
		retry := time.NewTicker(sandboxSyncPollEvery)
		defer retry.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-retry.C:
				for _, rel := range w.readableAgain() {
					_ = add(rel) // a file adds nothing
					select {
					case w.local <- rel:
					default:
					}
				}
			case ev, ok := <-fw.Events:
				if !ok {
					return
				}
				rel, err := filepath.Rel(w.opts.Local, ev.Name)
				if err != nil {
					continue
				}
				rel = filepath.ToSlash(rel)
				if ev.Has(fsnotify.Create) {
					if info, err := os.Lstat(ev.Name); err == nil && info.IsDir() && !w.ignoredLocal(rel) {
						_ = add(rel)
					}
				}
				select {
				case w.local <- rel:
				default: // a full queue already holds a change to sync
				}
			case err, ok := <-fw.Errors:
				if !ok {
					return
				}
				// An overflow lost events: sync anyway.
				if errors.Is(err, fsnotify.ErrEventOverflow) {
					select {
					case w.local <- ".":
					default:
					}
				}
			}
		}
	}()
	return false
}

// watchRemote keeps a passive watch on the sandbox directory open while the
// session runs. A watch that ends or is refused waits for the next sync or
// sandboxSyncRemoteRetry before it opens again; one the node cannot serve
// stops, and sandbox changes then come along with each local change's sync.
func (w *sandboxSyncWatch) watchRemote(ctx context.Context) {
	for ctx.Err() == nil {
		err := w.watchRemoteOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if apiErrorCode(err) == api.CodeSandboxUnsupported {
			_, _ = fmt.Fprintln(osStderr, "This sandbox cannot be watched without keeping it awake; its changes sync with each local change.")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-w.kick:
		case <-time.After(sandboxSyncRemoteRetry):
		}
	}
}

func (w *sandboxSyncWatch) watchRemoteOnce(ctx context.Context) error {
	session, err := w.client.GetSandbox(ctx, w.opts.ID)
	if err != nil {
		return err
	}
	if session.Token == "" || (session.State != "ready" && session.State != "frozen") {
		return fmt.Errorf("the sandbox is %s", session.State)
	}
	// Drain a kick from the sync that ran before this watch opened.
	select {
	case <-w.kick:
	default:
	}
	send := func(ev api.SandboxWatchEvent) {
		select {
		case w.remote <- ev:
		default:
		}
	}
	_, err = w.client.WatchSandboxFiles(ctx, session.ID, session.Token, w.opts.Rel, true, true, 0, api.SandboxWatchHandlers{
		Ready: func() {
			select {
			case w.opened <- struct{}{}:
			default:
			}
			if sandboxSyncWatchReady != nil {
				sandboxSyncWatchReady()
			}
		},
		Change:  send,
		Dropped: func(int) { send(api.SandboxWatchEvent{Name: "."}) },
	})
	return err
}
