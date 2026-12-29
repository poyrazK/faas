// Package executor runs one caller-supplied source unit inside the sanitized
// execution guest. It deliberately has no filesystem, network, or secret
// injection API: source and JSON input exist only in a per-request scratch
// directory and the interpreter is launched with a small, fixed environment.
package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionprofiles"
	"github.com/onebox-faas/faas/pkg/executionproto"
)

const (
	guestUID         = 1000
	guestGID         = 1000
	resultReserve    = 4 // JSON null, used on all failure paths
	nodeSourceName   = "source.mjs"
	pythonSourceName = "source.py"
)

// commandBuilder is kept private so the production constructor cannot be
// accidentally replaced by a caller. Tests in this package use it to run a
// deterministic helper process without depending on a host Node/Python
// installation.
type commandBuilder func(context.Context, string, ...string) *exec.Cmd

// commandResolver resolves the fixed interpreter command for a validated
// request. It is kept as a narrow seam so tests can exercise deadline and
// teardown behaviour with a deterministic helper process.
type commandResolver func(executionproto.Request) (string, []string, string, error)

// Executor is the guest-side execution protocol handler.
type Executor struct {
	environmentID string
	scratchRoot   string
	profile       api.ExecutionProfile
	build         commandBuilder
	resolve       commandResolver
	now           func() time.Time
	readOOM       func() (uint64, bool)
	// outboundRelayURL is guest-init's loopback relay (ADR-989), set only
	// when guest-init started it for this execution VM.
	outboundRelayURL string
	// warm is the interpreter Warm started for the guest's one Run.
	warm *warmInterpreter
}

// WithOutboundRelay lets outbound-enabled Runs use guest-init's streaming
// relay when vmmd advertises it for the request (ADR-990).
func (e *Executor) WithOutboundRelay(endpoint string) *Executor {
	e.outboundRelayURL = endpoint
	return e
}

// New returns the production executor. The returned handler is safe to use
// for exactly one request, as required by executionproto.Serve; the VM exits
// after that exchange and therefore no state is retained between callers.
func New() *Executor {
	e := &Executor{
		build: func(ctx context.Context, path string, args ...string) *exec.Cmd {
			return exec.CommandContext(ctx, path, args...)
		},
		now: time.Now, readOOM: readGuestOOMKills,
	}
	e.resolve = e.command
	return e
}

// NewWithProfile is called only with the platform-owned guest image marker.
func NewWithProfile(profile api.ExecutionProfile) *Executor {
	e := New()
	e.profile = profile.Normalized()
	return e
}

// Handle implements executionproto.Handler.
func (e *Executor) Handle(ctx context.Context, req executionproto.Request, stdout, stderr *executionproto.OutputWriter) (executionproto.Result, error) {
	return e.handle(ctx, req, stdout, stderr, nil)
}

// HandleWithBroker implements the optional one-shot managed outbound helper.
// The trusted wrapper exposes only a loopback URL; all authorization and
// provider routing remain in the host broker.
func (e *Executor) HandleWithBroker(ctx context.Context, req executionproto.Request, stdout, stderr *executionproto.OutputWriter, broker executionproto.OutboundBroker) (executionproto.Result, error) {
	return e.handle(ctx, req, stdout, stderr, broker)
}

