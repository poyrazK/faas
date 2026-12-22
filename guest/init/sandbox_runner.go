package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// sandboxCommandSpec is one command a session starts.
type sandboxCommandSpec struct {
	argv       []string
	env        []string
	dir        string
	root       bool
	limits     *api.SandboxCommandLimits
	tty        bool
	rows, cols uint16
}

// sandboxExit is how a command ended: its exit code, or the signal that
// killed it (the code is then 128 plus the signal, as a shell reports it).
type sandboxExit struct {
	code        int
	signal      int
	usage       *api.SandboxCommandUsage
	termination api.SandboxCommandTermination
}

// The supervisor knows whether its deadline expired, even if the command
// handled SIGTERM and exited cleanly.
func (e sandboxExit) report(timedOut bool) api.SandboxCommandTermination {
	if timedOut {
		e.termination.TerminationReason = "timeout"
	}
	return e.termination
}

// A shell can exit 137 itself. Even SIGKILL alone is not evidence of OOM.
func sandboxTermination(signal int, sent syscall.Signal, d *api.SandboxCommandDiagnostics) api.SandboxCommandTermination {
	reason := "signal"
	switch {
	case signal == 0:
		reason = "exited"
	case signal == int(sent):
		reason = "canceled"
	case signal == int(syscall.SIGKILL) && d != nil && d.OOMKills != nil && *d.OOMKills > 0:
		reason = "oom_killed"
	}
	return api.SandboxCommandTermination{TerminationReason: reason, Diagnostics: d}
}

func exitFromStatus(ws syscall.WaitStatus, ru *syscall.Rusage) sandboxExit {
	exit := sandboxExit{code: ws.ExitStatus()}
	if ws.Signaled() {
		exit.signal = int(ws.Signal())
		exit.code = 128 + exit.signal
	}
	if ru != nil {
		// The Linux guest reports maxrss in KiB. Darwin's local process
		// runner already supplies bytes.
		peak := max(int64(ru.Maxrss), 0)
		switch runtime.GOOS {
		case "linux":
			peak *= 1024
		case "darwin":
		default:
			return exit
		}
		exit.usage = &api.SandboxCommandUsage{
			CPUUserMillis:   max(0, ru.Utime.Nano()/int64(time.Millisecond)),
			CPUSystemMillis: max(0, ru.Stime.Nano()/int64(time.Millisecond)),
			PeakMemoryBytes: peak,
		}
	}
	return exit
}

// sandboxProcess is a started command: its process group, its streams and
// its end.
type sandboxProcess interface {
	stdin() io.WriteCloser
	stdout() io.ReadCloser
	// stderr is nil for a command on a terminal, whose output is all on
	// stdout.
	stderr() io.ReadCloser
	wait() sandboxExit
	liveStats(context.Context) (*api.SandboxCommandLiveStats, error)
	signal(sig syscall.Signal) error
	remainingGroup() bool
	resize(rows, cols uint16) error
	// closeOutput closes the output streams once the command has ended, so
	// a reader blocked on output a detached grandchild still holds returns.
	closeOutput()
}

type sandboxRunner interface {
	start(spec sandboxCommandSpec) (sandboxProcess, error)
}

// execRunner starts each command in its own process group (a terminal
// command in its own session), so a stop reaches everything it started.
type execRunner struct {
	// uid is the session user's when guest-init runs as root, and -1 when
	// commands cannot change user (tests).
	uid int
	// reap waits for a pid through PID 1's reaper; nil waits with os/exec.
	reap func(pid int) <-chan sandboxExit
	// openPTY allocates a terminal owned by uid; nil refuses tty commands.
	openPTY func(uid int) (master, slave *os.File, err error)
	// setSize resizes a terminal.
	setSize func(master *os.File, rows, cols uint16) error
	// startLimited starts atomically in a new cgroup and returns its
	// cleanup function. Only the Linux sandbox guest provides it.
	startLimited func(*exec.Cmd, api.SandboxCommandLimits) (sandboxCommandCleanup, error)
}

type sandboxCommandCleanup func() *api.SandboxCommandDiagnostics

type execProcess struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	out     *os.File
	errOut  *os.File
	master  *os.File
	setSize func(*os.File, uint16, uint16) error
	exited  <-chan sandboxExit
	cleanup sandboxCommandCleanup
	// Serialize signal delivery with reading the successful stop request.
	signalMu   sync.Mutex
	stopSignal syscall.Signal
}

var errSandboxCommandLimits = errors.New("the guest cannot enforce the requested command limits")

