package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Automatic issue capture (ADR-20261223211542).
//
// guest-init preloads a small hook into the app's Node and Python processes.
// A hook writes one JSON issue event per unhandled framework error into a
// spool directory; guest-init sends each file to the host over the tracing
// vsock port and deletes it. The app's processes therefore hold no
// credential, open no socket and keep no timer for this, and an event
// written by a process that is about to die is still delivered.
//
// The spool belongs to the app as much as to the platform: anything in it is
// untrusted. guest-init reads only small regular files, never follows a
// link, and forwards the bytes unparsed.
const (
	issueCaptureAssetDir = "/run/guest-init/issues"
	issueCaptureSpoolDir = "/run/guest-init/issue-spool"

	// Error reporters, the Gregale SDKs included, treat frames under these
	// directory names as library code. A hook frame in a customer's stack
	// must not look like their own code or change how an error groups.
	issueCaptureNodeHook  = "node_modules/gregale/node-issues.cjs"
	issueCapturePythonDir = "site-packages"

	issueCaptureEnv      = "GREGALE_ISSUE_CAPTURE"
	issueCaptureSpoolEnv = "GREGALE_ISSUE_SPOOL"
)

//go:embed issuecapture/node-issues.cjs issuecapture/python/sitecustomize.py
var issueCaptureAssets embed.FS

// issueCaptureEnabled is set once the assets and the spool are in place.
// Pointing NODE_OPTIONS at a missing --require file would stop every Node
// process from starting.
var issueCaptureEnabled atomic.Bool

// StampIssueCaptureEnv preloads the hooks. An app that sets
// GREGALE_ISSUE_CAPTURE itself keeps its value and gets no preload.
func StampIssueCaptureEnv(env []string, m api.AppManifest) []string {
	if !issueCaptureEnabled.Load() || m.IssueCapture != api.IssueCaptureAuto {
		return env
	}
	return stampIssueCaptureEnv(env, issueCaptureAssetDir, issueCaptureSpoolDir)
}

func stampIssueCaptureEnv(env []string, assetDir, spoolDir string) []string {
	if hasEnvKey(env, issueCaptureEnv) {
		return env
	}
	pythonPath := filepath.Join(assetDir, issueCapturePythonDir)
	if current := envValue(env, "PYTHONPATH"); current != "" {
		pythonPath += string(os.PathListSeparator) + current
	}
	env = setEnvValue(env, "NODE_OPTIONS",
		strings.TrimSpace(envValue(env, "NODE_OPTIONS")+" --require="+filepath.Join(assetDir, issueCaptureNodeHook)))
	env = setEnvValue(env, "PYTHONPATH", pythonPath)
	env = setEnvValue(env, issueCaptureEnv, "1")
	return setEnvValue(env, issueCaptureSpoolEnv, spoolDir)
}

// writeIssueCaptureAssets materializes the hooks, read-only for the app.
func writeIssueCaptureAssets(dir string) error {
	for name, source := range map[string]string{
		issueCaptureNodeHook:                        "issuecapture/node-issues.cjs",
		issueCapturePythonDir + "/sitecustomize.py": "issuecapture/python/sitecustomize.py",
	} {
		body, err := issueCaptureAssets.ReadFile(source)
		if err != nil {
			return fmt.Errorf("read embedded %s: %w", source, err)
		}
		target := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("mkdir %s: %w", filepath.Dir(target), err)
		}
		if err := os.WriteFile(target, body, 0o444); err != nil {
			return fmt.Errorf("write %s: %w", target, err)
		}
	}
	return nil
}

// issueSpool delivers and deletes the events in dir.
type issueSpool struct {
	dir  string
	send func(context.Context, []byte) (byte, error)
	log  *slog.Logger
	stop context.CancelFunc // ends run, and the send it is waiting for

	mu       sync.Mutex // one pass at a time
	attempts map[string]int
}

func newIssueSpool(dir string, send func(context.Context, []byte) (byte, error), log *slog.Logger) *issueSpool {
	return &issueSpool{dir: dir, send: send, log: log, attempts: map[string]int{}}
}

