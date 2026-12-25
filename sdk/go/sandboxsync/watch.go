//go:build go1.25

package sandboxsync

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gregale-dev/gregale-go/internal/wsync"
)

// Watch timings.
const (
	// settleFor is how long a burst of changes gets to settle.
	settleFor = 300 * time.Millisecond
	// retryAfter is how long a failed sync, or a sandbox watch that ended or
	// was refused, waits.
	retryAfter = 15 * time.Second
)

// ErrSessionEnded is a session that was closed, expired or failed.
var ErrSessionEnded = errors.New("the session has ended")

// WatchOptions says what Watch syncs and whom it tells.
type WatchOptions struct {
	// Options are each sync's; DryRun is refused.
	Options
	// Poll is how often the local directory is checked for changes; zero is
	// 2 seconds. A large tree is checked less often.
	Poll time.Duration
	// OnSync hears each sync that changed something or stopped on conflicts
	// or held deletes. A stopped one is tried again at the next change.
	OnSync func(Result)
	// OnError hears each sync that failed; it is tried again after 15
	// seconds unless the session has ended.
	OnError func(error)
}

// Watch syncs localDir as Sync does, then again whenever either side
// changes. It returns nil once ctx ends, the first sync's error, or an error
// that is ErrSessionEnded when the session has ended.
//
// Local changes are found by rescanning, which reads only files whose stat
// changed. Watching the sandbox is not session activity: the session still
// freezes and pauses on its idle timers, and a local change resumes it.
func (c *Client) Watch(ctx context.Context, sandboxID, localDir string, o WatchOptions) error {
	if o.DryRun {
		return errors.New("a watch cannot be a dry run")
	}
	rel, err := workspaceRel(o.To)
	if err != nil {
		return err
	}
	local, err := filepath.Abs(localDir)
	if err != nil {
		return err
	}
	stateDir, err := stateDirOr(o.StateDir)
	if err != nil {
		return err
	}
	if o.Poll <= 0 {
		o.Poll = 2 * time.Second
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := &watcher{c: c, id: sandboxID, local: local, rel: rel, o: o, state: &syncState{hashes: openHashes(stateDir, local)},
		changed: make(chan struct{}, 1), reopen: make(chan struct{}, 1)}
	first, err := c.sync(ctx, sandboxID, local, o.Options, w.state)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	w.report(first)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.watchRemote(ctx)
	}()
	defer wg.Wait()
	defer cancel()
	return w.follow(ctx)
}

// syncState is what a watch keeps between its syncs.
type syncState struct {
	hashes *wsync.FileCache
	// tree is the local tree as the last sync left it: what it read, with
	// what it wrote. An edit saved meanwhile is not in it.
	tree wsync.Index
	// matcher is the last scan's, with the nested .gitignore patterns; the
	// goroutine that watches the sandbox reads it.
	matcher atomic.Pointer[wsync.Matcher]
}

// pulled records the changes a plan's pull made here.
func (s *syncState) pulled(plan wsync.SyncPlan, remote wsync.Index) {
	if s == nil {
		return
	}
	for _, op := range plan.Pull {
		if op.Kind == wsync.OpDelete {
			delete(s.tree, op.Path)
		} else {
			s.tree[op.Path] = op.Entry
		}
	}
	for _, p := range plan.KeepBoth {
		s.tree[wsync.ConflictCopy(p)] = remote[p]
	}
}

// dirs records the empty directories a sync made and removed here, named as
// wsync.ScanResult.Tree names them.
func (s *syncState) dirs(plan wsync.DirPlan) {
	if s == nil {
		return
	}
	for _, p := range plan.PullRemove {
		delete(s.tree, p+"/")
	}
	for _, p := range plan.PullMake {
		s.tree[p+"/"] = wsync.Entry{Path: p + "/", Type: wsync.TypeDir}
	}
}

// wrote records merged files written here.
func (s *syncState) wrote(entries wsync.Index) {
	if s == nil {
		return
	}
	for p, e := range entries {
		s.tree[p] = e
	}
}

type watcher struct {
	c              *Client
	id, local, rel string
	o              WatchOptions
	state          *syncState
	// changed says the sandbox may have changed; reopen that its watch need
	// not wait to open again.
	changed, reopen chan struct{}
}

func (w *watcher) report(r Result) {
	if w.o.OnSync != nil && len(r.Planned)+len(r.Conflicts)+len(r.HeldDeletes) > 0 {
		w.o.OnSync(r)
	}
}