func (r execRunner) start(spec sandboxCommandSpec) (sandboxProcess, error) {
	if spec.limits != nil && (spec.root || r.startLimited == nil || spec.limits.Validate("") != nil) {
		return nil, errSandboxCommandLimits
	}
	cmd := &exec.Cmd{Path: lookCommand(spec.argv[0], spec.env), Args: spec.argv, Env: spec.env, Dir: spec.dir,
		SysProcAttr: &syscall.SysProcAttr{}}
	if !spec.root && r.uid >= 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(r.uid), Gid: uint32(r.uid), Groups: []uint32{}}
	}
	p := &execProcess{cmd: cmd, setSize: r.setSize}
	var childEnds []*os.File
	if spec.tty {
		if r.openPTY == nil {
			return nil, errors.New("terminals are not available")
		}
		uid := r.uid
		if spec.root {
			uid = 0
		}
		master, slave, err := r.openPTY(uid)
		if err != nil {
			return nil, err
		}
		if spec.rows > 0 && spec.cols > 0 && r.setSize != nil {
			_ = r.setSize(master, spec.rows, spec.cols)
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
		cmd.SysProcAttr.Setsid, cmd.SysProcAttr.Setctty = true, true
		p.master, p.in, p.out = master, master, master
		childEnds = append(childEnds, slave)
	} else {
		inR, inW, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		outR, outW, err := os.Pipe()
		if err != nil {
			return nil, closeAll(err, inR, inW)
		}
		errR, errW, err := os.Pipe()
		if err != nil {
			return nil, closeAll(err, inR, inW, outR, outW)
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
		cmd.SysProcAttr.Setpgid = true
		p.in, p.out, p.errOut = inW, outR, errR
		childEnds = append(childEnds, inR, outW, errW)
	}
	var err error
	if spec.limits != nil {
		p.cleanup, err = r.startLimited(cmd, *spec.limits)
	} else {
		err = cmd.Start()
	}
	for _, f := range childEnds {
		_ = f.Close()
	}
	if err != nil {
		p.closeOutput()
		_ = p.in.Close()
		return nil, err
	}
	if r.reap != nil {
		p.exited = r.reap(cmd.Process.Pid)
	} else {
		exited := make(chan sandboxExit, 1)
		go func() {
			_ = cmd.Wait()
			ws, _ := cmd.ProcessState.Sys().(syscall.WaitStatus)
			ru, _ := cmd.ProcessState.SysUsage().(*syscall.Rusage)
			exited <- exitFromStatus(ws, ru)
		}()
		p.exited = exited
	}
	return p, nil
}

func closeAll(err error, files ...*os.File) error {
	for _, f := range files {
		_ = f.Close()
	}
	return err
}

func (p *execProcess) stdin() io.WriteCloser { return p.in }
func (p *execProcess) stdout() io.ReadCloser { return p.out }
func (p *execProcess) stderr() io.ReadCloser {
	if p.errOut == nil {
		return nil
	}
	return p.errOut
}
func (p *execProcess) wait() sandboxExit {
	exit := <-p.exited
	p.signalMu.Lock()
	sent := p.stopSignal
	p.signalMu.Unlock()
	var diagnostics *api.SandboxCommandDiagnostics
	if p.cleanup != nil {
		diagnostics = p.cleanup()
	}
	exit.termination = sandboxTermination(exit.signal, sent, diagnostics)
	return exit
}

// signal reaches the whole process group the command leads.
func (p *execProcess) signal(sig syscall.Signal) error {
	p.signalMu.Lock()
	defer p.signalMu.Unlock()
	err := syscall.Kill(-p.cmd.Process.Pid, sig)
	if err == nil && (sig == syscall.SIGKILL || sig == syscall.SIGTERM || sig == syscall.SIGINT) {
		p.stopSignal = sig
	}
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// remainingGroup is used only during a stop, after the leader has been
// reaped. A group can outlive its leader. If a new process has the old
// leader's PID, the original group has gone and must not be signaled.
func (p *execProcess) remainingGroup() bool {
	pid := p.cmd.Process.Pid
	return !errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func (p *execProcess) resize(rows, cols uint16) error {
	if p.master == nil || p.setSize == nil {
		return errors.New("the command has no terminal")
	}
	return p.setSize(p.master, rows, cols)
}

func (p *execProcess) closeOutput() {
	_ = p.out.Close()
	if p.errOut != nil {
		_ = p.errOut.Close()
	}
}

// lookCommand resolves a bare command name on the command's own PATH; a
// name with a slash is used as given, relative to the command's directory.
func lookCommand(name string, env []string) string {
	if strings.Contains(name, "/") {
		return name
	}
	for _, kv := range env {
		dirs, ok := strings.CutPrefix(kv, "PATH=")
		if !ok {
			continue
		}
		for _, dir := range filepath.SplitList(dirs) {
			candidate := filepath.Join(dir, name)
			//nolint:forbidigo // a guest command lookup on the guest's own PATH, not a customer workspace path
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
				return candidate
			}
		}
	}
	return name
}

const sandboxDefaultPATH = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// sandboxEnv is a command's environment: a fixed base for its user, then the
// request's variables, then the platform's relay URL.
func sandboxEnv(home, user string, tty bool, requested map[string]string) []string {
	env := map[string]string{
		"PATH":   sandboxDefaultPATH,
		"HOME":   home,
		"USER":   user,
		"LANG":   "C.UTF-8",
		"TMPDIR": "/tmp",
	}
	if tty {
		env["TERM"] = "xterm-256color"
	}
	for k, v := range requested {
		env[k] = v
	}
	if path := env["PATH"]; path != "" {
		env["PATH"] = path + ":" + sandboxCLIBinDir
	} else {
		env["PATH"] = sandboxCLIBinDir
	}
	env["GREGALE_OUTBOUND_URL"] = OutboundRelayEndpoint
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, fmt.Sprintf("%s=%s", k, v))
	}
	return out
}
