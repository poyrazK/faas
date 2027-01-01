package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxCommands is a session's background commands. Each keeps the most
// recent max_output_bytes of each stream; output read past them is reported
// as skipped. Finished commands are forgotten, oldest first, when the session
// needs room for a new one.
type sandboxCommands struct {
	mu             sync.Mutex
	runner         sandboxRunner
	max            int
	now            func() time.Time
	byID           map[string]*backgroundCommand
	services       map[string]*namedService
	stack          *sandboxStack
	events         *sandboxEventLog
	healthSlots    chan struct{}
	restartsClosed bool
	order          []string
	// retired keeps keyed commands' digests and final status after their
	// handles are evicted, so a late retry still replays (oldest first).
	retired   []retiredCommand
	waits     atomic.Int32
	editWaits atomic.Int32
	samples   atomic.Int32
}

type backgroundCommand struct {
	// Keep the two digests only for the lifetime of this command. Never
	// retain a second copy of the environment for retry comparisons.
	key         string
	requestHash [sha256.Size]byte
	handle      string
	argv        []string
	limits      *api.SandboxCommandLimits
	tty         bool
	started     time.Time
	proc        sandboxProcess
	stdout      *outputRing
	stderr      *outputRing
	exited      chan struct{} // exit is final, even while output is still draining
	done        chan struct{}
	exit        sandboxExit
	timedOut    bool
	// reseedOnFork: the command gets SIGUSR2 in each fork of the session.
	reseedOnFork bool
	// awake is set for a keep_awake command (sandbox_awake.go).
	awake *commandAwake

	// inTurn admits one exec_input at a time; a call waits for its turn no
	// longer than one write may take. linePending is guarded by it.
	inTurn chan struct{}
	// inputEnded is set when the command exits or its pipe is closed. The
	// exit never waits for an input write: closing the pipe ends it.
	inputEnded atomic.Bool
	// linePending: the terminal holds a partial line, so a ^D would only
	// hand it over rather than end the input.
	linePending bool
}

// retiredCommand is what a keyed command leaves when its handle is evicted:
// the two digests and a finished stub of the command, never its argv, env,
// output or process: its PID may since belong to another process group. The handle stays readable, so a replayed start's handle answers
// wait, output and stats with the final status and no output.
type retiredCommand struct {
	key         string
	requestHash [sha256.Size]byte
	cmd         *backgroundCommand
}

// sandboxRetiredKeys bounds the evicted keys a session remembers, a few
// hundred bytes each.
const sandboxRetiredKeys = 256

// sandboxInputWriteTimeout bounds one exec_input write, so a command that
// stops reading its input cannot hold an operation open. Tests shorten it.
var sandboxInputWriteTimeout = 5 * time.Second

func newSandboxCommands(runner sandboxRunner, max int, now func() time.Time) *sandboxCommands {
	return &sandboxCommands{runner: runner, max: max, now: now, byID: map[string]*backgroundCommand{}, services: map[string]*namedService{}, healthSlots: make(chan struct{}, 2), events: &sandboxEventLog{}}
}

