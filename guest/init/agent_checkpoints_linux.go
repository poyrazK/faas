//go:build linux

package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sys/unix"
)

// agentCheckpointSpool holds archives until they are sent. It is on the
// run's disk, not in memory, and closed to the harness.
const agentCheckpointSpool = "/.gregale-checkpoints"

// agentCheckpoints takes a run's checkpoints (ADR-20261224211500): one
// before the harness starts, then what changed before each model call.
type agentCheckpoints struct {
	log   *slog.Logger
	asked agentrunproto.Checkpoints
	keep  agentrunproto.KeepWorkspace
	dirs  agentrunproto.WorkspaceDirs
	send  func(context.Context, agentrunproto.Checkpoint, io.Reader) error
	spool string
	// freeze stops the harness until thaw is called.
	freeze func(deadline time.Time) (thaw func(), err error)
	// session follows a harness that writes its session late; nil: it does
	// not.
	session *sessionResults

	mu    sync.Mutex
	state *agentrunproto.WorkspaceState
	// fromCheckout: the first checkpoint holds only what changed since the
	// checkout.
	fromCheckout bool
	step         int      // model calls so far
	main         []string // names the main conversation, once a model was called
	taken        int
	used         int64
	stopped      string // why no further checkpoint is taken

	ready  chan spooledCheckpoint
	unsent string // why some taken were not sent; read once sent is closed
	sent   chan struct{}
	stop   context.CancelFunc
}

type spooledCheckpoint struct {
	agentrunproto.Checkpoint
	file *os.File
}

// startAgentCheckpoints takes the first checkpoint, which the harness must
// not have started for: with checkout, only what changed since that state. A
// failure costs the run its checkpoints only.
func startAgentCheckpoints(ctx context.Context, log *slog.Logger, req agentrunproto.Request, dirs agentrunproto.WorkspaceDirs, checkout *agentrunproto.WorkspaceState, spool string,
	freeze func(time.Time) (func(), error)) *agentCheckpoints {
	ctx, stop := context.WithCancel(ctx)
	c := &agentCheckpoints{log: log, asked: *req.Checkpoints, keep: *req.KeepWorkspace, dirs: dirs, send: req.SendCheckpoint, spool: spool, freeze: freeze, state: checkout, fromCheckout: checkout != nil,
		ready: make(chan spooledCheckpoint, req.Checkpoints.MaxSteps+1), sent: make(chan struct{}), stop: stop}
	if key := req.Checkpoints.SessionResultKey; key != "" {
		c.session = newSessionResults(key, dirs.Home, req.KeepWorkspace.HomePaths)
	}
	go c.sendAll(ctx)
	if err := os.Mkdir(spool, 0o700); err != nil {
		c.halt(0, err)
		return c
	}
	// The checkout was written just now. Files that new count as changed at
	// the next scan too, which would store the whole tree a second time.
	time.Sleep(agentrunproto.FreshWindow)
	if err := c.archive(0, time.Now().Add(api.AgentRunWorkspaceSaveSec*time.Second)); err != nil {
		c.halt(0, err)
	}
	return c
}

