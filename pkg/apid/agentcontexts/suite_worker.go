package agentcontexts

// The suite worker (ADR-20261218233807 §7.3, amendment 8). It steps each
// trial through a sandbox session: start it from the suite's checkpoint,
// write the context into the workspace, run the builder's command and the
// task's check, close the session. Every step is recorded under a lease,
// so another apid resumes a trial whose worker stopped.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// Where a trial's session finds the context and its task. The directory is
// the contract (GREGALE_CONTEXT_DIR): a session has no /context drive, and
// /context is a link to the directory only where the session can make one.
const (
	suiteWorkspace   = "/workspace"
	suiteDir         = ".gregale"
	suiteContextDir  = suiteDir + "/context"
	suiteTaskFile    = suiteDir + "/task.md"
	suiteStepDelay   = 2 * time.Second
	suiteStepTimeout = (api.AgentContextSuiteLeaseSeconds - 30) * time.Second
	// suiteSessionSlackSec is a trial session's lifetime beyond its two
	// commands' timeouts: provisioning, delivery and closing.
	suiteSessionSlackSec = 600
)

// SuiteWorkStore is the store side of the suite worker;
// *agentcontexts.Store implements it.
type SuiteWorkStore interface {
	ClaimSuiteTrial(ctx context.Context, owner string, commands, agents bool) (store.SuiteTrialWork, error)
	SaveSuiteTrial(ctx context.Context, w store.SuiteTrialWork, delaySeconds int) error
	FinishSuiteTrial(ctx context.Context, w store.SuiteTrialWork) error
	FinishSuites(ctx context.Context, limit int) (int, error)
	SuiteContextFiles(ctx context.Context, accountID, name string, version int) (map[string][]byte, error)
	EnsureSuiteContext(ctx context.Context, w store.SuiteTrialWork) (ref string, ready bool, err error)
}

var _ SuiteWorkStore = (*store.Store)(nil)

// SuiteCommand is a suite command's state.
type SuiteCommand struct {
	Running  bool
	ExitCode int
}

// SuiteSessions runs trials' sandbox sessions. An error that wraps Retry
// leaves the trial as it is for a later step; any other ends the trial as
// an error.
type SuiteSessions struct {
	Retry error
	// Start starts a trial's session labelled with trialKey, or returns the
	// open session already labelled with it.
	Start   func(ctx context.Context, accountID, checkpoint string, lifetimeSec int, trialKey string) (string, error)
	State   func(ctx context.Context, accountID, sandboxID string) (ready, ended bool, err error)
	Hydrate func(ctx context.Context, accountID, sandboxID, contextDir string, archive []byte) error
	Exec    func(ctx context.Context, accountID, sandboxID string, argv []string, env map[string]string, timeoutSec int) (string, error)
	Command func(ctx context.Context, accountID, sandboxID, handle string) (SuiteCommand, error)
	Close   func(ctx context.Context, accountID, sandboxID string) (ended bool, err error)
}

// SuiteAgentRuns runs hosted-agent trials. An error that wraps Retry
// leaves the trial as it is; any other ends it as an error.
type SuiteAgentRuns struct {
	Retry error
	// Start starts t's run, or returns the one already started for it.
	// contextRef is the arm's agent context; empty for a test case, whose run
	// gets t's package version in its model calls.
	Start func(ctx context.Context, t store.SuiteTrialWork, contextRef string) (runID string, err error)
	// Result is the trial's outcome and why; empty while the run goes on.
	Result func(ctx context.Context, accountID, runID string, expect []api.AgentTestExpect) (outcome, detail string, err error)
	Cancel func(ctx context.Context, accountID, runID string) error
}

// SuiteWorker steps suite trials.
type SuiteWorker struct {
	Store    SuiteWorkStore
	Sessions SuiteSessions
	// Runs runs hosted-agent trials; without it they end as errors.
	Runs  SuiteAgentRuns
	Log   *slog.Logger
	Owner string
	// StepDelay is the pause before a trial's next step; zero means
	// suiteStepDelay, a negative value none (tests).
	StepDelay time.Duration
}

func (w *SuiteWorker) delaySeconds() int {
	switch {
	case w.StepDelay < 0:
		return 0
	case w.StepDelay == 0:
		return int(suiteStepDelay / time.Second)
	}
	return int(w.StepDelay / time.Second)
}