func (e *Executor) handle(ctx context.Context, req executionproto.Request, stdout, stderr *executionproto.OutputWriter, broker executionproto.OutboundBroker) (out executionproto.Result, retErr error) {
	if e == nil || e.build == nil {
		return executionproto.Result{}, errors.New("execution executor is not configured")
	}
	if err := req.Validate(); err != nil {
		return executionproto.Result{}, err
	}
	if req.EnvironmentID != e.environmentID || req.Profile.Normalized() != e.profile.Normalized() {
		return executionproto.Result{}, errors.New("execution profile does not match guest image")
	}
	requestCtx, cancelRequest := context.WithTimeout(ctx, time.Duration(req.TimeoutMS)*time.Millisecond)
	defer cancelRequest()
	if err := requestCtx.Err(); err != nil {
		return executionproto.Result{}, err
	}
	resolve := e.resolve
	if resolve == nil {
		resolve = e.command
	}
	interpreter, args, sourceName, err := resolve(req)
	if err != nil {
		logExecutionSetupFailure(req.Runtime, "resolve_interpreter", err)
		return executionproto.Result{}, err
	}

	started := e.now()
	cpuBefore := e.cpuBefore()
	workdir, err := newWorkdirUnder(e.scratchRoot)
	if err != nil {
		logExecutionSetupFailure(req.Runtime, "scratch_directory", err)
		return executionproto.Result{}, errors.New("execution scratch space unavailable")
	}
	defer func() { _ = os.RemoveAll(workdir) }()

	if req.EnvironmentID != "" && (req.Runtime == api.ExecutionRuntimeNode22 || req.Runtime == api.ExecutionRuntimeNode24) {
		if err := os.Symlink("/opt/gregale/environment/node_modules", filepath.Join(workdir, "node_modules")); err != nil {
			return executionproto.Result{}, errors.New("execution dependencies unavailable")
		}
	}
	sourcePath := filepath.Join(workdir, sourceName)
	inputPath := filepath.Join(workdir, "input.json")
	resultPath := filepath.Join(workdir, "result.json")
	// A separate scratch directory prevents source bundle paths from staging
	// files into the selected output namespace before the interpreter runs.
	outputDir, err := newWorkdirUnder(e.scratchRoot)
	if err != nil {
		logExecutionSetupFailure(req.Runtime, "output_directory", err)
		return executionproto.Result{}, errors.New("execution output directory unavailable")
	}
	defer func() { _ = os.RemoveAll(outputDir) }()
	inputDir, err := newWorkdirUnder(e.scratchRoot)
	if err != nil {
		return executionproto.Result{}, errors.New("execution file input directory unavailable")
	}
	defer func() { _ = os.RemoveAll(inputDir) }()
	if err := stageStoredInputs(requestCtx, req, inputDir); err != nil {
		if diskFull(err) {
			return failedResult(started, e.now(), executionproto.FailureDiskFull), nil
		}
		return executionproto.Result{}, errors.New("execution file input staging failed")
	}
	if len(req.Files) != 0 {
		if err := stageBundle(workdir, req.Entrypoint, req.Files); err != nil {
			if diskFull(err) {
				return failedResult(started, e.now(), executionproto.FailureDiskFull), nil
			}
			return executionproto.Result{}, errors.New("execution bundle staging failed")
		}
		sourcePath = filepath.Join(workdir, filepath.FromSlash(req.Entrypoint))
	} else if err := writeGuestFile(sourcePath, []byte(req.Source)); err != nil {
		if diskFull(err) {
			return failedResult(started, e.now(), executionproto.FailureDiskFull), nil
		}
		return executionproto.Result{}, errors.New("execution source staging failed")
	}
	if err := writeGuestFile(inputPath, req.Input); err != nil {
		if diskFull(err) {
			return failedResult(started, e.now(), executionproto.FailureDiskFull), nil
		}
		return executionproto.Result{}, errors.New("execution input staging failed")
	}
	if err := writeGuestFile(resultPath, nil); err != nil {
		return executionproto.Result{}, errors.New("execution result staging failed")
	}
	if err := requestCtx.Err(); err != nil {
		return executionproto.Result{}, err
	}

	maxResult := req.MaxOutput
	if maxResult > resultReserve {
		maxResult -= resultReserve
	}
	packages, err := json.Marshal(executionprofiles.Packages(req.Profile))
	if err != nil {
		return executionproto.Result{}, err
	}
	runArgs := []string{sourcePath, inputPath, resultPath, req.ExecutionID, string(req.Runtime), fmt.Sprint(maxResult), outputDir, string(req.Profile.Normalized()), string(packages), inputDir, req.EnvironmentID}
	commandCtx, cancel := context.WithCancel(requestCtx)
	defer cancel()
	var helper *executionOutboundHelper
	outboundURL := ""
	if req.OutboundEnabled && req.OutboundRelay && e.outboundRelayURL != "" {
		// ADR-990: vmmd serves the streaming relay for this Run, so calls go
		// through guest-init's loopback relay instead of the buffered broker.
		outboundURL = e.outboundRelayURL
	} else if req.OutboundEnabled {
		if broker == nil {
			return executionproto.Result{}, errors.New("execution outbound capability is unavailable")
		}
		helper, err = startExecutionOutboundHelper(commandCtx, broker)
		if err != nil {
			return executionproto.Result{}, err
		}
		defer helper.Close(commandCtx)
		outboundURL = helper.endpoint
	}
	budget := &streamBudget{limit: maxResult}
	stdoutWriter := &budgetWriter{dst: stdout, budget: budget, cancel: cancel}
	stderrWriter := &budgetWriter{dst: stderr, budget: budget, cancel: cancel}
	warm, err := e.takeWarm(commandCtx, req)
	if err != nil {
		return executionproto.Result{}, err
	}
	var cmd *exec.Cmd
	if warm != nil {
		cmd = warm.cmd
		warm.stdout.bind(stdoutWriter)
		warm.stderr.bind(stderrWriter)
	} else {
		cpuBefore = 0
		cmd = e.build(commandCtx, interpreter, append(args, runArgs...)...)
		if cmd == nil {
			return executionproto.Result{}, errors.New("execution interpreter unavailable")
		}
		cmd.Env = profileEnv(req.Runtime, req.Profile)
		if outboundURL != "" {
			cmd.Env = append(cmd.Env, outboundURLEnv+"="+outboundURL)
		}
		cmd.Dir = workdir
		cmd.Stdout, cmd.Stderr = stdoutWriter, stderrWriter
		configureProcess(cmd)
	}
	var oomBefore uint64
	var oomBeforeOK bool
	if e.readOOM != nil {
		oomBefore, oomBeforeOK = e.readOOM()
	}
	if warm != nil {
		run := warmRun{Args: runArgs, Dir: workdir, Env: map[string]string{}}
		if outboundURL != "" {
			run.Env[outboundURLEnv] = outboundURL
		}
		if err := warm.dispatch(run); err != nil {
			logExecutionSetupFailure(req.Runtime, "dispatch_interpreter", err)
			warm.discard()
			return failedResult(started, e.now(), "guest_error"), nil
		}
	} else if err := cmd.Start(); err != nil {
		logExecutionSetupFailure(req.Runtime, "start_interpreter", err)
		return failedResult(started, e.now(), "guest_error"), nil
	}

	processDone := make(chan struct{})
	processStopped := make(chan struct{})
	go func() {
		defer close(processStopped)
		select {
		case <-commandCtx.Done():
			terminateProcess(cmd)
		case <-processDone:
		}
	}()
	runErr := cmd.Wait()
	terminateProcess(cmd) // stop remaining process-group descendants before collection
	close(processDone)
	<-processStopped
	// Every outcome the guest reports from here on, including failures, carries
	// what the interpreter used. A deadline or cancellation has no result.
	defer func() {
		if retErr == nil {
			out.Usage.CPUTimeMS, out.Usage.PeakMemoryMB = processUsage(cmd.ProcessState, cpuBefore)
		}
	}()

	if writerErr := budget.Err(); writerErr != nil {
		if errors.Is(writerErr, executionproto.ErrOutputLimitExceeded) {
			return failedResultWithUsage(started, e.now(), "output_limit", true, budget.Used()), nil
		}
		if errors.Is(writerErr, context.Canceled) && requestCtx.Err() == nil {
			return failedResult(started, e.now(), "guest_error"), nil
		}
	}
	if errors.Is(requestCtx.Err(), context.DeadlineExceeded) || errors.Is(commandCtx.Err(), context.DeadlineExceeded) {
		return executionproto.Result{}, context.DeadlineExceeded
	}
	if errors.Is(requestCtx.Err(), context.Canceled) {
		return executionproto.Result{}, context.Canceled
	}
	if runErr != nil {
		if e.readOOM != nil && oomBeforeOK && processKilled(cmd.ProcessState) {
			if after, ok := e.readOOM(); ok && after > oomBefore {
				slog.Warn("execution interpreter killed by guest OOM", "runtime", req.Runtime, "oom_kills_before", oomBefore, "oom_kills_after", after)
				result := failedResultWithUsage(started, e.now(), "out_of_memory", false, budget.Used())
				result.Status = api.ExecutionStatusOutOfMemory
				return result, nil
			}
		}
		// ProcessState is produced by the OS, not the caller's stderr/stack.
		if cmd.ProcessState != nil {
			slog.Warn("execution interpreter exited unsuccessfully", "runtime", req.Runtime, "process_state", cmd.ProcessState.String())
		}
		// Interpreter syntax/runtime failures are caller-visible only as the
		// fixed guest_error code. Their diagnostic text remains on stderr.
		return failedResultWithUsage(started, e.now(), scratchFailure(workdir, "guest_error"), false, budget.Used()), nil
	}

	result, err := readResult(resultPath)
	if err != nil {
		return failedResultWithUsage(started, e.now(), scratchFailure(workdir, "guest_error"), false, budget.Used()), nil
	}
	if len(result)+budget.Used() > req.MaxOutput {
		return failedResultWithUsage(started, e.now(), "output_limit", true, budget.Used()), nil
	}
	var artifacts []api.ExecutionArtifact
	if len(req.StoredOutputs) > 0 {
		artifacts, err = collectStoredArtifacts(requestCtx, outputDir, req)
	} else {
		artifacts, err = collectArtifacts(requestCtx, outputDir, req.OutputFiles, req.MaxOutput-len(result)-budget.Used())
	}
	if err != nil {
		if requestCtx.Err() != nil {
			return executionproto.Result{}, requestCtx.Err()
		}
		if errors.Is(err, executionproto.ErrOutputLimitExceeded) {
			return failedResultWithUsage(started, e.now(), "output_limit", true, budget.Used()), nil
		}
		return failedResultWithUsage(started, e.now(), scratchFailure(outputDir, "artifact_invalid"), false, budget.Used()), nil
	}
	return executionproto.Result{
		Artifacts: artifacts,
		Status:    api.ExecutionStatusSucceeded,
		Result:    result,
		Usage:     api.ExecutionUsage{WallTimeMS: elapsedMS(started, e.now())},
	}, nil
}

