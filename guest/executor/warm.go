package executor

// adr: 171 — amendment 12: the python-data-v1 guest imports NumPy and pandas
// before its Run arrives, so a template restores with both already loaded.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionprofiles"
	"github.com/onebox-faas/faas/pkg/executionproto"
)

// The warm interpreter imports the profile, reports it on descriptor 3 and
// waits on stdin for one Run. Its own output goes nowhere until the imports are
// done, so nothing they print can reach a customer's Run. Every guest restored
// from one template continues from this same point, so before any Run byte
// reaches the interpreter's modules it redraws the generators the imports
// seeded: random, NumPy's global generator and tempfile's names (invariant 5).
// os.urandom, secrets, uuid4 and numpy.random.default_rng read the kernel's
// pool, which guest-init's resume hook reseeds before the Run is sent.
// pythonWrapper then runs unchanged.
//
// Two costs would remain in a restored guest, where each page of the libraries
// is read back from the template when first touched: a garbage collection and
// the interpreter's teardown both visit every imported object. The imports are
// therefore frozen out of collections, and warmPythonExit tears down only what
// the Run made. In order: its threads and exit handlers; every regular file it
// left open, because a collection may close a file before its buffer; its
// module's own objects, one at a time while the other globals still exist (a
// ZipFile writes its directory then), and the rest of the module; and the
// standard streams, the original ones too when the program replaced them. Open
// pipes are not written out:
// a daemon thread may hold their lock for good. A program that raises or calls
// sys.exit exits as usual.
const (
	warmPythonPrelude = warmPythonQuiet + warmPythonImports + warmPythonReceive

	warmPythonQuiet = `
import json, os, sys
_null = os.open(os.devnull, os.O_RDWR)
_out, _err = os.dup(1), os.dup(2)
os.dup2(_null, 1)
os.dup2(_null, 2)
`
	warmPythonImports = `
import importlib.metadata
if sys.version_info[:2] != (3, 13): raise RuntimeError("profile interpreter mismatch")
for _package, _expected in json.loads(sys.argv[1]).items():
    if importlib.metadata.version(_package) != _expected: raise RuntimeError("profile package mismatch")
import numpy, pandas
del _package, _expected
`
	warmPythonReceive = `
import atexit as _atexit, gc as _gc, stat as _stat, threading as _threading, _io
_std = (sys.stdout, sys.stderr, sys.stdout.buffer, sys.stderr.buffer)
_gc.collect()
_gc.freeze()
sys.stdout.flush()
sys.stderr.flush()
os.dup2(_out, 1)
os.dup2(_err, 2)
os.close(_out)
os.close(_err)
os.write(3, b"1")
os.close(3)
_chunks = []
while _chunk := os.read(0, 65536): _chunks.append(_chunk)
if not _chunks: os._exit(0)
_run = json.loads(b"".join(_chunks))
os.dup2(_null, 0)
os.close(_null)
if "random" in sys.modules: sys.modules["random"].seed()
if "numpy.random" in sys.modules: sys.modules["numpy.random"].seed()
if "tempfile" in sys.modules: sys.modules["tempfile"]._name_sequence = None
os.environ.update(_run["env"])
os.chdir(_run["dir"])
sys.argv = ["-c"] + _run["args"]
_leave = os._exit
del _chunks, _chunk, _run, _null, _out, _err
`
	warmPythonExit = `
_threading._shutdown()
_atexit._run_exitfuncs()
def _write_files():
    for held in _gc.get_objects():
        if issubclass(type(held), _io._IOBase):
            try:
                if _stat.S_ISREG(os.fstat(held.fileno()).st_mode): held.flush()
            except Exception: pass
_write_files()
_globals = vars(module)
for _name in list(_globals):
    if hasattr(type(_globals[_name]), "__del__"): del _globals[_name]
del spec, module, handler, value, _kind, _globals
_gc.collect()
_write_files()
for _stream in (sys.stdout, sys.stderr):
    if _stream is not None and not getattr(_stream, "closed", False): _stream.flush()
for _stream in _std:
    try: _stream.flush()
    except Exception: pass
if "ctypes" in sys.modules:
    try: sys.modules["ctypes"].CDLL(None).fflush(None)
    except Exception: pass
_leave(0)
`
)

// warmRun is what a warm interpreter needs to become one Run's process.
type warmRun struct {
	Args []string          `json:"args"`
	Dir  string            `json:"dir"`
	Env  map[string]string `json:"env"`
}

