//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionworkflow"
	"golang.org/x/sys/unix"
)

// runAgentGuest serves exactly one agent run and powers off on every path,
// like an execution guest: a disposable run never falls back into an app or
// idle state. vmmd owns the VM's lifetime, so there is no accept deadline.
func runAgentGuest(log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	defer func() { _ = poweroffExecution() }()
	// Most run VMs have no network interface, so nothing has brought loopback up
	// for the relay listener yet (ADR-20261027090010 §7). Without it the harness's
	// model calls fail fast; the run itself still runs.
	if err := bringUpLoopback(); err != nil {
		log.Warn("agent run: loopback unavailable", "err", err)
	} else if err := startOutboundRelay(log); err != nil {
		log.Warn("agent run: outbound relay unavailable", "err", err)
	}
	ln, err := listenGuestVsock(agentrunproto.VsockPort)
	if err != nil {
		log.Error("agent run: listen", "err", err)
		return err
	}
	// vmmd extended drive1 to the run's disk. The filesystem grows before
	// agent-ready, so a preset snapshot holds the grown disk (ADR-20261027090010
	// amendment 3). A run on the ungrown layer still works for a small tree.
	growCtx, cancel := context.WithTimeout(context.Background(), agentDiskGrowTimeout)
	if _, err := growSandboxLayer(growCtx, log, 0); err != nil {
		log.Warn("agent run: disk not grown", "err", err)
	}
	cancel()
	// A preset snapshot is captured here, waiting for the run (ADR-20261027090010
	// §6): the resume hook reseeds entropy and steps the clock on every
	// restore before the run's request can arrive (spec §11 V6).
	agentRunGuest.Store(true)
	if err := listenResumeHook(log); err != nil {
		log.Warn("agent run: resume listener unavailable", "err", err)
	}
	guestStage(agentReadyStage)
	conn, err := ln.Accept()
	_ = ln.Close()
	if err != nil {
		log.Error("agent run: accept", "err", err)
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := agentrunproto.Serve(context.Background(), conn, runAgentRequest(log)); err != nil {
		log.Error("agent run: serve", "err", err)
		return err
	}
	return nil
}

// runAgentRequest stages the inputs, runs the harness under the job
// supervisor (timeout, SIGTERM then SIGKILL, the whole process group), and
// collects the outputs of a successful run.
func runAgentRequest(log *slog.Logger) agentrunproto.Handler {
	return func(ctx context.Context, req agentrunproto.Request, stdout, stderr io.Writer, cancelled <-chan struct{}) (agentrunproto.Result, error) {
		if req.Context != nil {
			// Before prepareAgentRun, which creates the output directory
			// inside the working directory the overlay becomes.
			if err := mountAgentContext(*req.Context); err != nil {
				log.Error("agent run: context", "err", err)
				return agentrunproto.Result{Status: agentrunproto.StatusFailed, ExitCode: 126, FailureCode: agentrunproto.FailureContext}, nil
			}
		}
		if req.PresetBase != "" {
			if err := mountAgentPresetBase(req.PresetBase); err != nil {
				return agentPresetFailure(log, err), nil
			}
		}
		home := agentHarnessHome()
		dirs := agentrunproto.WorkspaceDirs{Work: agentWorkDir, Repo: filepath.Join(agentInputDir, agentrunproto.CheckoutDir), Home: home}
		if req.Setup {
			layers, err := mountAgentSetup(home)
			if err != nil {
				log.Error("agent run: setup", "err", err)
				return agentrunproto.Result{Status: agentrunproto.StatusFailed, ExitCode: 126, FailureCode: agentrunproto.FailureSetup}, nil
			}
			dirs.Upper = &agentrunproto.WorkspaceDirs{Work: dirs.Work, Repo: layers.repo, Home: layers.home}
		}
		err := prepareAgentRun(req, home)
		if err != nil {
			log.Error("agent run: prepare", "err", err)
			return agentrunproto.Result{Status: agentrunproto.StatusFailed, ExitCode: 126, FailureCode: agentrunproto.FailureInfra}, nil
		}
		if len(req.PrivateHosts) > 0 {
			// Also after a preset snapshot's restore: the relay is this run's.
			if err := startPrivateAccess(newPrivateNames(req.PrivateHosts), log); err != nil { //nolint:contextcheck // The relay lives as long as the guest, which serves one run.
				log.Error("agent run: private access", "err", err)
				return agentrunproto.Result{Status: agentrunproto.StatusFailed, ExitCode: 126, FailureCode: agentrunproto.FailureInfra}, nil
			}
		}
		var baseline agentrunproto.CheckoutBaseline
		if req.Checkout != nil {
			var code string
			checkout := *req.Checkout
			checkout.KeepTimes = savesSinceCheckout(req) // a restore unpacks it again
			if baseline, code, err = stageAgentCheckout(checkout, dirs, req.Changes != nil); err != nil {
				log.Error("agent run: checkout", "err", err)
				return agentrunproto.Result{Status: agentrunproto.StatusFailed, ExitCode: 126, FailureCode: code,
					FailureMessage: checkoutFailureMessage(err)}, nil
			}
		}
		var restored map[string]fs.FileInfo
		var checkoutState *agentrunproto.WorkspaceState // set: save only what changes from here on
		if req.Checkout != nil && savesSinceCheckout(req) {
			if checkoutState, err = agentrunproto.ScanCheckout(dirs, *req.KeepWorkspace, agentWorkspaceSkip, time.Now().Add(api.AgentRunWorkspaceSaveSec*time.Second)); err != nil {
				log.Warn("agent run: the workspace is saved whole", "err", err)
			}
		}
		if req.Restore != nil {
			if restored, checkoutState, err = restoreAgentWorkspace(req, dirs); err != nil {
				log.Error("agent run: restore workspace", "err", err)
				return agentrunproto.Result{Status: agentrunproto.StatusFailed, ExitCode: 126, FailureCode: agentrunproto.FailureWorkspace}, nil
			}
			if req.Changes != nil {
				if baseline, err = loadAgentBaseline(agentWorkDir); err != nil {
					log.Warn("agent run: the continued run kept no checkout baseline", "err", err)
				}
			}
		}
		imageEnv, err := agentImageEnv(os.DirFS("/"))
		if err != nil {
			log.Error("agent run: image environment", "err", err)
			return agentrunproto.Result{Status: agentrunproto.StatusFailed, ExitCode: 126, FailureCode: agentrunproto.FailureInfra}, nil
		}
		requested, err := agentRunTrustEnv("/", req)
		if err != nil {
			log.Error("agent run: egress trust", "err", err)
			return agentrunproto.Result{Status: agentrunproto.StatusFailed, ExitCode: 126, FailureCode: agentrunproto.FailureInfra}, nil
		}
		env := agentRunDeadline(agentRunEnv(home, imageEnv, requested), req.Env, time.Now())
		if req.PresetBase != "" {
			env = agentPresetPath(env)
			if err := checkAgentPresetShell("/", req.PresetBase, env); err != nil {
				return agentPresetFailure(log, err), nil
			}
		}
		argv := append([]string(nil), req.Command...)
		argv[0] = resolveWorkloadCommandPath("/", argv[0], env)
		proc := jobProcess{Argv: argv, Env: env, Dir: agentWorkDir,
			Credential: &syscall.Credential{Uid: agentUID, Gid: agentUID, Groups: []uint32{}}}
		finishCheckpoints := func() string { return "" }
		if req.Checkpoints != nil {
			finishCheckpoints = beginAgentCheckpoints(ctx, log, req, dirs, checkoutState, &proc)
		}
		signals := make(chan os.Signal, 1)
		done := make(chan struct{})
		defer close(done)
		go func() {
			select {
			case <-cancelled:
				signals <- syscall.SIGTERM
			case <-done:
			}
		}()
		turn := agentTurn{log: log, runID: req.RunID, proc: proc, stdout: stdout, stderr: stderr, signals: signals}
		started := time.Now()
		result := turn.run(req.Command, argv, req.TimeoutSec)
		if req.Repair != nil && result.Status == agentrunproto.StatusSucceeded {
			repairAgentResult(turn, req, started, &result)
		}
		result.CheckpointsStopped = finishCheckpoints() // after the turn that fixes a result, whose calls are steps too
		result.StartedAtUnixNano = started.UnixNano()
		if req.KeepWorkspace != nil && result.FailureCode != agentrunproto.FailureInfra {
			result.SaveWorkspace = saveAgentWorkspace(log, *req.KeepWorkspace, dirs, checkoutState)
			result.SavedFromCheckout = checkoutState != nil
		}
		if result.Status != agentrunproto.StatusSucceeded {
			addPartialOutputs(log, stderr, &result, req, restored)
			return result, nil
		}
		outputs, err := agentOutputsWithKept(agentOutputDir, req, restored, false)
		if err != nil {
			log.Error("agent run: collect outputs", "err", err)
			result.Status, result.FailureCode = agentrunproto.StatusFailed, agentrunproto.FailureInfra
			return result, nil
		}
		if outputs.failureCode != "" {
			result.Status, result.FailureCode = agentrunproto.StatusFailed, outputs.failureCode
			addPartialOutputs(log, stderr, &result, req, restored)
			return result, nil
		}
		if req.Changes != nil && baseline != nil {
			if err := addRepositoryChanges(context.Background(), &outputs, dirs.Own().Repo, baseline, req); err != nil { //nolint:contextcheck // the agent has ended, maybe at its deadline; collecting has its own time limit
				// The run succeeded; only its pull request needs the changes.
				log.Warn("agent run: repository changes", "err", err)
			}
		}
		noteDroppedOutputs(stderr, outputs.dropped)
		result.Result, result.Files = outputs.result, outputs.files
		return result, nil
	}
}

// agentPresetFailure ends a run whose preset cannot run in the agent's own
// image. Only a fault of the image is explained to the customer.
func agentPresetFailure(log *slog.Logger, err error) agentrunproto.Result {
	log.Error("agent run: preset in the agent's image", "err", err)
	result := agentrunproto.Result{Status: agentrunproto.StatusFailed, ExitCode: 126, FailureCode: agentrunproto.FailureInfra}
	if errors.Is(err, errAgentImageUnsupported) {
		result.FailureCode, result.FailureMessage = agentrunproto.FailureImageUnsupported, boundedFailure(err.Error())
	}
	return result
}

// agentTurn runs a harness command in the run's environment.
type agentTurn struct {
	log            *slog.Logger
	runID          string
	proc           jobProcess
	stdout, stderr io.Writer
	signals        chan os.Signal
}

func (t agentTurn) run(command, argv []string, timeoutSec int) agentrunproto.Result {
	oomBefore := readOOMKills()
	stdio, err := newAgentRunStdio(t.stdout, t.stderr, agentUID)
	if err != nil {
		t.log.Error("agent run: output pipes", "err", err)
		return agentrunproto.Result{Status: agentrunproto.StatusFailed, ExitCode: 126, FailureCode: agentrunproto.FailureInfra}
	}
	proc := t.proc
	proc.Argv = argv
	payload := superviseJobCommandWithStdio(JobManifest{Kind: "job", RunID: t.runID, Command: command,
		TaskTimeoutSec: timeoutSec}, proc, api.AgentRunStopGraceSec*time.Second, t.log, stdio, t.signals)
	status, failure := agentRunStatus(payload, readOOMKills() > oomBefore)
	return agentrunproto.Result{Status: status, ExitCode: payload.ExitCode, Signal: payload.Signal, FailureCode: failure,
		FinishedAtUnixNano: payload.FinishedAtUnixNano}
}

// repairAgentResult checks result.json against the run's schema and gives
// the harness one turn to fix it. A run whose result still does not match
// fails; a turn that was stopped ends the run as that stop would have. agentd
// checks the result again, so an error here only skips the turn.
func repairAgentResult(turn agentTurn, req agentrunproto.Request, started time.Time, result *agentrunproto.Result) {
	schema, err := executionworkflow.CompileResultSchema(req.Repair.Schema)
	if err != nil {
		turn.log.Warn("agent run: result schema", "err", err)
		return
	}
	problem, err := agentResultProblem(agentOutputDir, req, schema)
	if err != nil || problem == "" {
		return
	}
	if left := agentRepairSeconds(req, time.Since(started)); left > 0 {
		_, _ = fmt.Fprintf(turn.stderr, "gregale: the result was not accepted (%s); asking the agent to fix it\n", problem)
		argv := req.Repair.Argv(agentRepairPrompt(problem))
		argv[0] = resolveWorkloadCommandPath("/", argv[0], turn.proc.Env)
		repaired := turn.run(req.Repair.Command, argv, left)
		result.FinishedAtUnixNano = repaired.FinishedAtUnixNano
		if repaired.Status != agentrunproto.StatusSucceeded && repaired.Status != agentrunproto.StatusFailed {
			result.Status, result.ExitCode, result.Signal = repaired.Status, repaired.ExitCode, repaired.Signal
			return
		}
		if problem, err = agentResultProblem(agentOutputDir, req, schema); err != nil || problem == "" {
			return
		}
	}
	result.Status, result.FailureCode, result.FailureMessage = agentrunproto.StatusFailed, api.AgentOutcomeResultSchema, boundedFailure(problem)
}

// addPartialOutputs gives a run that did not succeed what it left in output/,
// when the host asked for it. It never changes how the run ended.
func addPartialOutputs(log *slog.Logger, stderr io.Writer, result *agentrunproto.Result, req agentrunproto.Request, restored map[string]fs.FileInfo) {
	if !req.PartialOutputs || result.FailureCode == agentrunproto.FailureInfra {
		return
	}
	outputs, err := agentOutputsWithKept(agentOutputDir, req, restored, true)
	if err != nil {
		log.Warn("agent run: collect partial outputs", "err", err)
		return
	}
	noteDroppedOutputs(stderr, outputs.dropped)
	result.Result, result.Files = outputs.result, outputs.files
}

// agentHarnessHome is the home directory of the harness's user.
func agentHarnessHome() string {
	home := imagePasswdHome(agentUID)
	if home == "/" || home == "" {
		home = "/home/app"
	}
	return home
}

// prepareAgentRun writes the inputs and gives the harness its working,
// output and home directories.
func prepareAgentRun(req agentrunproto.Request, home string) error {
	if err := stageAgentInputs(agentInputDir, req.Files); err != nil {
		return err
	}
	for _, dir := range []string{agentWorkDir, agentOutputDir, home} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
		if err := os.Chown(dir, agentUID, agentUID); err != nil {
			return fmt.Errorf("chown %s: %w", dir, err)
		}
	}
	return nil
}