// start runs a command in the background and returns its handle at once.
// It is stopped like a foreground command when its timeout passes.
func (c *sandboxCommands) start(spec sandboxCommandSpec, req sandboxproto.Request) (any, error) {
	var fingerprint [sha256.Size]byte
	if req.CommandKey != "" {
		// The gateway has resolved command lines and plan defaults. JSON
		// sorts env keys. Ambient session state is not part of a retry.
		data, err := json.Marshal(req)
		if err != nil {
			return nil, sandboxError(sandboxproto.CodeInvalidRequest, "invalid command request")
		}
		fingerprint = sha256.Sum256(data)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Compare and start under the same lock. Searching the bounded command
	// table before capacity checks also covers a full table and finished jobs.
	if req.CommandKey != "" {
		for _, previous := range c.byID {
			if previous.key != req.CommandKey {
				continue
			}
			if previous.requestHash != fingerprint {
				return nil, sandboxError(sandboxproto.CodeCommandConflict, "idempotency_key already used for a different background command")
			}
			info := previous.info()
			return api.SandboxCommandStartResult{Handle: info.Handle, Replayed: true, Running: info.Running, ExitCode: info.ExitCode, Signal: info.Signal}, nil
		}
		for _, previous := range c.retired {
			if previous.key != req.CommandKey {
				continue
			}
			if previous.requestHash != fingerprint {
				return nil, sandboxError(sandboxproto.CodeCommandConflict, "idempotency_key already used for a different background command")
			}
			info := previous.cmd.info()
			return api.SandboxCommandStartResult{Handle: info.Handle, Replayed: true, Running: info.Running, ExitCode: info.ExitCode, Signal: info.Signal}, nil
		}
	}
	cmd, err := c.launchLocked(spec, req, fingerprint)
	if err != nil {
		return nil, err
	}
	if req.CommandKey != "" {
		return api.SandboxCommandStartResult{Handle: cmd.handle, Running: true}, nil
	}
	return sandboxproto.ExecResult{Handle: cmd.handle}, nil
}

// launchLocked gives ordinary commands and named services one admission
// limit and one retention policy for logs, input and statistics.
func (c *sandboxCommands) launchLocked(spec sandboxCommandSpec, req sandboxproto.Request, fingerprint [sha256.Size]byte) (*backgroundCommand, error) {
	evict := -1
	if len(c.order) >= c.max {
		evict = c.oldestFinishedLocked()
		if evict < 0 {
			return nil, sandboxError(sandboxproto.CodeLimit, "the session keeps at most %d background commands; kill one first", c.max)
		}
	}
	started := c.now()
	proc, err := c.runner.start(spec)
	if err != nil {
		return nil, sandboxCommandStartError(err)
	}
	if evict >= 0 {
		// Keep just the final status in the service directory. Never pin
		// a former command's output rings for the life of the session.
		for _, svc := range c.services {
			if svc.view.Handle == c.order[evict] {
				svc.snapshotLocked(c)
			}
		}
		c.retireLocked(c.byID[c.order[evict]])
		delete(c.byID, c.order[evict])
		c.order = append(c.order[:evict], c.order[evict+1:]...)
	}
	cmd := &backgroundCommand{handle: newCommandHandle(), argv: append([]string(nil), spec.argv...), tty: spec.tty, started: started, proc: proc,
		key: req.CommandKey, requestHash: fingerprint, limits: spec.limits,
		stdout: newOutputRing(req.MaxOutputBytes), stderr: newOutputRing(req.MaxOutputBytes),
		exited: make(chan struct{}), done: make(chan struct{}),
		inTurn: make(chan struct{}, 1), reseedOnFork: req.ReseedOnFork, awake: newCommandAwake(req, started)}
	c.byID[cmd.handle] = cmd
	c.order = append(c.order, cmd.handle)
	c.emitLocked(api.SandboxEvent{Type: api.EventCommandStarted, Handle: cmd.handle, Service: req.ServiceName})
	go cmd.run(time.Duration(req.TimeoutMillis)*time.Millisecond, c, req.ServiceName)
	return cmd, nil
}

// retireLocked remembers an evicted keyed command's replay answer. It runs
// only for finished commands.
func (c *sandboxCommands) retireLocked(cmd *backgroundCommand) {
	if cmd.key == "" {
		return
	}
	stub := &backgroundCommand{key: cmd.key, requestHash: cmd.requestHash, handle: cmd.handle, limits: cmd.limits, tty: cmd.tty,
		started: cmd.started, stdout: cmd.stdout.emptied(), stderr: cmd.stderr.emptied(),
		exited: cmd.exited, done: cmd.done, exit: cmd.exit, timedOut: cmd.timedOut, inTurn: make(chan struct{}, 1)}
	stub.inputEnded.Store(true)
	c.retired = append(c.retired, retiredCommand{key: cmd.key, requestHash: cmd.requestHash, cmd: stub})
	if n := len(c.retired) - sandboxRetiredKeys; n > 0 {
		c.retired = append(c.retired[:0], c.retired[n:]...)
	}
}

// Leave the original handle and its key intact if the next start fails.
func (c *sandboxCommands) oldestFinishedLocked() int {
	for i, handle := range c.order {
		select {
		case <-c.byID[handle].done:
			return i
		default:
		}
	}
	return -1
}

func (b *backgroundCommand) run(timeout time.Duration, c *sandboxCommands, service string) {
	var pumps sync.WaitGroup
	for _, s := range []struct {
		r    interface{ Read([]byte) (int, error) }
		ring *outputRing
	}{{b.proc.stdout(), b.stdout}, {b.proc.stderr(), b.stderr}} {
		if s.r == nil || s.ring == nil {
			continue
		}
		pumps.Add(1)
		go func() {
			defer pumps.Done()
			buf := make([]byte, 32<<10)
			for {
				n, err := s.r.Read(buf)
				if n > 0 {
					_, _ = s.ring.Write(buf[:n])
					b.awake.touch(c.now())
				}
				if err != nil {
					return
				}
			}
		}()
	}
	exited := make(chan sandboxExit, 1)
	go func() { exited <- b.proc.wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case b.exit = <-exited:
	case <-timer.C:
		b.timedOut = true
		_ = b.proc.signal(syscall.SIGTERM)
		select {
		case b.exit = <-exited:
		case <-time.After(sandboxproto.StopGrace):
			_ = b.proc.signal(syscall.SIGKILL)
			b.exit = <-exited
		}
	}
	if b.exit.usage != nil {
		b.exit.usage.WallTimeMillis = max(0, c.now().Sub(b.started).Milliseconds())
	}
	c.mu.Lock()
	c.commandExitLocked(b, service)
	close(b.exited)
	c.mu.Unlock()
	// A terminal's input is its output too: closeOutput closes it once the
	// output is drained.
	b.inputEnded.Store(true)
	if !b.tty {
		_ = b.proc.stdin().Close()
	}
	drained := make(chan struct{})
	go func() { pumps.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-time.After(sandboxDrainAfterExit):
	}
	b.proc.closeOutput()
	close(b.done)
}

func (b *backgroundCommand) info() sandboxproto.Command {
	out := sandboxproto.Command{Handle: b.handle, Argv: b.argv, Running: true, TTY: b.tty, KeepAwake: b.awake.on(), StartedAtUnix: b.started.UnixMilli()}
	select {
	case <-b.done:
		code := b.exit.code
		out.Running, out.ExitCode, out.Signal = false, &code, b.exit.signal
		out.TimedOut, out.Usage = b.timedOut, b.exit.usage
		out.SandboxCommandTermination = b.exit.report(b.timedOut)
	default:
	}
	return out
}

// Ordinary reads retain the output/list completion boundary. A live read
// can use final accounting as soon as the reaper publishes it, even while
// a descendant still holds the output pipe open.
func (c *sandboxCommands) stats(ctx context.Context, req sandboxproto.Request) (any, error) {
	cmd, err := c.find(req.Handle)
	if err != nil {
		return nil, err
	}
	completed := cmd.done
	if req.Live {
		completed = cmd.exited
	}
	select {
	case <-completed:
		return cmd.finalStats()
	default:
	}
	out := api.SandboxCommandStats{Handle: cmd.handle, Running: true, Limits: cmd.limits}
	if !req.Live {
		return out, nil
	}
	const maxSamples = 2
	if c.samples.Add(1) > maxSamples {
		c.samples.Add(-1)
		return nil, sandboxError(sandboxproto.CodeLimit, "the session already has %d command samples in progress", maxSamples)
	}
	defer c.samples.Add(-1)
	live, err := cmd.proc.liveStats(ctx)
	// A pidfd may report exit just before the reaper delivers the receipt.
	if errors.Is(err, os.ErrProcessDone) {
		select {
		case <-cmd.exited:
			return cmd.finalStats()
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	select {
	case <-cmd.exited:
		return cmd.finalStats()
	default:
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || live == nil {
		return nil, sandboxError(sandboxproto.CodeUnsupported, "live process accounting is unavailable for this command")
	}
	live.ElapsedMillis = max(0, c.now().Sub(cmd.started).Milliseconds())
	out.Live = live
	return out, nil
}

// Only read exit and timedOut after exited or done closes.
func (b *backgroundCommand) finalStats() (api.SandboxCommandStats, error) {
	if b.exit.usage == nil {
		return api.SandboxCommandStats{}, sandboxError(sandboxproto.CodeUnsupported, "process accounting is unavailable for this command")
	}
	code := b.exit.code
	return api.SandboxCommandStats{Handle: b.handle, ExitCode: &code, Signal: b.exit.signal, TimedOut: b.timedOut,
		Limits: b.limits, SandboxCommandUsage: b.exit.usage, SandboxCommandTermination: b.exit.report(b.timedOut)}, nil
}

func (c *sandboxCommands) find(handle string) (*backgroundCommand, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cmd, ok := c.byID[handle]
	if !ok {
		for _, retired := range c.retired {
			if retired.cmd.handle == handle {
				return retired.cmd, nil
			}
		}
		return nil, sandboxError(sandboxproto.CodeNotFound, "no background command %s", handle)
	}
	return cmd, nil
}

// signalFork sends SIGUSR2 to the running commands that asked for it at
// exec, in a session just restored as a fork (ADR-20261122132055 §3), and
// counts them.
func (c *sandboxCommands) signalFork() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Restoring a fork copies guest memory, including the parent's ring.
	c.events.wakeLocked()
	c.events = &sandboxEventLog{}
	n := 0
	for _, handle := range c.order {
		cmd := c.byID[handle]
		// A fork is billed on its own: nobody agreed to keep it awake.
		cmd.awake.drop()
		select {
		case <-cmd.done:
			continue
		default:
		}
		if cmd.reseedOnFork && cmd.proc.signal(syscall.SIGUSR2) == nil {
			n++
		}
	}
	return n
}

func (c *sandboxCommands) list() sandboxproto.ExecList {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := sandboxproto.ExecList{Commands: make([]sandboxproto.Command, 0, len(c.order))}
	for _, handle := range c.order {
		out.Commands = append(out.Commands, c.byID[handle].info())
	}
	return out
}

// output returns a command's output since the request's offsets, at most
// max_bytes of each stream when set.
func (c *sandboxCommands) output(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	cmd, err := c.find(req.Handle)
	if err != nil {
		return nil, err
	}
	if req.WaitFor != "" {
		if err := c.waitOutput(ctx, cmd, req, call.Inbound()); err != nil {
			return nil, err
		}
	}
	limit := req.MaxBytes
	if limit == 0 {
		limit = sandboxproto.MaxOutputBytes
	}
	out := sandboxproto.ExecOutput{Command: cmd.info(), WaitedFor: req.WaitFor}
	var skippedOut, skippedErr bool
	out.Stdout, out.StdoutOffset, skippedOut = cmd.stdout.read(req.StdoutOffset, limit)
	out.Stderr, out.StderrOffset, skippedErr = cmd.stderr.read(req.StderrOffset, limit)
	out.SkippedOutput = skippedOut || skippedErr
	return out, nil
}

// Keep capacity for input, kill and ordinary reads even when many clients
// are following a quiet command.
const maxCommandWaits = 8

func (c *sandboxCommands) waitOutput(ctx context.Context, cmd *backgroundCommand, req sandboxproto.Request, inbound <-chan sandboxproto.Frame) error {
	// done closes after the final bytes drain. Exit waits should return those
	// bytes and the exit code in the same snapshot.
	select {
	case <-cmd.done:
		return nil
	default:
	}
	var stdout, stderr <-chan struct{}
	if req.WaitFor == sandboxproto.ExecWaitOutput {
		stdout = cmd.stdout.subscribe(req.StdoutOffset)
		stderr = cmd.stderr.subscribe(req.StderrOffset)
		if stdout == nil || stderr == nil {
			return nil
		}
	}
	if c.waits.Add(1) > maxCommandWaits {
		c.waits.Add(-1)
		return sandboxError(sandboxproto.CodeLimit, "the session already has %d command waits", maxCommandWaits)
	}
	defer c.waits.Add(-1)
	timer := time.NewTimer(time.Duration(req.WaitMillis) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-inbound:
		return context.Canceled
	case <-cmd.done:
	case <-stdout:
	case <-stderr:
	case <-timer.C:
	}
	return nil
}

// kill signals a command's process group: KILL unless the request names
// TERM or INT.
func (c *sandboxCommands) kill(req sandboxproto.Request) (any, error) {
	cmd, err := c.find(req.Handle)
	if err != nil {
		return nil, err
	}
	if cmd.proc == nil {
		// A retired stub: the command ended long ago and its PID may have
		// been reused, so there is nothing safe to signal.
		return cmd.info(), nil
	}
	sig := syscall.SIGKILL
	switch req.Signal {
	case "TERM":
		sig = syscall.SIGTERM
	case "INT":
		sig = syscall.SIGINT
	}
	if err := cmd.proc.signal(sig); err != nil {
		return nil, sandboxError(sandboxproto.CodeInternal, "signal %s: %s", cmd.handle, err.Error())
	}
	return cmd.info(), nil
}

// input resizes a background command's terminal, writes to its stdin and
// ends its input (exec_input). A terminal's input ends with ^D, since
// closing it would also close its output; the terminal itself stays open
// for input until its command exits.
func (c *sandboxCommands) input(req sandboxproto.Request) (any, error) {
	cmd, err := c.find(req.Handle)
	if err != nil {
		return nil, err
	}
	select {
	case cmd.inTurn <- struct{}{}:
		defer func() { <-cmd.inTurn }()
	case <-time.After(sandboxInputWriteTimeout):
		return nil, sandboxError(sandboxproto.CodeInputStalled, "command %s is not reading its input; an earlier input is still waiting", cmd.handle)
	}
	if cmd.inputEnded.Load() {
		return nil, sandboxError(sandboxproto.CodeCommandEnded, "command %s has ended or its input was closed", cmd.handle)
	}
	if req.Rows > 0 {
		if !cmd.tty {
			return nil, sandboxError(sandboxproto.CodeUnsupported, "command %s has no terminal to resize", cmd.handle)
		}
		if err := cmd.proc.resize(req.Rows, req.Cols); err != nil {
			return nil, sandboxError(sandboxproto.CodeInternal, "resize %s: %s", cmd.handle, err.Error())
		}
	}
	cmd.awake.touch(c.now())
	data := req.Input
	if cmd.tty {
		if req.CloseInput {
			data = terminalEOF(cmd.linePending, data)
		}
		// The line state follows what was written, even in part: a stalled
		// write leaves it unknown, and assuming a pending line at worst
		// hands over an empty one.
		cmd.linePending, _ = terminalLine(cmd.linePending, data)
	}
	if err := writeInput(cmd.proc.stdin(), data); err != nil {
		return nil, inputError(cmd.handle, err)
	}
	// A terminal outlives the program that read its ^D (a shell returns to
	// its prompt), so only a pipe's input ends here.
	if req.CloseInput && !cmd.tty {
		cmd.inputEnded.Store(true)
		_ = cmd.proc.stdin().Close()
	}
	return cmd.info(), nil
}

// terminalLine follows a canonical terminal's line through data: whether a
// partial line is pending afterwards, and whether data ended in a ^D that
// ended input (one at the start of a line).
func terminalLine(pending bool, data []byte) (bool, bool) {
	endedInput := false
	for _, b := range data {
		endedInput = false
		switch b {
		case '\n', '\r':
			pending = false
		case 4:
			endedInput, pending = !pending, false
		default:
			pending = true
		}
	}
	return pending, endedInput
}

// terminalEOF makes data end the terminal program's input. A canonical
// terminal reads ^D as end of input only at the start of a line; after a
// partial line, written now or by an earlier call, ^D just hands the line
// over, so a second one follows. Data that already ends input gets none:
// another ^D would reach the shell behind the program.
func terminalEOF(pending bool, data []byte) []byte {
	pending, ended := terminalLine(pending, data)
	if ended && len(data) > 0 {
		return data
	}
	out := append([]byte(nil), data...)
	if pending {
		out = append(out, 4)
	}
	return append(out, 4)
}

// writeInput writes data within sandboxInputWriteTimeout when the stream
// supports deadlines (pipes and terminals do).
func writeInput(w interface{ Write([]byte) (int, error) }, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if d, ok := w.(interface{ SetWriteDeadline(time.Time) error }); ok {
		if d.SetWriteDeadline(time.Now().Add(sandboxInputWriteTimeout)) == nil {
			defer func() { _ = d.SetWriteDeadline(time.Time{}) }()
		}
	}
	_, err := w.Write(data)
	return err
}

func inputError(handle string, err error) error {
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded):
		return sandboxError(sandboxproto.CodeInputStalled, "command %s is not reading its input; some of it may have been written", handle)
	case errors.Is(err, os.ErrClosed), errors.Is(err, syscall.EPIPE), errors.Is(err, syscall.EIO):
		return sandboxError(sandboxproto.CodeCommandEnded, "command %s no longer reads its input", handle)
	}
	return sandboxError(sandboxproto.CodeInternal, "write to %s: %s", handle, err.Error())
}

func newCommandHandle() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "c" + hex.EncodeToString(b[:])
}

