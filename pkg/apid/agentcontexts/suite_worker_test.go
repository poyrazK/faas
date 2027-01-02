package agentcontexts_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

var errRetry = errors.New("retry")

// fakeSessions plays the sandbox: the run command exits 0, and the check
// exits checkExit[version].
type fakeSessions struct {
	mu       sync.Mutex
	startErr error
	// execRetries is how many dispatches answer a Retry error first.
	execRetries int
	checkExit   map[string]int
	started     []string
	closed      map[string]bool
	files       map[string]map[string]string
	commands    map[string]fakeCommand
	polls       int
	byTrial     map[string]string
}

type fakeCommand struct {
	argv []string
	env  map[string]string
}

func newFakeSessions() *fakeSessions {
	return &fakeSessions{checkExit: map[string]int{}, closed: map[string]bool{}, files: map[string]map[string]string{},
		commands: map[string]fakeCommand{}, byTrial: map[string]string{}}
}

func untar(t *testing.T, archive []byte) map[string]string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			b, _ := io.ReadAll(tr)
			out[h.Name] = string(b)
		}
	}
}

func (f *fakeSessions) sessions(t *testing.T) agentcontexts.SuiteSessions {
	return agentcontexts.SuiteSessions{
		Retry: errRetry,
		Start: func(_ context.Context, _, checkpoint string, lifetime int, trialKey string) (string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.startErr != nil {
				return "", f.startErr
			}
			if checkpoint != "base" || lifetime <= 0 || trialKey == "" {
				return "", fmt.Errorf("start %q %d %q", checkpoint, lifetime, trialKey)
			}
			if id, ok := f.byTrial[trialKey]; ok {
				return id, nil // the session this trial started before
			}
			id := uuid.NewString()
			f.started = append(f.started, id)
			f.byTrial[trialKey] = id
			return id, nil
		},
		State: func(context.Context, string, string) (bool, bool, error) { return true, false, nil },
		Hydrate: func(_ context.Context, _, sandboxID, contextDir string, archive []byte) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if contextDir != ".gregale/context" {
				return fmt.Errorf("context dir %q", contextDir)
			}
			f.files[sandboxID] = untar(t, archive)
			return nil
		},
		Exec: func(_ context.Context, _, sandboxID string, argv []string, env map[string]string, timeout int) (string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if timeout != 30 {
				return "", fmt.Errorf("timeout %d", timeout)
			}
			if f.execRetries > 0 {
				f.execRetries--
				return "", fmt.Errorf("%w: session busy", errRetry)
			}
			h := fmt.Sprintf("h%d", len(f.commands)+1)
			f.commands[h] = fakeCommand{argv: argv, env: env}
			return h, nil
		},
		Command: func(_ context.Context, _, _, handle string) (agentcontexts.SuiteCommand, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.polls++
			if f.polls%2 == 1 {
				// Every command is still running the first time it is read.
				return agentcontexts.SuiteCommand{Running: true}, nil
			}
			c := f.commands[handle]
			if c.argv[0] == "./check.sh" {
				return agentcontexts.SuiteCommand{ExitCode: f.checkExit[c.env["GREGALE_CONTEXT"]]}, nil
			}
			return agentcontexts.SuiteCommand{}, nil
		},
		Close: func(_ context.Context, _, sandboxID string) (bool, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.closed[sandboxID] = true
			return true, nil
		},
	}
}

func drain(t *testing.T, w *agentcontexts.SuiteWorker) {
	t.Helper()
	ctx := context.Background()
	for i := 0; ; i++ {
		err := w.Step(ctx)
		if errors.Is(err, store.ErrNotFound) {
			break
		}
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if i > 500 {
			t.Fatal("trials never finished")
		}
	}
	if _, err := w.Store.FinishSuites(ctx, 20); err != nil {
		t.Fatal(err)
	}
}