// agentRunStdio gives the harness output pipes its own user owns, and drains
// them before the run's result is sent. As PID 1 guest-init reaps with
// wait4(-1), not cmd.Wait, so exec's copy goroutines for a plain writer
// could still be running when supervision returns and drop a fast command's
// output (seen on a restored run whose command took 31 ms).
type agentRunStdio struct{ out, err *workloadOutputPipe }

func newAgentRunStdio(stdout, stderr io.Writer, uid int) (*agentRunStdio, error) {
	out, err := newWorkloadOutputPipe(stdout, uid, uid)
	if err != nil {
		return nil, err
	}
	errPipe, err := newWorkloadOutputPipe(stderr, uid, uid)
	if err != nil {
		out.finish()
		return nil, err
	}
	return &agentRunStdio{out: out, err: errPipe}, nil
}

func (s *agentRunStdio) attach(cmd *exec.Cmd) error {
	cmd.Stdout, cmd.Stderr = s.out.w, s.err.w
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

func (s *agentRunStdio) started() {
	s.out.closeWriter()
	s.err.closeWriter()
}

func (s *agentRunStdio) finish() {
	s.out.finish()
	s.err.finish()
}

// agentInputDrive is the input drive's place after the base and the agent
// layer (ADR-20261027090010 §3).
const agentInputDrive = 2

// agentDiskGrowTimeout bounds growing drive1 at boot.
const agentDiskGrowTimeout = 10 * time.Second

// agentReadyStage is the console stage vmmd waits for before it captures a
// preset snapshot.
const agentReadyStage = "agent-ready"

// stageAgentCheckout verifies the input drive against the request and
// unpacks it at /input/repo, owned by the harness's user so it can edit the
// tree. It returns the failure code to report on error.
func stageAgentCheckout(c agentrunproto.Checkout, dirs agentrunproto.WorkspaceDirs, keepBaseline bool) (agentrunproto.CheckoutBaseline, string, error) {
	drive, err := openAgentInputDrive()
	if err != nil {
		return nil, agentrunproto.FailureCheckout, err
	}
	defer func() { _ = drive.Close() }()
	archive, err := agentrunproto.OpenInputArchive(drive, c)
	if err != nil {
		return nil, agentrunproto.FailureCheckout, err
	}
	var base agentrunproto.CheckoutBaseline
	if keepBaseline {
		base = agentrunproto.CheckoutBaseline{}
	}
	extract := agentrunproto.ExtractCheckoutWithBaseline
	if dirs.Upper != nil {
		extract = agentrunproto.ExtractCheckoutOverSetup
	}
	if err := extract(archive, dirs.Repo, c, base); err != nil {
		if errors.Is(err, agentrunproto.ErrCheckoutTooLarge) {
			return nil, agentrunproto.FailureCheckoutTooLarge, err
		}
		return nil, agentrunproto.FailureCheckout, err
	}
	if err := agentrunproto.ChownTree(dirs.Own().Repo, dirs.Repo, agentUID); err != nil {
		return nil, agentrunproto.FailureCheckout, err
	}
	if keepBaseline {
		if err := saveAgentBaseline(agentWorkDir, base); err != nil {
			return nil, agentrunproto.FailureInfra, fmt.Errorf("keep the checkout baseline: %w", err)
		}
	}
	return base, "", nil
}

// savesSinceCheckout reports whether the run saves only what changed since its
// checkout, which the next run unpacks again.
func savesSinceCheckout(req agentrunproto.Request) bool {
	return req.KeepWorkspace != nil && req.Env[agentrunproto.SinceCheckoutEnv] == "1"
}

// openAgentInputDrive opens the run's input drive.
func openAgentInputDrive() (*os.File, error) {
	//nolint:forbidigo // guest-init reads its own input drive.
	drive, err := os.Open(blkDriveDevice(agentInputDrive, bootRootOnPmem()))
	if err != nil {
		return nil, fmt.Errorf("open input drive: %w", err)
	}
	// A restored guest's page cache still holds the drive's sectors from
	// the capture boot's partition scan; drop them so the read reaches this
	// run's image.
	if err := unix.IoctlSetInt(int(drive.Fd()), unix.BLKFLSBUF, 0); err != nil {
		_ = drive.Close()
		return nil, fmt.Errorf("flush input drive cache: %w", err)
	}
	return drive, nil
}

// restoreAgentWorkspace verifies the input drive against the request and
// puts the workspace the run continues from back where it was
// (ADR-20261223080000). It returns the output files the earlier run left, and
// the state of the checkout under that workspace when this run saves only what
// changed since.
func restoreAgentWorkspace(req agentrunproto.Request, dirs agentrunproto.WorkspaceDirs) (map[string]fs.FileInfo, *agentrunproto.WorkspaceState, error) {
	c := *req.Restore
	deadline := time.Now().Add(api.AgentRunWorkspaceRestoreSec * time.Second)
	drive, err := openAgentInputDrive()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = drive.Close() }()
	archive, err := agentrunproto.OpenInputArchive(drive, c)
	if err != nil {
		return nil, nil, err
	}
	var checkout *agentrunproto.WorkspaceState
	if c.CheckoutBytes == 0 {
		err = agentrunproto.ExtractWorkspace(archive, dirs, agentUID, c, deadline)
	} else {
		var keep *agentrunproto.KeepWorkspace
		if savesSinceCheckout(req) {
			keep = req.KeepWorkspace
		}
		checkout, err = agentrunproto.ExtractCheckoutChanges(archive, dirs, agentUID, c, keep, agentWorkspaceSkip, deadline)
	}
	if err != nil {
		return nil, nil, err
	}
	// The earlier run may have removed or replaced the output directory.
	if info, err := os.Lstat(agentOutputDir); err != nil || !info.IsDir() {
		if err := errors.Join(os.RemoveAll(agentOutputDir), os.Mkdir(agentOutputDir, 0o755)); err != nil {
			return nil, nil, fmt.Errorf("create %s: %w", agentOutputDir, err)
		}
	}
	if err := os.Chown(agentOutputDir, agentUID, agentUID); err != nil {
		return nil, nil, err
	}
	outputs, err := restoredOutputs(agentOutputDir)
	return outputs, checkout, err
}