// Setup errors can contain source paths or private environment data. Keep
// operator diagnostics restricted to fixed stages and a closed classification.
func logExecutionSetupFailure(runtime api.ExecutionRuntime, stage string, err error) {
	class := "internal"
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, exec.ErrNotFound):
		class = "not_found"
	case errors.Is(err, os.ErrPermission):
		class = "permission_denied"
	}
	slog.Warn("execution setup failed", "runtime", runtime, "stage", stage, "error_class", class)
}

func (e *Executor) command(req executionproto.Request) (string, []string, string, error) {
	switch req.Runtime {
	case api.ExecutionRuntimeNode22, api.ExecutionRuntimeNode24:
		path, err := lookupInterpreter("node", "/usr/local/bin/node")
		return path, []string{"--input-type=module", "-e", nodeWrapper}, nodeSourceName, err
	case api.ExecutionRuntimePython312, api.ExecutionRuntimePython313:
		path, err := lookupInterpreter("python3", "/usr/local/bin/python3")
		if req.Profile.Normalized() == api.ExecutionProfilePythonDataV1 {
			return path, []string{"-I", "-c", pythonWrapper}, pythonSourceName, err
		}
		return path, []string{"-I", "-S", "-c", pythonWrapper}, pythonSourceName, err
	default:
		return "", nil, "", fmt.Errorf("unsupported execution runtime %q", req.Runtime)
	}
}