// outputRing keeps the last limit bytes written to it. Offsets count every
// byte ever written, so a reader resumes where it left off.
type outputRing struct {
	mu      sync.Mutex
	buf     []byte
	start   int64
	limit   int
	changed chan struct{}
}

func newOutputRing(limit int64) *outputRing { return &outputRing{limit: int(limit)} }

// subscribe checks the cursor and registers for the next write under the same
// lock. A nil result means the caller can read data or a corrected cursor now.
// Readers at the same position share a single broadcast channel.
func (r *outputRing) subscribe(offset int64) <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if offset != r.start+int64(len(r.buf)) {
		return nil
	}
	if r.changed == nil {
		r.changed = make(chan struct{})
	}
	return r.changed
}

func (r *outputRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if drop := len(r.buf) - r.limit; drop > 0 {
		r.buf = append([]byte(nil), r.buf[drop:]...)
		r.start += int64(drop)
	}
	if len(p) != 0 && r.changed != nil {
		close(r.changed)
		r.changed = nil
	}
	return len(p), nil
}

// emptied is a ring that kept none of r's bytes: reads report them skipped.
func (r *outputRing) emptied() *outputRing {
	r.mu.Lock()
	defer r.mu.Unlock()
	return &outputRing{start: r.start + int64(len(r.buf))}
}

// read returns at most limit bytes from offset, the offset after them, and
// whether output before the oldest kept byte was asked for.
func (r *outputRing) read(offset, limit int64) ([]byte, int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	end := r.start + int64(len(r.buf))
	skipped := offset < r.start
	offset = min(max(offset, r.start), end)
	stop := min(end, offset+limit)
	data := append([]byte{}, r.buf[offset-r.start:stop-r.start]...)
	return data, stop, skipped
}