// saveAgentWorkspace archives what a follow-up run continues from, after
// the harness has exited, however the run ended. result.json stays out: the
// follow-up writes its own, or has none. With checkout it archives only what
// changed since that state.
func saveAgentWorkspace(log *slog.Logger, k agentrunproto.KeepWorkspace, dirs agentrunproto.WorkspaceDirs, checkout *agentrunproto.WorkspaceState) func(io.Writer) (bool, error) {
	return func(w io.Writer) (bool, error) {
		deadline := time.Now().Add(api.AgentRunWorkspaceSaveSec * time.Second)
		var session bool
		var err error
		if checkout == nil {
			session, err = agentrunproto.WriteWorkspace(w, dirs, k, agentWorkspaceSkip, deadline)
		} else {
			var state *agentrunproto.WorkspaceState
			if state, err = agentrunproto.WriteWorkspaceChanges(w, dirs, k, agentWorkspaceSkip, checkout, deadline); err == nil {
				session = state.Session()
			}
		}
		if err != nil {
			log.Warn("agent run: workspace not kept", "err", err)
		}
		return session, err
	}
}

// beginAgentCheckpoints takes the run's first checkpoint and has the rest
// taken before each model call. It returns what ends them, once the harness
// has exited.
func beginAgentCheckpoints(ctx context.Context, log *slog.Logger, req agentrunproto.Request, dirs agentrunproto.WorkspaceDirs, checkout *agentrunproto.WorkspaceState, proc *jobProcess) (finish func() string) {
	cgroup, err := agentHarnessCgroup()
	if err != nil {
		log.Warn("agent run: no checkpoints", "err", err)
		return func() string { return agentrunproto.CheckpointsFailed }
	}
	proc.Cgroup = cgroup
	checkpoints := startAgentCheckpoints(ctx, log, req, dirs, checkout, agentCheckpointSpool, cgroupFreezer(cgroup))
	relayModelCalls.Store(newModelCallRelay(dialOutboundRelayHost, checkpoints.beforeModelCall, log))
	return func() string { return checkpoints.finish(api.AgentRunWorkspaceSaveSec * time.Second) }
}

// readOOMKills is the guest kernel's oom_kill counter (Linux 4.13+); zero
// when it cannot be read, which reports OOM deaths as plain failures.
func readOOMKills() int64 {
	//nolint:forbidigo // guest-init reads its own kernel's counters.
	f, err := os.Open("/proc/vmstat")
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()
	return oomKillCount(f)
}