// warmInterpreter is the one interpreter started ahead of the guest's one Run.
type warmInterpreter struct {
	cmd            *exec.Cmd
	stdin          io.WriteCloser
	stdout, stderr *lateWriter
	// settled closes once the imports finished or failed; ready is set before.
	settled chan struct{}
	ready   bool
}

// lateWriter is the interpreter's output, which has no destination until its
// Run arrives.
type lateWriter struct {
	mu  sync.Mutex
	dst io.Writer
}

func (w *lateWriter) bind(dst io.Writer) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.dst = dst
}

func (w *lateWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	dst := w.dst
	w.mu.Unlock()
	if dst == nil {
		return len(p), nil
	}
	return dst.Write(p)
}

// Warm starts the profile's interpreter ahead of the Run and returns a channel
// that reports once whether its imports succeeded, or nil when the profile has
// nothing to import. It must be called before the guest accepts a
// Run. A failure only costs the head start: the Run then starts its own
// interpreter, which reports the same problem to its caller.
func (e *Executor) Warm() <-chan bool {
	if e == nil || e.build == nil || e.profile.Normalized() != api.ExecutionProfilePythonDataV1 {
		return nil
	}
	imported := make(chan bool, 1)
	w, err := e.startWarm()
	if err != nil {
		slog.Warn("execution interpreter not started ahead of its run", "profile", e.profile, "err", err)
		imported <- false
		return imported
	}
	e.warm = w
	go func() {
		<-w.settled
		imported <- w.ready
	}()
	return imported
}

func (e *Executor) startWarm() (*warmInterpreter, error) {
	path, err := lookupInterpreter("python3", "/usr/local/bin/python3")
	if err != nil {
		return nil, err
	}
	packages, err := json.Marshal(executionprofiles.Packages(e.profile))
	if err != nil {
		return nil, err
	}
	// The Run's own deadline and cancellation kill the process group, so the
	// interpreter itself is bound to no context.
	cmd := e.build(context.Background(), path, "-I", "-c", warmPythonPrelude+pythonWrapper+warmPythonExit, string(packages))
	if cmd == nil {
		return nil, errors.New("execution interpreter unavailable")
	}
	w := &warmInterpreter{cmd: cmd, stdout: &lateWriter{}, stderr: &lateWriter{}, settled: make(chan struct{})}
	cmd.Env = profileEnv(api.ExecutionRuntimePython313, e.profile)
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = w.stdout, w.stderr
	configureProcess(cmd)
	if w.stdin, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	readyRead, readyWrite, err := os.Pipe()
	if err != nil {
		_ = w.stdin.Close()
		return nil, err
	}
	cmd.ExtraFiles = []*os.File{readyWrite}
	err = cmd.Start()
	_ = readyWrite.Close()
	if err != nil {
		_ = readyRead.Close()
		_ = w.stdin.Close()
		return nil, err
	}
	go func() {
		defer close(w.settled)
		defer func() { _ = readyRead.Close() }()
		var one [1]byte
		_, err := io.ReadFull(readyRead, one[:])
		w.ready = err == nil
	}()
	return w, nil
}

// takeWarm waits for the warm interpreter and hands it to the Run, or returns
// nil when there is none or its imports failed.
func (e *Executor) takeWarm(ctx context.Context, req executionproto.Request) (*warmInterpreter, error) {
	w := e.warm
	if w == nil || req.EnvironmentID != "" {
		return nil, nil
	}
	e.warm = nil
	select {
	case <-w.settled:
	case <-ctx.Done():
		w.discard()
		return nil, ctx.Err()
	}
	if !w.ready {
		slog.Warn("execution interpreter failed ahead of its run; starting another", "profile", e.profile)
		w.discard()
		return nil, nil
	}
	return w, nil
}

func (w *warmInterpreter) discard() {
	terminateProcess(w.cmd)
	_ = w.stdin.Close()
	_ = w.cmd.Wait()
}

// dispatch turns the waiting interpreter into the Run's process.
func (w *warmInterpreter) dispatch(run warmRun) error {
	body, err := json.Marshal(run)
	if err != nil {
		return err
	}
	_, err = io.Copy(w.stdin, bytes.NewReader(body))
	return errors.Join(err, w.stdin.Close())
}

// cpuBefore is the CPU the interpreter had used when its Run arrived. A
// template's import is the platform's work, not the Run's.
func (e *Executor) cpuBefore() time.Duration {
	if e.warm == nil || e.warm.cmd.Process == nil {
		return 0
	}
	return processCPUTime(e.warm.cmd.Process.Pid)
}