func lookupInterpreter(name, fallback string) (string, error) {
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	if _, err := os.Stat(fallback); err == nil {
		return fallback, nil
	}
	return "", fmt.Errorf("execution interpreter %s is unavailable", name)
}

// WithScratchRoot selects a platform-owned directory on the guest's bounded
// writable drive. Tests retain the ordinary temporary-directory default.
func (e *Executor) WithScratchRoot(root string) *Executor { e.scratchRoot = root; return e }
func newWorkdirUnder(root string) (string, error) {
	if root != "" {
		if err := os.MkdirAll(root, 0o711); err != nil {
			return "", err
		}
	}
	dir, err := os.MkdirTemp(root, "faas-execution-")
	if err != nil {
		return "", err
	}
	// The directory is owned by the runtime identity in production. A local
	// developer running the package as a non-root user cannot chown it; the
	// fallback keeps hermetic tests usable without weakening guest images.
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	if err := os.Chown(dir, guestUID, guestGID); err != nil {
		if err := os.Chmod(dir, 0o755); err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
	}
	return dir, nil
}

func writeGuestFile(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	if err := os.Chown(path, guestUID, guestGID); err != nil {
		// If we are not PID 1/root, retain a readable mode for the current test
		// user. In the production guest chown succeeds and the file stays 0600.
		if err := os.Chmod(path, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func stageBundle(workdir, entrypoint string, files []api.ExecutionFile) error {
	if err := api.ValidateExecutionBundle(entrypoint, files, api.ExecutionPlaintextFieldMaxBytes); err != nil {
		return err
	}
	for _, file := range files {
		filePath := filepath.Join(workdir, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
			return err
		}
		if err := writeGuestFile(filePath, file.Content); err != nil {
			return err
		}
	}
	return nil
}

func readResult(path string) (json.RawMessage, error) {
	//nolint:forbidigo // path is a freshly-created per-request scratch file; no customer path is accepted here.
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, int64(executionproto.MaxFrameBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > executionproto.MaxFrameBytes || !json.Valid(data) {
		return nil, errors.New("invalid execution result")
	}
	return json.RawMessage(data), nil
}

func guestEnv(runtime api.ExecutionRuntime) []string {
	return []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=/tmp",
		"LANG=C.UTF-8",
		"FAAS_RUNTIME=" + string(runtime),
	}
}

// outboundURLEnv names the loopback endpoint of a Run's managed outbound calls.
const outboundURLEnv = "GREGALE_OUTBOUND_URL"

// profileEnv is the interpreter's whole environment before per-Run values.
func profileEnv(runtime api.ExecutionRuntime, profile api.ExecutionProfile) []string {
	env := guestEnv(runtime)
	if profile.Normalized() == api.ExecutionProfilePythonDataV1 {
		env = append(env, "OPENBLAS_NUM_THREADS=1", "OMP_NUM_THREADS=1", "MKL_NUM_THREADS=1", "NUMEXPR_NUM_THREADS=1")
	}
	return env
}

func elapsedMS(start, end time.Time) int64 {
	if end.Before(start) {
		return 0
	}
	return end.Sub(start).Milliseconds()
}

// processUsage reports the interpreter's CPU time and peak resident memory,
// both rounded up. The kernel folds in the subprocesses the interpreter waited
// for: their CPU time is added, and the peak is the largest single process.
// before is CPU time spent ahead of the Run, which the Run is not charged for.
func processUsage(state *os.ProcessState, before time.Duration) (cpuTimeMS int64, peakMemoryMB int) {
	if state == nil {
		return 0, 0
	}
	cpu := max(state.UserTime()+state.SystemTime()-before, 0)
	return int64((cpu + time.Millisecond - 1) / time.Millisecond), peakMemoryMBOf(state)
}

func failedResult(start, end time.Time, code string) executionproto.Result {
	return failedResultWithUsage(start, end, code, false, 0)
}

func failedResultWithUsage(start, end time.Time, code string, truncated bool, _ int) executionproto.Result {
	return executionproto.Result{
		Status:          api.ExecutionStatusFailed,
		Result:          json.RawMessage("null"),
		OutputTruncated: truncated,
		FailureCode:     code,
		Usage:           api.ExecutionUsage{WallTimeMS: elapsedMS(start, end)},
	}
}

type streamBudget struct {
	mu    sync.Mutex
	limit int
	used  int
	err   error
}

func (b *streamBudget) reserve(n int) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.limit - b.used
	if remaining <= 0 {
		b.err = executionproto.ErrOutputLimitExceeded
		return 0
	}
	if n > remaining {
		n = remaining
		b.err = executionproto.ErrOutputLimitExceeded
	}
	b.used += n
	return n
}

func (b *streamBudget) Used() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

func (b *streamBudget) Err() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.err
}

type budgetWriter struct {
	dst    io.Writer
	budget *streamBudget
	cancel context.CancelFunc
}

func (w *budgetWriter) Write(p []byte) (int, error) {
	if w == nil || w.dst == nil || w.budget == nil {
		return 0, errors.New("nil execution output writer")
	}
	n := w.budget.reserve(len(p))
	if n == 0 {
		if w.cancel != nil {
			w.cancel()
		}
		return 0, executionproto.ErrOutputLimitExceeded
	}
	written, err := w.dst.Write(p[:n])
	if err != nil {
		w.budget.mu.Lock()
		w.budget.err = err
		w.budget.mu.Unlock()
		if w.cancel != nil {
			w.cancel()
		}
		return written, err
	}
	if n < len(p) {
		if w.cancel != nil {
			w.cancel()
		}
		return written, executionproto.ErrOutputLimitExceeded
	}
	return written, nil
}

const nodeWrapper = `
import fs from "node:fs";
import { pathToFileURL } from "node:url";
const [sourcePath, inputPath, resultPath, executionID, runtime, maxBytes, outputDir, profile, packages, inputDir] = process.argv.slice(1);
const moduleURL = pathToFileURL(sourcePath).href + "?execution=" + encodeURIComponent(executionID);
const loaded = await import(moduleURL);
if (typeof loaded.default !== "function") throw new Error("default export must be a function");
const input = JSON.parse(fs.readFileSync(inputPath, "utf8"));
const outboundBase = process.env.GREGALE_OUTBOUND_URL;
const outbound = outboundBase ? Object.freeze({
  async request(integrationID, { method = "GET", path = "/", body } = {}) {
    const url = outboundBase + "/i/" + encodeURIComponent(integrationID) + path;
    const response = await fetch(url, {
      method,
      headers: body === undefined ? {} : { "content-type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
      redirect: "manual",
    });
    const headers = {};
    for (const name of ["content-type", "cache-control", "etag", "last-modified", "retry-after", "x-request-id"]) {
      const value = response.headers.get(name);
      if (value !== null) headers[name] = value;
    }
    return { status: response.status, headers, body: await response.text() };
  },
}) : undefined;
const context = Object.freeze({ execution_id: executionID, runtime, input_dir: inputDir, output_dir: outputDir, outbound });
let value = await loaded.default(input, context);
if (value === undefined) value = null;
const encoded = JSON.stringify(value);
if (encoded === undefined) throw new Error("result is not JSON serializable");
if (Buffer.byteLength(encoded, "utf8") > Number(maxBytes)) throw new Error("result exceeds output budget");
fs.writeFileSync(resultPath, encoded, { encoding: "utf8", mode: 0o600 });
`

// pythonWrapper loads asyncio and urllib's submodules only when a Run needs
// them: imported on every Run they were most of the billed start (python312
// 362 ms at one core and 1.3 s at 250 millicores, against 9 ms for a bare
// interpreter; prod 2026-12-20). Three things keep that invisible to a Run:
// a deferred import resolves against the interpreter's own path with the
// Run's modules set aside (_stdlib), so a bundle file named like a standard
// module cannot replace it or anything it imports, and a standard module
// loaded that way keeps its name in sys.modules because asyncio imports from
// its own package again while it runs; urllib.error, urllib.parse and urllib.request stay reachable as
// attributes after a bare "import urllib", as when the wrapper imported them
// up front; and the awaitable test is inspect.isawaitable written out.
const pythonWrapper = `
import importlib, importlib.util, json, os, sys, urllib
source_path, input_path, result_path, execution_id, runtime, max_bytes, output_dir, profile, packages, input_dir, environment_id = sys.argv[1:]
_stdlib_path, _stdlib_root = list(sys.path), os.path.dirname(os.__file__)
def _stdlib(name):
    held = {k: m for k, m in sys.modules.items() if not str(getattr(m, "__file__", None) or _stdlib_root).startswith(_stdlib_root)}
    for key in held: del sys.modules[key]
    saved = sys.path[:]
    sys.path[:] = _stdlib_path
    try: return importlib.import_module(name)
    finally:
        sys.path[:] = saved
        for key, module in held.items(): sys.modules.setdefault(key, module)
def _urllib_submodule(name):
    if name in ("error", "parse", "request"): return _stdlib("urllib." + name)
    raise AttributeError("module 'urllib' has no attribute '" + name + "'")
urllib.__getattr__ = _urllib_submodule
if profile == "python-data-v1":
    import importlib.metadata
    if sys.version_info[:2] != (3, 13): raise RuntimeError("profile interpreter mismatch")
    for package, expected in json.loads(packages).items():
        if importlib.metadata.version(package) != expected: raise RuntimeError("profile package mismatch")
    import numpy, pandas
outbound = None
if os.environ.get("GREGALE_OUTBOUND_URL"):
    import urllib.error, urllib.parse, urllib.request
    class _NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, req, fp, code, msg, headers, newurl): return None
    _opener = urllib.request.build_opener(_NoRedirect)
    def _outbound_request(integration_id, method="GET", path="/", body=None):
        base = os.environ.get("GREGALE_OUTBOUND_URL")
        if not base: raise RuntimeError("managed outbound integrations are unavailable")
        url = base + "/i/" + urllib.parse.quote(str(integration_id), safe="") + path
        data = None if body is None else json.dumps(body, separators=(",", ":"), allow_nan=False).encode("utf-8")
        headers = {} if data is None else {"Content-Type": "application/json"}
        request = urllib.request.Request(url, data=data, headers=headers, method=method)
        try: response = _opener.open(request)
        except urllib.error.HTTPError as error: response = error
        with response:
            safe_headers = {}
            for name in ("Content-Type", "Cache-Control", "ETag", "Last-Modified", "Retry-After", "X-Request-Id"):
                value = response.headers.get(name)
                if value is not None: safe_headers[name.lower()] = value
            return {"status": response.status, "headers": safe_headers, "body": response.read().decode("utf-8", errors="replace")}
    outbound = {"request": _outbound_request}
sys.path.insert(0, os.path.dirname(source_path))
if len(sys.argv) > 11 and sys.argv[11]:
    sys.path.insert(1, "/opt/gregale/environment/python")
spec = importlib.util.spec_from_file_location("faas_execution", source_path)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
handler = getattr(module, "main", None)
if not callable(handler): raise RuntimeError("main must be callable")
with open(input_path, encoding="utf-8") as input_file:
    value = handler(json.load(input_file), {"execution_id": execution_id, "runtime": runtime, "profile": profile, "input_dir": input_dir, "output_dir": output_dir, "outbound": outbound})
_kind = type(value)
if hasattr(_kind, "__await__") or (_kind.__name__ == "generator" and getattr(getattr(value, "gi_code", None), "co_flags", 0) & 0x100):
    value = _stdlib("asyncio").run(value)
encoded = json.dumps(value, ensure_ascii=False, separators=(",", ":"), allow_nan=False)
encoded_bytes = encoded.encode("utf-8")
if len(encoded_bytes) > int(max_bytes): raise RuntimeError("result exceeds output budget")
with open(result_path, "wb") as result_file: result_file.write(encoded_bytes)
`

// WithEnvironment binds dispatch to the immutable image marker.
func (e *Executor) WithEnvironment(id string) *Executor { e.environmentID = id; return e }