func TestSuiteWorker(t *testing.T) {
	st, _ := openStoreWithPool(t)
	ctx := context.Background()
	h := &agentcontexts.Handler{Store: st}
	srv := server(t, h)
	base := srv.URL + "/v1/agent-context-packages/support"
	for i, body := range []string{"Be formal.\n", "Be friendly.\n"} {
		url := base + "/versions"
		if i == 0 {
			url += "?live=true"
		}
		if resp, out := do(t, "POST", url, tgz(t, map[string]string{"instructions/tone.md": body}), nil); resp.StatusCode != 201 {
			t.Fatalf("push %d: %d %s", i, resp.StatusCode, out)
		}
	}
	timeout, trials := 30, 2
	req := api.AgentContextSuiteRequest{Version: 2, Checkpoint: "base", Run: []string{"./agent.sh", "--fast"}, Trials: &trials,
		TimeoutSeconds: &timeout, Tasks: []api.AgentContextSuiteTask{{Name: "greet", Prompt: "Greet the user.", Check: []string{"./check.sh"}}}}
	suite, err := st.CreateSuite(ctx, acctID, "support", req)
	if err != nil {
		t.Fatal(err)
	}
	// An apid that can only start agent runs leaves command trials to one
	// with sessions instead of failing them.
	agentOnly := &agentcontexts.SuiteWorker{Store: st, Owner: "w0", StepDelay: -1, Runs: agentcontexts.SuiteAgentRuns{
		Start: func(context.Context, store.SuiteTrialWork, string) (string, error) {
			return "", errors.New("not an agent suite")
		}}}
	if err := agentOnly.Step(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("agent-only worker step on a command suite = %v, want ErrNotFound", err)
	}
	f := newFakeSessions()
	f.checkExit["support@2"] = 1 // the candidate fails its check
	// A busy session before a dispatch only delays the trial.
	f.execRetries = 3
	w := &agentcontexts.SuiteWorker{Store: st, Sessions: f.sessions(t), Owner: "w1", StepDelay: -1}
	drain(t, w)
	got, err := st.Suite(ctx, acctID, "support", suite.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != api.AgentContextSuiteDone || got.Pass == nil || *got.Pass || got.Live.Passed != 2 || got.Candidate.Failed != 2 ||
		got.Live.SuccessRate != 100 || got.Candidate.SuccessRate != 0 {
		t.Fatalf("suite = %+v live %+v candidate %+v", got, got.Live, got.Candidate)
	}
	if len(f.started) != 4 {
		t.Fatalf("sessions started = %d", len(f.started))
	}
	for _, id := range f.started {
		if !f.closed[id] {
			t.Errorf("session %s not closed", id)
		}
	}
	for _, tr := range got.TrialList {
		if tr.SandboxID == "" || tr.RunExitCode == nil || *tr.RunExitCode != 0 || tr.CheckExitCode == nil {
			t.Errorf("trial = %+v", tr)
		}
		files := f.files[tr.SandboxID]
		want := "Be formal.\n"
		if tr.Version == 2 {
			want = "Be friendly.\n"
		}
		if files[".gregale/context/instructions/tone.md"] != want || !strings.Contains(files[".gregale/context/INDEX.md"], "tone.md") ||
			files[".gregale/task.md"] != "Greet the user." {
			t.Errorf("trial %d files = %v", tr.N, files)
		}
	}
	for _, c := range f.commands {
		if c.env["GREGALE_CONTEXT_DIR"] != "/workspace/.gregale/context" || c.env["GREGALE_TASK_PROMPT"] != "Greet the user." ||
			!strings.HasPrefix(c.env["GREGALE_CONTEXT_RUN"], "suite-"+suite.ID+"-") {
			t.Errorf("command env = %v", c.env)
		}
	}
	if len(f.commands) != 8 {
		t.Errorf("commands = %d, want a run and a check per trial", len(f.commands))
	}

	// A session that cannot start ends its trials as errors, and a suite
	// with no results fails.
	failing, err := st.CreateSuite(ctx, acctID, "support", req)
	if err != nil {
		t.Fatal(err)
	}
	f.startErr = errors.New("sandbox_checkpoint_not_found: gone")
	drain(t, w)
	got, err = st.Suite(ctx, acctID, "support", failing.ID)
	if err != nil || got.State != api.AgentContextSuiteFailed || got.ErrorCode != "agent_context_suite_no_results" || got.Live.Errors != 2 ||
		!strings.Contains(got.TrialList[0].Error, "gone") {
		t.Fatalf("failing suite = %+v, %v", got, err)
	}

	// A retryable start leaves the trial for later; cancelling the suite
	// then ends it without a session.
	f.startErr = fmt.Errorf("%w: busy", errRetry)
	cancelled, err := st.CreateSuite(ctx, acctID, "support", req)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CancelSuite(ctx, acctID, "support", cancelled.ID); err != nil {
		t.Fatal(err)
	}
	drain(t, w)
	got, err = st.Suite(ctx, acctID, "support", cancelled.ID)
	if err != nil || got.State != api.AgentContextSuiteCancelled {
		t.Fatalf("cancelled suite = %+v, %v", got, err)
	}
	for _, tr := range got.TrialList {
		if tr.State != api.AgentContextSuiteTrialCancelled {
			t.Errorf("cancelled trial = %+v", tr)
		}
	}
}

// buildSuiteContexts plays agentd and builderd for every pending build of
// the suite's arm contexts.
func buildSuiteContexts(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	for {
		claim, ok, err := st.ClaimBuild(ctx, "agentd-a")
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		revs := []api.AgentContextRevision{{Source: "support", Kind: "package", Package: "support", PackageVersion: 1}}
		if _, _, err := st.ResolveBuild(ctx, claim, "agentd-a", revs, "base@sha256:1"); err != nil {
			t.Fatal(err)
		}
	}
	for {
		img, ok, err := st.ClaimImageBuild(ctx, "builder-a")
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return
		}
		if err := st.FinishImageBuild(ctx, img, "builder-a", store.Image{StorageKey: "src", Bytes: 4096}, store.Image{},
			store.Image{StorageKey: "pkg", Bytes: 1024}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSuiteWorkerHostedAgent(t *testing.T) {
	st, _ := openStoreWithPool(t)
	ctx := context.Background()
	srv := server(t, &agentcontexts.Handler{Store: st})
	base := srv.URL + "/v1/agent-context-packages/support"
	for i, body := range []string{"Be formal.\n", "Be friendly.\n"} {
		url := base + "/versions"
		if i == 0 {
			url += "?live=true"
		}
		if resp, out := do(t, "POST", url, tgz(t, map[string]string{"instructions/tone.md": body}), nil); resp.StatusCode != 201 {
			t.Fatalf("push %d: %d %s", i, resp.StatusCode, out)
		}
	}
	trials := 1
	suite, err := st.CreateSuite(ctx, acctID, "support", api.AgentContextSuiteRequest{Version: 2, Agent: "coder",
		Trials: &trials, Tasks: []api.AgentContextSuiteTask{{Name: "greet", Prompt: "Greet the user."}}})
	if err != nil {
		t.Fatal(err)
	}
	type started struct{ agent, prompt, ref, key string }
	var runs []started
	states := map[string]string{}
	w := &agentcontexts.SuiteWorker{Store: st, Owner: "w1", StepDelay: time.Second, Sessions: newFakeSessions().sessions(t),
		Runs: agentcontexts.SuiteAgentRuns{
			Retry: errRetry,
			Start: func(_ context.Context, t store.SuiteTrialWork, ref string) (string, error) {
				for i, r := range runs {
					if r.key == t.RunKey {
						return fmt.Sprintf("run-%d", i), nil
					}
				}
				runs = append(runs, started{t.Agent, t.Task.Prompt, ref, t.RunKey})
				return fmt.Sprintf("run-%d", len(runs)-1), nil
			},
			Result: func(_ context.Context, _, id string, _ []api.AgentTestExpect) (string, string, error) {
				return states[id], "", nil
			},
			Cancel: func(context.Context, string, string) error { return nil },
		}}
	// The arms' contexts are made and wait for their builds.
	drain(t, w)
	if len(runs) != 0 {
		t.Fatalf("runs started before the contexts built: %v", runs)
	}
	for _, arm := range []string{"live", "candidate"} {
		c, err := st.Context(ctx, acctID, store.SuiteContextName(suite.ID, arm))
		if err != nil || len(c.Sources) != 1 || c.Sources[0].Kind != "package" {
			t.Fatalf("%s context = %+v, %v", arm, c, err)
		}
	}
	// A waiting trial is visited again after the step delay.
	later := func() {
		time.Sleep(1100 * time.Millisecond)
		drain(t, w)
	}
	buildSuiteContexts(t, st)
	later() // the contexts are ready
	later() // the runs start
	if len(runs) != 2 || runs[0].agent != "coder" || runs[0].prompt != "Greet the user." ||
		runs[0].ref != store.SuiteContextName(suite.ID, "live")+"@1" || runs[1].ref != store.SuiteContextName(suite.ID, "candidate")+"@1" ||
		runs[0].key != store.SuiteRunKey(suite.ID, 1) {
		t.Fatalf("runs = %+v", runs)
	}
	states["run-0"], states["run-1"] = api.AgentContextSuiteTrialPassed, api.AgentContextSuiteTrialFailed
	later()
	got, err := st.Suite(ctx, acctID, "support", suite.ID)
	if err != nil || got.State != api.AgentContextSuiteDone || got.Pass == nil || *got.Pass || got.Live.Passed != 1 || got.Candidate.Failed != 1 {
		t.Fatalf("suite = %+v, %v", got, err)
	}
	// The suite's end deletes its contexts.
	for _, arm := range []string{"live", "candidate"} {
		if _, err := st.Context(ctx, acctID, store.SuiteContextName(suite.ID, arm)); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s context after the suite: %v", arm, err)
		}
	}
}

// Amendment 18 — a trial of an agent's own test case takes no context: its
// run gets the package version in its model calls and is judged by the case.
func TestSuiteWorkerAgentCase(t *testing.T) {
	st, _ := openStoreWithPool(t)
	ctx := context.Background()
	st.WithSuiteAgents(func(context.Context, string, string) (store.SuiteAgent, error) {
		return store.SuiteAgent{Version: 3, Cases: []api.AgentTest{{Name: "main", Expect: []api.AgentTestExpect{{Pointer: "/ok"}}}}}, nil
	})
	base := server(t, &agentcontexts.Handler{Store: st}).URL + "/v1/agent-context-packages/support/versions"
	for i, body := range []string{"Be formal.\n", "Be friendly.\n"} {
		url := base
		if i == 0 {
			url += "?live=true"
		}
		if resp, out := do(t, "POST", url, tgz(t, map[string]string{"instructions/tone.md": body}), nil); resp.StatusCode != 201 {
			t.Fatalf("push %d: %d %s", i, resp.StatusCode, out)
		}
	}
	trials := 1
	suite, err := st.CreateSuite(ctx, acctID, "support", api.AgentContextSuiteRequest{Version: 2, Agent: "coder", Trials: &trials})
	if err != nil {
		t.Fatal(err)
	}
	var versions []int
	w := &agentcontexts.SuiteWorker{Store: st, Owner: "w1", StepDelay: -1, Sessions: newFakeSessions().sessions(t),
		Runs: agentcontexts.SuiteAgentRuns{
			Retry: errRetry,
			Start: func(_ context.Context, t store.SuiteTrialWork, ref string) (string, error) {
				if ref != "" || t.Case == nil || t.Case.Name != "main" || t.AgentVersion != 3 || t.Package != "support" {
					return "", fmt.Errorf("started %+v with context %q", t, ref)
				}
				versions = append(versions, t.Version)
				return fmt.Sprintf("run-v%d", t.Version), nil
			},
			Result: func(_ context.Context, _, id string, expect []api.AgentTestExpect) (string, string, error) {
				if len(expect) != 1 {
					return "", "", errors.New("the case's expectations are lost")
				}
				if id == "run-v2" {
					return api.AgentContextSuiteTrialFailed, "/ok is missing", nil
				}
				return api.AgentContextSuiteTrialPassed, "", nil
			},
			Cancel: func(context.Context, string, string) error { return nil },
		}}
	drain(t, w)
	got, err := st.Suite(ctx, acctID, "support", suite.ID)
	if err != nil || len(versions) != 2 || got.State != api.AgentContextSuiteDone || *got.Pass || got.Live.Passed != 1 || got.Candidate.Failed != 1 ||
		got.TrialList[1].Error != "/ok is missing" || got.TrialList[1].AgentRunID != "run-v2" {
		t.Fatalf("suite = %+v, %v; versions %v", got, err, versions)
	}
}