// run delivers events as wake reports new files, and retries what the host
// could not take yet with a growing pause. New files wait out that pause too:
// an app failing in a loop must not use up its events' attempts at once. It
// holds no timer while the spool is empty, so an idle app stays idle.
func (s *issueSpool) run(ctx context.Context, wake <-chan struct{}) {
	pause := api.IssueSpoolRetryFirst
	for {
		next := wake
		var retry <-chan time.Time
		if s.drain(ctx) > 0 {
			next, retry = nil, time.After(pause)
			pause = min(2*pause, api.IssueSpoolRetryMax)
		} else {
			pause = api.IssueSpoolRetryFirst
		}
		select {
		case <-ctx.Done():
			return
		case <-next:
		case <-retry:
		}
	}
}

// flush ends run and makes one last pass within budget. run may be inside a
// slow send, so it is stopped first and the budget starts once it let go.
func (s *issueSpool) flush(budget time.Duration) {
	if s.stop != nil {
		s.stop()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	s.drainLocked(ctx)
}

// drain sends events, oldest first, until the host cannot take one, and
// returns how many are left to retry. Stopping there keeps a pass to one
// transport timeout when the host is down, so it never holds up poweroff.
func (s *issueSpool) drain(ctx context.Context) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.drainLocked(ctx)
}

func (s *issueSpool) drainLocked(ctx context.Context) int {
	names, err := s.pending()
	if err != nil {
		s.log.Warn("issue spool unreadable", "err", err)
		return 0
	}
	for i, name := range names {
		left := len(names) - i
		if ctx.Err() != nil {
			return left
		}
		done, err := s.deliver(ctx, name)
		if done {
			continue
		}
		if ctx.Err() != nil {
			return left // cut short here, not refused by the host
		}
		s.attempts[name]++
		if s.attempts[name] >= api.IssueSpoolAttempts {
			s.discard(name, "undeliverable", err)
			left--
		}
		return left
	}
	return 0
}

// pending lists finished events by age, and removes what a process that died
// while writing left behind.
func (s *issueSpool) pending() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var names []string
	at := make(map[string]time.Time, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue // already gone
		}
		switch filepath.Ext(entry.Name()) {
		case ".json":
			names = append(names, entry.Name())
			at[entry.Name()] = info.ModTime()
		case ".tmp":
			if time.Since(info.ModTime()) > time.Minute {
				_ = os.Remove(filepath.Join(s.dir, entry.Name()))
			}
		}
	}
	sort.SliceStable(names, func(i, j int) bool { return at[names[i]].Before(at[names[j]]) })
	return names, nil
}

// deliver sends one event. done means the host answered for good and the
// file is gone; otherwise it is worth another try.
func (s *issueSpool) deliver(ctx context.Context, name string) (done bool, err error) {
	body, err := readSpooledIssue(filepath.Join(s.dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		s.discard(name, "unreadable", err)
		return true, nil
	}
	ack, err := s.send(ctx, encodeTraceFrame(api.TraceCodecJSON|api.TraceCodecIssuesSignal, body))
	switch {
	case err != nil:
		return false, err
	case ack == api.TraceAckAccepted:
		s.discard(name, "", nil)
		return true, nil
	case ack == api.TraceAckRejected:
		s.discard(name, "refused", nil)
		return true, nil
	}
	return false, nil // rate limited, or apid unavailable
}

func (s *issueSpool) discard(name, reason string, cause error) {
	delete(s.attempts, name)
	if reason != "" {
		s.log.Warn("captured issue event dropped", "reason", reason, "err", cause)
	}
	_ = os.Remove(filepath.Join(s.dir, name))
}

// readSpooledIssue reads one event the app wrote: a regular file within the
// event limit. O_NOFOLLOW and O_NONBLOCK keep a planted link or FIFO from
// redirecting or hanging guest-init, which runs as root.
func readSpooledIssue(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	body, err := io.ReadAll(io.LimitReader(f, api.IssueEventMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) == 0 || len(body) > api.IssueEventMaxBytes {
		return nil, fmt.Errorf("event is %d bytes, outside 1..%d", len(body), api.IssueEventMaxBytes)
	}
	return body, nil
}