// beforeModelCall takes the checkpoint of a model call that is about to
// leave. Only a call of the main conversation gets one: a subagent's is made
// in the middle of the main one's step, and a resumed harness goes on with
// the main one. What a subagent changed is in the next checkpoint. A call
// whose results the harness does not write in time gets none either.
func (c *agentCheckpoints) beforeModelCall(r *http.Request) {
	main := c.inMainConversation(r)
	var results []string
	if main && c.session != nil { // before the lock: the body may never end
		results = c.session.carried(r)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.step++
	step := c.step
	begun := time.Now()
	defer func() { // the timeline names the step and works out when it was
		r.Header.Set(api.AgentRunStepHeader, fmt.Sprintf("%d;%d", step, time.Since(begun).Milliseconds()))
	}()
	if !main || c.stopped != "" {
		return
	}
	if c.session != nil {
		c.session.expect(results)
		if !c.session.wait(api.AgentRunCheckpointSessionMaxMillis * time.Millisecond) {
			c.log.Warn("agent run: no checkpoint: the harness has not written its session", "step", step)
			return
		}
	}
	if err := c.take(step, time.Since(begun)); err != nil {
		c.halt(step, err)
	}
}

// inMainConversation reports whether r belongs to the conversation of the
// run's first model call.
func (c *agentCheckpoints) inMainConversation(r *http.Request) bool {
	names := make([]string, 0, len(c.asked.ConversationHeaders))
	for _, h := range c.asked.ConversationHeaders {
		names = append(names, r.Header.Get(h))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.main == nil {
		c.main = names
	}
	return slices.Equal(c.main, names)
}

var errCheckpointsMaxSteps = errors.New("the run has as many checkpoints as it may keep")

func (c *agentCheckpoints) take(step int, waited time.Duration) error {
	if c.taken > c.asked.MaxSteps { // the first is not a step
		return errCheckpointsMaxSteps
	}
	begun := time.Now()
	deadline := begun.Add(api.AgentRunCheckpointFreezeMaxMillis * time.Millisecond)
	thaw, err := c.freeze(deadline)
	if err != nil {
		return err
	}
	frozen := time.Now()
	err = c.archive(step, deadline)
	thaw()
	c.log.Info("agent run: checkpoint", "step", step, "session_wait_us", waited.Microseconds(), "freeze_us", frozen.Sub(begun).Microseconds(), "copy_us", time.Since(frozen).Microseconds(),
		"bytes_so_far", c.used, "err", err)
	return err
}

// archive spools the changes since the last checkpoint and queues them.
func (c *agentCheckpoints) archive(step int, deadline time.Time) error {
	//nolint:forbidigo // guest-init's own spool on the run's disk.
	f, err := os.CreateTemp(c.spool, "step-")
	if err != nil {
		return err
	}
	hash := sha256.New()
	out := &checkpointWriter{w: io.MultiWriter(f, hash), left: c.asked.MaxBytes - c.used}
	state, err := agentrunproto.WriteWorkspaceChanges(out, c.dirs, c.keep, agentWorkspaceSkip, c.state, deadline)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		dropSpooled(f)
		return err
	}
	c.state = state
	c.taken++
	c.used += out.n
	c.ready <- spooledCheckpoint{file: f, Checkpoint: agentrunproto.Checkpoint{Step: step, SHA256: hex.EncodeToString(hash.Sum(nil)),
		Bytes: out.n, Session: state.Session(), FromCheckout: step == 0 && c.fromCheckout}} // never blocks: the buffer holds every checkpoint
	return nil
}

func (c *agentCheckpoints) halt(step int, err error) {
	switch {
	case errors.Is(err, errCheckpointsMaxSteps):
		c.stopped = agentrunproto.CheckpointsMaxSteps
	case errors.Is(err, agentrunproto.ErrWorkspaceTooLarge):
		c.stopped = agentrunproto.CheckpointsTooLarge
	case errors.Is(err, agentrunproto.ErrWorkspaceTimeout):
		c.stopped = agentrunproto.CheckpointsTimeout
	default:
		c.stopped = agentrunproto.CheckpointsFailed
	}
	c.log.Warn("agent run: no further checkpoints", "step", step, "reason", c.stopped, "err", err)
}

func (c *agentCheckpoints) sendAll(ctx context.Context) {
	defer close(c.sent)
	for cp := range c.ready {
		if c.unsent == "" { // the next one would follow a cut archive
			err := ctx.Err()
			if err == nil {
				err = c.send(ctx, cp.Checkpoint, cp.file)
			}
			if err != nil {
				c.unsent = agentrunproto.CheckpointsFailed
				if ctx.Err() != nil {
					c.unsent = agentrunproto.CheckpointsTimeout
				}
				c.log.Warn("agent run: send checkpoint", "step", cp.Step, "reason", c.unsent, "err", err)
			}
		}
		dropSpooled(cp.file)
	}
}

func dropSpooled(f *os.File) {
	_ = f.Close()
	_ = os.Remove(f.Name())
}

// finish waits, for up to wait, until every checkpoint is sent, and returns
// why the run has none after the last one sent. The harness must have exited.
func (c *agentCheckpoints) finish(wait time.Duration) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	reason := c.stopped
	c.stopped = agentrunproto.CheckpointsFailed // a call still open takes none
	close(c.ready)
	timer := time.AfterFunc(wait, c.stop)
	defer timer.Stop()
	<-c.sent
	c.stop()
	return cmp.Or(c.unsent, reason)
}

// checkpointWriter fails once more than left bytes were written.
type checkpointWriter struct {
	w       io.Writer
	n, left int64
}

func (c *checkpointWriter) Write(p []byte) (int, error) {
	if c.left -= int64(len(p)); c.left < 0 {
		return 0, agentrunproto.ErrWorkspaceTooLarge
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// agentHarnessCgroup makes the cgroup the harness runs in, so all it starts
// can be frozen together.
func agentHarnessCgroup() (string, error) {
	if err := ensureCgroup2(cgroupRoot); err != nil {
		return "", err
	}
	dir := filepath.Join(cgroupRoot, "agent-harness")
	//nolint:forbidigo // the guest's own cgroup2 mount
	if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("create harness cgroup: %w", err)
	}
	return dir, nil
}

// cgroupFreezer freezes the cgroup at dir.
func cgroupFreezer(dir string) func(time.Time) (func(), error) {
	return func(deadline time.Time) (func(), error) {
		set := func(state string) error {
			//nolint:forbidigo // the guest's own cgroup2 mount
			return os.WriteFile(filepath.Join(dir, "cgroup.freeze"), []byte(state), 0o644)
		}
		thaw := func() {
			if err := set("0"); err != nil {
				slog.Error("agent run: thaw the harness", "err", err)
			}
		}
		if err := set("1"); err != nil {
			return nil, fmt.Errorf("freeze the harness: %w", err)
		}
		for {
			//nolint:forbidigo // the guest's own cgroup2 mount
			events, err := os.ReadFile(filepath.Join(dir, "cgroup.events"))
			if err == nil && bytes.Contains(events, []byte("frozen 1")) {
				return thaw, nil
			}
			if err == nil && !time.Now().Before(deadline) {
				err = agentrunproto.ErrWorkspaceTimeout
			}
			if err != nil {
				thaw()
				return nil, fmt.Errorf("freeze the harness: %w", err)
			}
			_ = unix.Nanosleep(&unix.Timespec{Nsec: 200_000}, nil)
		}
	}
}
