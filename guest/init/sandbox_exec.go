package main

import (
	"context"
	"errors"
	"io"
	"maps"
	"path"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxDrainAfterExit is how long a command's output may keep arriving
// after it exits, from a grandchild that still holds its streams.
const sandboxDrainAfterExit = 500 * time.Millisecond

// commandSpec is the command req asks for: its user, environment and
// directory (relative directories are under the workspace).
func (s *sandboxServer) commandSpec(req sandboxproto.Request) sandboxCommandSpec {
	root := req.RunAs == sandboxproto.RunAsRoot
	home, user := s.home, "app"
	if root {
		home, user = "/root", "root"
	}
	dir := req.Workdir
	switch {
	case dir == "":
		dir = s.workspace
	case !path.IsAbs(dir):
		dir = path.Join(s.workspace, dir)
	}
	return sandboxCommandSpec{argv: req.Argv, env: sandboxEnv(home, user, req.TTY, s.commandEnv(req.Env)), dir: dir, root: root,
		limits: req.Limits, tty: req.TTY, rows: req.Rows, cols: req.Cols}
}

func sandboxCommandStartError(err error) error {
	if errors.Is(err, errSandboxCommandLimits) {
		return sandboxError(sandboxproto.CodeUnsupported, "%s", err.Error())
	}
	return sandboxError(sandboxproto.CodeStartFailed, "%s", err.Error())
}

// setSessionEnv replaces the session's environment and names what is set.
func (s *sandboxServer) setSessionEnv(env map[string]string) sandboxproto.SessionEnvResult {
	kept := maps.Clone(env)
	s.envMu.Lock()
	s.env = kept
	s.envMu.Unlock()
	names := slices.Sorted(maps.Keys(kept))
	if names == nil {
		names = []string{}
	}
	return sandboxproto.SessionEnvResult{Names: names}
}

// sessionState counts the session's environment variables, which a
// checkpoint's capture would hand every session restored from it
// (ADR-20261209094558 §1.2).
func (s *sandboxServer) sessionState() sandboxproto.SessionStateResult {
	// Service overrides live beyond the process exit so a restart can
	// reuse them. Count these too, even for stopped services. Acquire
	// locks in the same order as a service launch.
	s.commands.mu.Lock()
	defer s.commands.mu.Unlock()
	s.envMu.Lock()
	defer s.envMu.Unlock()
	n := len(s.env)
	for _, v := range s.commands.services {
		n += len(v.spec.Env)
	}
	// Pending and failed members also retain overrides until stack down.
	if st := s.commands.stack; st != nil {
		for name, req := range st.plan.Services {
			if s.commands.services[name] == nil {
				n += len(req.Env)
			}
		}
	}
	return sandboxproto.SessionStateResult{EnvCount: n}
}

// forked records that this session is a fork of source and signals the
// commands that asked to reseed (ADR-20261122132055 §3).
func (s *sandboxServer) forked(source string) sandboxproto.ForkedResult {
	s.workspaceWrites.Lock()
	s.baseline = nil
	s.applyReceipts = nil
	s.workspacePlans = nil
	s.commands.mu.Lock()
	for _, v := range s.commands.services {
		v.cancelEditLocked(s.commands)
	}
	s.commands.mu.Unlock()
	s.workspaceWrites.Unlock()
	s.envMu.Lock()
	s.forkedFrom = source
	s.envMu.Unlock()
	s.briefer.again()
	s.startForkPoint(source)
	n := s.commands.signalFork()
	s.log.Info("sandbox: forked", "forked_from", source, "signaled", n)
	return sandboxproto.ForkedResult{Signaled: n}
}

// commandEnv is the platform environment (egress_trust) under the
// session's, under a command's own variables; a fork's marker goes over
// all.
func (s *sandboxServer) commandEnv(requested map[string]string) map[string]string {
	s.envMu.Lock()
	defer s.envMu.Unlock()
	if len(s.env) == 0 && len(s.platformEnv) == 0 && s.forkedFrom == "" {
		return requested
	}
	out := maps.Clone(s.platformEnv)
	if out == nil {
		out = map[string]string{}
	}
	maps.Copy(out, s.env)
	maps.Copy(out, requested)
	if s.forkedFrom != "" {
		out[sandboxproto.ForkedFromEnv] = s.forkedFrom
	}
	return out
}

// exec runs a command in the foreground, streaming its output until it
// ends, or starts it in the background and returns its handle.
func (s *sandboxServer) exec(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	spec := s.commandSpec(req)
	if req.Background {
		return s.commands.start(spec, req)
	}
	started := s.now()
	proc, err := s.runner.start(spec)
	if err != nil {
		return nil, sandboxCommandStartError(err)
	}
	budget := &sandboxBudget{remaining: req.MaxOutputBytes}
	var pumps sync.WaitGroup
	pump := func(r io.Reader, w io.Writer) {
		pumps.Add(1)
		go func() {
			defer pumps.Done()
			copyBudgeted(w, r, budget)
		}()
	}
	pump(proc.stdout(), call.Stdout())
	if stderr := proc.stderr(); stderr != nil {
		pump(stderr, call.Stderr())
	}
	exit, timedOut, killed := s.supervise(ctx, req, proc, call.Inbound())
	// Stop the command clock before draining pipes a descendant may hold.
	wallMillis := max(0, s.now().Sub(started).Milliseconds())
	if exit.usage != nil {
		exit.usage.WallTimeMillis = wallMillis
	}
	drained := make(chan struct{})
	go func() { pumps.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-time.After(sandboxDrainAfterExit):
		proc.closeOutput()
		<-drained
	}
	proc.closeOutput()
	return sandboxproto.ExecResult{ExitCode: exit.code, Signal: exit.signal, TimedOut: timedOut, Killed: killed,
		SandboxCommandTermination: exit.report(timedOut),
		OutputTruncated:           budget.truncated(), WallTimeMillis: wallMillis, Usage: exit.usage}, nil
}

// supervise forwards the host's stdin, resize and kill frames until the
// command ends. A timeout stops it with SIGTERM, then SIGKILL after
// StopGrace; a kill frame, a closed connection or an ended session kills it.
func (s *sandboxServer) supervise(ctx context.Context, req sandboxproto.Request, proc sandboxProcess,
	inbound <-chan sandboxproto.Frame) (exit sandboxExit, timedOut, killed bool) {
	exited := make(chan sandboxExit, 1)
	go func() { exited <- proc.wait() }()
	timeout := time.NewTimer(time.Duration(req.TimeoutMillis) * time.Millisecond)
	defer timeout.Stop()
	var escalate <-chan time.Time
	// ended stops being selected once the session ends: one kill is enough.
	ended := ctx.Done()
	kill := func() {
		killed = true
		_ = proc.signal(syscall.SIGKILL)
	}
	for {
		select {
		case exit = <-exited:
			// A terminal's input is its output too; closeOutput closes it
			// once the output is drained.
			if !req.TTY {
				_ = proc.stdin().Close()
			}
			return exit, timedOut, killed
		case f, ok := <-inbound:
			if !ok {
				inbound = nil
				kill()
				continue
			}
			if f.Type == sandboxproto.FrameKill {
				kill()
				continue
			}
			forwardInput(req.TTY, proc, f)
		case <-timeout.C:
			timedOut = true
			_ = proc.signal(syscall.SIGTERM)
			escalate = time.After(sandboxproto.StopGrace)
		case <-escalate:
			_ = proc.signal(syscall.SIGKILL)
		case <-ended:
			kill()
			ended = nil
		}
	}
}

// forwardInput delivers one stdin, end-of-input or resize frame. A terminal
// ends its input with ^D, since closing it would also close the output.
func forwardInput(tty bool, proc sandboxProcess, f sandboxproto.Frame) {
	switch f.Type {
	case sandboxproto.FrameStdin:
		_, _ = proc.stdin().Write(f.Body)
	case sandboxproto.FrameStdinEOF:
		if tty {
			_, _ = proc.stdin().Write([]byte{4})
		} else {
			_ = proc.stdin().Close()
		}
	case sandboxproto.FrameResize:
		var size sandboxproto.ResizeFrame
		if sandboxproto.DecodeStrict(f.Body, &size) == nil && size.Rows > 0 && size.Cols > 0 {
			_ = proc.resize(size.Rows, size.Cols)
		}
	}
}

// sandboxBudget is a command's output allowance, shared by its streams.
type sandboxBudget struct {
	mu        sync.Mutex
	remaining int64
	dropped   bool
}

// take returns how many of n bytes may still be forwarded.
func (b *sandboxBudget) take(n int) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if int64(n) > b.remaining {
		n = int(b.remaining)
		b.dropped = true
	}
	b.remaining -= int64(n)
	return n
}

func (b *sandboxBudget) truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dropped
}

// copyBudgeted forwards r to w within the budget and drains the rest, so a
// command never blocks on output the host will not see.
func copyBudgeted(w io.Writer, r io.Reader, budget *sandboxBudget) {
	buf := make([]byte, 32<<10)
	forward := true
	for {
		n, err := r.Read(buf)
		if n > 0 && forward {
			if keep := budget.take(n); keep > 0 {
				if _, werr := w.Write(buf[:keep]); werr != nil {
					forward = false
				}
			}
		}
		if err != nil {
			return
		}
	}
}