// Run steps trials until ctx ends: every due trial, then a pause.
func (w *SuiteWorker) Run(ctx context.Context) {
	if w.Owner == "" {
		w.Owner = store.NewSuiteOwner()
	}
	ticker := time.NewTicker(suiteStepDelay)
	defer ticker.Stop()
	for ctx.Err() == nil {
		for ctx.Err() == nil {
			if err := w.Step(ctx); err != nil {
				if !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrSuiteLeaseLost) && ctx.Err() == nil && w.Log != nil {
					w.Log.WarnContext(ctx, "agent contexts: suite trial step failed", "err", err)
				}
				break
			}
		}
		if _, err := w.Store.FinishSuites(ctx, 20); err != nil && ctx.Err() == nil && w.Log != nil {
			w.Log.WarnContext(ctx, "agent contexts: finishing suites failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Step claims one due trial and advances it by one step. ErrNotFound means
// no trial is due.
func (w *SuiteWorker) Step(ctx context.Context) error {
	claimCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	// Only the runner kinds this apid can serve: another apid takes the rest.
	t, err := w.Store.ClaimSuiteTrial(claimCtx, w.Owner, w.Sessions.Start != nil, w.Runs.Start != nil)
	stop()
	if err != nil {
		return err
	}
	stepCtx, cancel := context.WithTimeout(ctx, suiteStepTimeout)
	finished, err := w.advance(stepCtx, &t)
	cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	saveCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	switch {
	case err != nil && (errors.Is(err, w.Sessions.Retry) || w.Runs.Retry != nil && errors.Is(err, w.Runs.Retry)):
		// Nothing changed; visit the trial again after the pause.
	case err != nil:
		w.fail(&t, err)
		finished = t.SandboxID == ""
	}
	if finished {
		return w.Store.FinishSuiteTrial(saveCtx, t)
	}
	return w.Store.SaveSuiteTrial(saveCtx, t, w.delaySeconds())
}

// fail ends a trial as an error; its session, if it has one, is closed
// first.
func (w *SuiteWorker) fail(t *store.SuiteTrialWork, err error) {
	t.Outcome, t.Error, t.Phase, t.Handle = api.AgentContextSuiteTrialError, err.Error(), store.SuitePhaseClose, ""
}

// advance makes one step and reports whether the trial is over.
func (w *SuiteWorker) advance(ctx context.Context, t *store.SuiteTrialWork) (bool, error) {
	if t.Agent != "" {
		return w.advanceAgent(ctx, t)
	}
	if w.Sessions.Start == nil {
		return false, errors.New("sandbox sessions cannot run suite trials on this control-plane host")
	}
	if t.CancelRequested && t.Phase != store.SuitePhaseClose {
		t.Outcome, t.Phase, t.Handle = api.AgentContextSuiteTrialCancelled, store.SuitePhaseClose, ""
		if t.SandboxID == "" {
			return true, nil
		}
	}
	switch t.Phase {
	case store.SuitePhaseProvision:
		return false, w.provision(ctx, t)
	case store.SuitePhaseDeliver:
		return false, w.deliver(ctx, t)
	case store.SuitePhaseRun:
		return false, w.command(ctx, t, t.Run, &t.RunExit, len(t.Task.Check) > 0)
	case store.SuitePhaseCheck:
		return false, w.command(ctx, t, t.Task.Check, &t.CheckExit, false)
	case store.SuitePhaseClose:
		if t.SandboxID == "" {
			return true, nil
		}
		return w.Sessions.Close(ctx, t.AccountID, t.SandboxID)
	}
	return false, fmt.Errorf("unexpected suite trial phase %q", t.Phase)
}

func (w *SuiteWorker) provision(ctx context.Context, t *store.SuiteTrialWork) error {
	if t.SandboxID == "" {
		// The run key labels the session: a worker that stopped before this
		// trial recorded the ID gets the same session back.
		id, err := w.Sessions.Start(ctx, t.AccountID, t.Checkpoint, 2*t.TimeoutSeconds+suiteSessionSlackSec, t.RunKey)
		if err != nil {
			return err
		}
		t.SandboxID = id
		return nil
	}
	ready, ended, err := w.Sessions.State(ctx, t.AccountID, t.SandboxID)
	switch {
	case err != nil:
		return err
	case ended:
		return errors.New("the session ended before the trial ran")
	case ready:
		t.Phase = store.SuitePhaseDeliver
	}
	return nil
}

func (w *SuiteWorker) deliver(ctx context.Context, t *store.SuiteTrialWork) error {
	files, err := w.Store.SuiteContextFiles(ctx, t.AccountID, t.Package, t.Version)
	if err != nil {
		return fmt.Errorf("read %s@%d: %w", t.Package, t.Version, err)
	}
	archive, err := suiteArchive(files, t.Task.Prompt)
	if err != nil {
		return err
	}
	if err := w.Sessions.Hydrate(ctx, t.AccountID, t.SandboxID, suiteContextDir, archive); err != nil {
		return err
	}
	t.Phase = store.SuitePhaseRun
	return nil
}

// suiteEnv is what a trial's commands see.
func suiteEnv(t *store.SuiteTrialWork) map[string]string {
	return map[string]string{
		"GREGALE_CONTEXT":     fmt.Sprintf("%s@%d", t.Package, t.Version),
		"GREGALE_CONTEXT_DIR": path.Join(suiteWorkspace, suiteContextDir),
		"GREGALE_CONTEXT_RUN": t.RunKey,
		"GREGALE_TASK":        t.Task.Name,
		"GREGALE_TASK_FILE":   path.Join(suiteWorkspace, suiteTaskFile),
		"GREGALE_TASK_PROMPT": t.Task.Prompt,
	}
}

// command dispatches argv, or reads the command it dispatched. The handle
// is marked before the dispatch, so a worker that stopped in between does
// not run the command twice.
func (w *SuiteWorker) command(ctx context.Context, t *store.SuiteTrialWork, argv []string, exit **int, checkNext bool) error {
	switch t.Handle {
	case "":
		t.Handle = store.SuiteDispatching
		if err := w.Store.SaveSuiteTrial(ctx, *t, api.AgentContextSuiteLeaseSeconds); err != nil {
			return err
		}
		handle, err := w.Sessions.Exec(ctx, t.AccountID, t.SandboxID, argv, suiteEnv(t), t.TimeoutSeconds)
		if err != nil {
			if errors.Is(err, w.Sessions.Retry) {
				// A Retry error comes before the command is sent, so the
				// dispatch is tried again on the next visit.
				t.Handle = ""
			}
			return err
		}
		t.Handle = handle
		return nil
	case store.SuiteDispatching:
		return errors.New("the worker stopped while dispatching a command")
	}
	c, err := w.Sessions.Command(ctx, t.AccountID, t.SandboxID, t.Handle)
	if err != nil || c.Running {
		return err
	}
	code := c.ExitCode
	*exit, t.Handle = &code, ""
	switch {
	case checkNext && code == 0:
		// A run command that failed has failed the task; its check is not run.
		t.Phase = store.SuitePhaseCheck
	case code == 0:
		t.Outcome, t.Phase = api.AgentContextSuiteTrialPassed, store.SuitePhaseClose
	default:
		t.Outcome, t.Phase = api.AgentContextSuiteTrialFailed, store.SuitePhaseClose
	}
	return nil
}

// suiteArchive is the gzip tar a trial's session unpacks in its workspace:
// the context's files under .gregale/context and the task's prompt.
func suiteArchive(files map[string][]byte, prompt string) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := make([]struct {
		name string
		data []byte
	}, 0, len(names)+1)
	for _, name := range names {
		entries = append(entries, struct {
			name string
			data []byte
		}{path.Join(suiteContextDir, name), files[name]})
	}
	entries = append(entries, struct {
		name string
		data []byte
	}{suiteTaskFile, []byte(prompt)})
	dirs := map[string]bool{".": true}
	var mkdir func(dir string) error
	mkdir = func(dir string) error {
		if dirs[dir] {
			return nil
		}
		if err := mkdir(path.Dir(dir)); err != nil {
			return err
		}
		dirs[dir] = true
		return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dir + "/", Mode: 0o755})
	}
	for _, e := range entries {
		if err := mkdir(path.Dir(e.name)); err != nil {
			return nil, err
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: e.name, Mode: 0o644, Size: int64(len(e.data))}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(e.data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// advanceAgent steps a hosted-agent trial: wait for its arm's context to
// build, unless it runs a test case, start the run, read it until it ends. The run is the trial's
// session: it ends on its own, and a cancelled suite cancels it.
func (w *SuiteWorker) advanceAgent(ctx context.Context, t *store.SuiteTrialWork) (bool, error) {
	if w.Runs.Start == nil {
		return false, errors.New("hosted agents cannot run suite trials on this control-plane host")
	}
	if t.CancelRequested || t.Phase == store.SuitePhaseClose {
		if t.Outcome == "" {
			t.Outcome = api.AgentContextSuiteTrialCancelled
		}
		if t.Handle != "" && t.Outcome == api.AgentContextSuiteTrialCancelled {
			if err := w.Runs.Cancel(ctx, t.AccountID, t.Handle); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	switch t.Phase {
	case store.SuitePhaseProvision:
		if t.Case != nil {
			t.Phase = store.SuitePhaseRun
			return false, nil
		}
		_, ready, err := w.Store.EnsureSuiteContext(ctx, *t)
		if err != nil {
			return false, w.contextErr(err)
		}
		if ready {
			t.Phase = store.SuitePhaseRun
		}
		return false, nil
	case store.SuitePhaseRun:
	default:
		return false, fmt.Errorf("unexpected suite trial phase %q", t.Phase)
	}
	if t.Handle == "" {
		ref := ""
		if t.Case == nil {
			var ready bool
			var err error
			ref, ready, err = w.Store.EnsureSuiteContext(ctx, *t)
			switch {
			case err != nil:
				return false, w.contextErr(err)
			case !ready:
				return false, errors.New("the arm's context has no ready version")
			}
		}
		id, err := w.Runs.Start(ctx, *t, ref)
		if err != nil {
			return false, err
		}
		t.Handle = id
		return false, nil
	}
	var expect []api.AgentTestExpect
	if t.Case != nil {
		expect = t.Case.Expect
	}
	outcome, detail, err := w.Runs.Result(ctx, t.AccountID, t.Handle, expect)
	if err != nil || outcome == "" {
		return false, err
	}
	t.Outcome, t.Error = outcome, detail
	return true, nil
}

// contextErr keeps a store error for a later step; a context that did not
// build ends the trial.
func (w *SuiteWorker) contextErr(err error) error {
	var invalid *agentcontext.Problem
	if errors.Is(err, store.ErrSuiteContextFailed) || errors.As(err, &invalid) || w.Runs.Retry == nil {
		return err
	}
	return fmt.Errorf("%w: %w", w.Runs.Retry, err)
}