func (w *watcher) follow(ctx context.Context) error {
	var scanFor time.Duration
	for {
		remote := false
		select {
		case <-ctx.Done():
			return nil
		case <-w.changed:
			remote = true
		case <-time.After(max(w.o.Poll, 5*scanFor)):
			started := time.Now()
			changed := w.localChanged(ctx)
			scanFor = time.Since(started)
			if !changed {
				continue
			}
		}
		for {
			if !sleep(ctx, settleFor) {
				return nil
			}
			select {
			case <-w.changed: // this sync sees it
			default:
			}
			res, err := w.c.sync(ctx, w.id, w.local, w.o.Options, w.state)
			if ctx.Err() != nil {
				return nil
			}
			if err == nil {
				if !remote {
					// The sync may have resumed the session. One the watch's
					// own opening asked for does not reopen it: a watch that
					// keeps ending would spin.
					signal(w.reopen)
				}
				w.report(res)
				break
			}
			if w.o.OnError != nil {
				w.o.OnError(err)
			}
			if w.ended(ctx) {
				return errors.Join(ErrSessionEnded, err)
			}
			remote = true
			if !sleep(ctx, retryAfter) {
				return nil
			}
		}
	}
}

// localChanged reports whether the local tree differs from what the last
// sync left; one that cannot be read does, so the sync reports it.
func (w *watcher) localChanged(ctx context.Context) bool {
	root, err := os.OpenRoot(w.local)
	if err != nil {
		return true
	}
	defer func() { _ = root.Close() }()
	lines, err := wsync.RootIgnore(root, ".")
	if err != nil {
		return true
	}
	matcher, err := wsync.NewMatcher(lines)
	if err != nil {
		return true
	}
	w.state.hashes.Begin()
	now, err := wsync.Scan(ctx, root, ".", wsync.ScanOptions{Matcher: matcher, ReadIgnoreFiles: true, Cache: w.state.hashes, Dirs: true,
		Limits: wsync.ScanLimits{MaxEntries: MaxEntries}})
	return err != nil || !maps.EqualFunc(now.Tree(), w.state.tree, func(a, b wsync.Entry) bool { return a.Version() == b.Version() })
}

func (w *watcher) view(ctx context.Context) (sessionView, error) {
	var v sessionView
	res, err := w.c.send(ctx, http.MethodGet, "/v1/sandboxes/"+url.PathEscape(w.id), nil, w.c.APIKey, "", "application/json", nil)
	if err != nil {
		return v, err
	}
	defer func() { _ = res.Body.Close() }()
	return v, json.NewDecoder(res.Body).Decode(&v)
}

func (w *watcher) ended(ctx context.Context) bool {
	v, err := w.view(ctx)
	if err != nil {
		var apiErr *APIError
		return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
	}
	return !liveStates[v.State] || v.CloseRequested != ""
}

// watchRemote keeps a passive watch on the sandbox directory open while the
// session runs.
func (w *watcher) watchRemote(ctx context.Context) {
	for ctx.Err() == nil {
		if v, err := w.view(ctx); err == nil && v.Token != "" && (v.State == "ready" || v.State == "frozen") {
			err = w.listen(ctx, v.Token)
			var apiErr *APIError
			if errors.As(err, &apiErr) && apiErr.Code == codeUnsupported {
				// A node or image that has no passive watch: the sandbox's
				// changes come with each local one's sync.
				return
			}
		}
		select {
		case <-ctx.Done():
		case <-w.reopen:
		case <-time.After(retryAfter):
		}
	}
}

// listen reads one files:watch stream to its end.
func (w *watcher) listen(ctx context.Context, token string) error {
	streaming := *w.c.httpClient()
	streaming.Timeout = 0 // the stream lasts as long as the watch
	c := *w.c
	c.HTTPClient = &streaming
	q := url.Values{"path": {w.rel}, "recursive": {"true"}, "passive": {"true"}, "timeout_ms": {"0"}}
	res, err := c.send(ctx, http.MethodGet, "/v1/sandboxes/"+url.PathEscape(w.id)+"/files:watch", q, token, "", "text/event-stream", nil)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	event := ""
	for sc.Scan() {
		line := sc.Text()
		if name, ok := strings.CutPrefix(line, "event:"); ok {
			event = strings.TrimSpace(name)
			continue
		}
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		switch event {
		case "end", "error":
			return nil
		case "change":
			var ev struct {
				Name  string `json:"name"`
				IsDir bool   `json:"is_dir"`
			}
			if json.Unmarshal([]byte(data), &ev) == nil {
				if p := path.Clean(ev.Name); p != "." && w.state.matcher.Load().Ignored(p, ev.IsDir) {
					continue
				}
			}
			signal(w.changed)
		default:
			// ready: nothing heard the sandbox before; dropped: any path may
			// have changed.
			signal(w.changed)
		}
	}
	return sc.Err()
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// sleep waits for d; it reports false when ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
