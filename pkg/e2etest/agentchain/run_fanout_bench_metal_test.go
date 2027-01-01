//go:build metal

// adr: 20261224162000 — measures best-of-N with a real model: each task runs
// as an escalation that passes on what failed and as one that does not. Their
// first tries are the single runs to compare with. It reports and asserts
// nothing about who wins.
package agentchain_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

// benchTask is one line of FAAS_E2E_FANOUT_BENCH_TASKS. Test is the visible
// half of the task's tests; the other half never reaches the platform.
type benchTask struct {
	Name, File, Prompt, Test string
}

// A benchmark fan-out has benchCount tries. A try and the test after it may
// each take benchTimeoutSec.
const (
	benchCount      = 3
	benchTimeoutSec = 600
)

// benchTry is one candidate, with the file it wrote, for scoring later.
// SolutionError says why Solution could not be read; do not score such a try
// as a wrong answer.
type benchTry struct {
	Task, Retry, RunID, State, Verdict, Reason, Detail, Solution, SolutionError string
	Rep, Try                                                                    int
	SpendMillicents, ModelCalls                                                 int64
	Seconds                                                                     float64
}

func TestMetalFanoutBenchmark(t *testing.T) {
	keyFile, origin := os.Getenv("FAAS_E2E_ANTHROPIC_KEY_FILE"), os.Getenv("FAAS_E2E_ANTHROPIC_ORIGIN")
	tasksFile, outFile, model := os.Getenv("FAAS_E2E_FANOUT_BENCH_TASKS"), os.Getenv("FAAS_E2E_FANOUT_BENCH_OUT"), os.Getenv("FAAS_E2E_FANOUT_BENCH_MODEL")
	if keyFile == "" || tasksFile == "" || outFile == "" || model == "" {
		t.Skip("set FAAS_E2E_ANTHROPIC_KEY_FILE and FAAS_E2E_FANOUT_BENCH_{TASKS,OUT,MODEL}; this spends money")
	}
	read := func(path string) string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(raw))
	}
	key := read(keyFile)
	number := func(name string, fallback int64) int64 {
		value := os.Getenv(name)
		if value == "" {
			return fallback
		}
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 1 {
			t.Fatalf("%s=%q is not a whole number above 0", name, value)
		}
		return n
	}
	reps, firstRep := int(number("FAAS_E2E_FANOUT_BENCH_REPS", 1)), int(number("FAAS_E2E_FANOUT_BENCH_FIRST_REP", 1))
	budget, until := number("FAAS_E2E_FANOUT_BENCH_BUDGET_MILLICENTS", 100_000), time.Now().Add(time.Duration(number("FAAS_E2E_FANOUT_BENCH_MINUTES", 20))*time.Minute)
	runBudget := number("FAAS_E2E_FANOUT_BENCH_RUN_MILLICENTS", 20_000)
	parallel := number("FAAS_E2E_FANOUT_BENCH_PARALLEL", 5)
	purse := newBenchPurse(budget, benchCount*runBudget)
	if purse.each > budget {
		t.Fatalf("a fan-out may spend %d millicents, more than the budget of %d", purse.each, budget)
	}
	var tasks []benchTask
	for _, line := range strings.Split(read(tasksFile), "\n") {
		var task benchTask
		if err := json.Unmarshal([]byte(line), &task); err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task)
	}

	ctx := context.Background()
	// Managed settings fix the model and keep the preset's own command.
	settings, err := json.Marshal(map[string]any{"model": model, "env": map[string]string{"ANTHROPIC_MODEL": model, "ANTHROPIC_SMALL_FAST_MODEL": model}})
	if err != nil {
		t.Fatal(err)
	}
	c := startWorkspaceChain(t, map[string]string{"etc/claude-code/managed-settings.json": string(settings)})
	releaseFlag(t, ctx, c.pool, platformflags.AgentRunFanout)
	if _, err := state.NewPgStore(c.pool).UpsertRuntimeConfig(ctx, state.RuntimeConfigUpdate{
		Key: runtimeconfig.KeySandboxNodeMinFreeDiskGB, Scope: state.RuntimeConfigScopeGlobal, DesiredValue: json.RawMessage("0"),
		ApplyMode: state.RuntimeConfigApplyHot, Reason: "fan-out benchmark on a small test host"}); err != nil {
		t.Fatal(err)
	}
	var integration api.OutboundIntegrationOffer
	if origin == "" {
		origin = "https://api.anthropic.com"
	}
	c.client.do(http.MethodPost, "/v1/outbound/integrations", api.CreateOutboundIntegrationRequest{Name: "bench", Origin: origin,
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}, AIProvider: "anthropic"}, &integration)
	c.client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/credential", api.PutOutboundCredentialRequest{Authorization: key}, nil)
	c.client.do(http.MethodPost, "/v1/agents", api.CreateAgentRequest{Name: "coder", AgentVersionSpec: api.AgentVersionSpec{
		Harness: api.AgentHarness{Preset: "claude-code"}, PromptTemplate: "{{prompt}}", TimeoutSec: benchTimeoutSec,
		Integrations: map[string]string{"anthropic": integration.ID}, AIBudgetMillicents: runBudget,
		KeepWorkspace: true}}, nil)

	out, err := os.OpenFile(outFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	type job struct {
		benchTask
		retry string
		rep   int
	}
	jobs := make(chan job)
	var mu sync.Mutex
	var workers sync.WaitGroup
	for range parallel {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for j := range jobs {
				tries, err := benchRun(ctx, c, j.benchTask, j.retry, purse.each)
				if err != nil {
					t.Errorf("%s rep %d %s: %v", j.Name, j.rep, j.retry, err)
				}
				purse.settle(tries, err)
				for _, try := range tries {
					try.Rep = j.rep
					line, err := json.Marshal(try)
					if err != nil {
						t.Error(err)
						continue
					}
					mu.Lock()
					_, err = out.Write(append(line, '\n'))
					mu.Unlock()
					if err != nil {
						t.Error(err)
					}
					t.Logf("%s rep %d %s try %d: %s %s (%s), %d millicents, %d calls, %.0f s", try.Task, try.Rep, try.Retry, try.Try,
						try.State, try.Verdict, try.Reason, try.SpendMillicents, try.ModelCalls, try.Seconds)
				}
			}
		}()
	}
	// Both arms of a task run close together, so neither gets a better hour.
queue:
	for rep := firstRep; rep < firstRep+reps; rep++ {
		for _, task := range tasks {
			for _, retry := range []string{api.AgentFanoutRetryFeedback, api.AgentFanoutRetryFresh} {
				if !purse.reserve() || time.Now().After(until) {
					t.Logf("stopped before rep %d of %s (%s)", rep, task.Name, retry)
					break queue
				}
				jobs <- job{task, retry, rep}
			}
		}
	}
	close(jobs)
	workers.Wait()
	t.Logf("spent at most %d millicents", purse.spent)
}

// benchPurse keeps the benchmark inside its budget: every fan-out in flight
// counts with the most it may spend, each.
type benchPurse struct {
	mu                         sync.Mutex
	settled                    *sync.Cond
	budget, each, spent, going int64
}

func newBenchPurse(budget, each int64) *benchPurse {
	p := &benchPurse{budget: budget, each: each}
	p.settled = sync.NewCond(&p.mu)
	return p
}

// reserve waits until the budget covers one more fan-out. It is false when it
// cannot any more.
func (p *benchPurse) reserve() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.spent+(p.going+1)*p.each > p.budget {
		if p.going == 0 {
			return false
		}
		p.settled.Wait()
	}
	p.going++
	return true
}

// settle counts what a fan-out spent: all it was allowed to when reading it
// failed.
func (p *benchPurse) settle(tries []benchTry, err error) {
	var spent int64
	for _, try := range tries {
		spent += try.SpendMillicents
	}
	if err != nil {
		spent = p.each
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.spent += spent
	p.going--
	p.settled.Broadcast()
}

// benchRun runs one escalation and reads what each try wrote. With an error it
// returns the tries that had ended.
func benchRun(ctx context.Context, c workspaceChain, task benchTask, retry string, budget int64) ([]benchTry, error) {
	var run api.AgentRun
	if err := c.client.ask(http.MethodPost, "/v1/agents/coder/runs", api.CreateAgentRunRequest{Prompt: &task.Prompt, Fanout: &api.AgentFanout{
		Count: benchCount, Pick: api.AgentFanoutPickEscalate, Retry: retry, Test: task.Test, AIBudgetMillicents: budget}}, &run); err != nil {
		return nil, err
	}
	var failed error
	// Every try and its test may use the whole timeout; the rest is for queues.
	for deadline := time.Now().Add(2*benchCount*benchTimeoutSec*time.Second + 15*time.Minute); failed == nil && run.FinishedAt == nil; time.Sleep(2 * time.Second) {
		err := c.client.ask(http.MethodGet, "/v1/agent-runs/"+run.ID, nil, &run)
		if err == nil && run.FinishedAt == nil && time.Now().After(deadline) {
			err = fmt.Errorf("run %s is still %s", run.ID, run.State)
		}
		if err != nil {
			failed = errors.Join(err, c.client.ask(http.MethodDelete, "/v1/agent-runs/"+run.ID, nil, nil))
		}
	}
	if run.Fanout == nil {
		return nil, errors.Join(failed, fmt.Errorf("run %s has no fan-out", run.ID))
	}
	var tries []benchTry
	for i, candidate := range run.Fanout.Candidates {
		if failed != nil && candidate.Verdict == "" {
			continue // it was still going when the fan-out was given up
		}
		try := benchTry{Task: task.Name, Retry: retry, Try: i + 1, RunID: candidate.RunID, State: candidate.State, Verdict: candidate.Verdict,
			Reason: candidate.Reason, SpendMillicents: candidate.ModelSpendMillicents}
		if err := c.readTry(ctx, &try, "work/"+task.File); err != nil {
			failed = errors.Join(failed, fmt.Errorf("try %d: %w", i+1, err))
		}
		tries = append(tries, try)
	}
	return tries, failed
}

// readTry adds what the try's own run knows, and the file it wrote.
func (c workspaceChain) readTry(ctx context.Context, try *benchTry, file string) error {
	try.SolutionError = "the run could not be read"
	var run api.AgentRun
	if err := c.client.ask(http.MethodGet, "/v1/agent-runs/"+try.RunID, nil, &run); err != nil {
		return err
	}
	if run.Usage != nil {
		try.ModelCalls = run.Usage.ModelCalls
	}
	if run.FinishedAt != nil {
		try.Seconds = run.FinishedAt.Sub(run.QueuedAt).Seconds()
	}
	try.Solution, try.SolutionError = c.solution(ctx, run, file)
	if run.State == "succeeded" {
		return nil
	}
	if run.Outcome != nil {
		try.Detail = run.Outcome.Message + "\n"
	}
	var outputs api.AgentRunOutputs
	if err := c.client.ask(http.MethodGet, "/v1/agent-runs/"+try.RunID+"/outputs", nil, &outputs); err != nil {
		return err
	}
	try.Detail += outputs.LogTail[max(0, len(outputs.LogTail)-1500):]
	return nil
}

// solution is the file the run left in its workspace, or why it cannot be
// read. A run that wrote no such file has neither.
func (c workspaceChain) solution(ctx context.Context, run api.AgentRun, file string) (content, problem string) {
	if run.Workspace == nil {
		return "", "no workspace was kept"
	}
	if run.Workspace.Status != api.AgentRunWorkspaceKept {
		return "", "workspace " + run.Workspace.Status + ": " + run.Workspace.Reason
	}
	var accountID string
	if err := c.pool.QueryRow(ctx, `SELECT account_id::text FROM agent_runs WHERE id = $1::uuid`, run.ID).Scan(&accountID); err != nil {
		return "", err.Error()
	}
	content, err := workspaceFile(filepath.Join(c.storageRoot, agentrunproto.WorkspaceImageKey(accountID, run.ID)), file)
	if err != nil && !errors.Is(err, errNotWritten) {
		return "", err.Error()
	}
	return content, ""
}

// ask sends a request, and sends it again while a busy host answers 503. The
// key keeps a repeated POST from starting a second run.
func (c apiClient) ask(method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}
	key := rand.Text()
	send := func() (again bool, err error) {
		req, err := http.NewRequest(method, c.base+path, bytes.NewReader(payload))
		if err != nil {
			return false, err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Content-Type", "application/json")
		if method == http.MethodPost {
			req.Header.Set("Idempotency-Key", key)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return true, err
		}
		defer func() { _ = res.Body.Close() }()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			return true, err
		}
		if res.StatusCode >= 300 {
			return res.StatusCode == http.StatusServiceUnavailable, fmt.Errorf("%s %s = %d %s", method, path, res.StatusCode, raw)
		}
		if out == nil {
			return false, nil
		}
		return false, json.Unmarshal(raw, out)
	}
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(5 * time.Second) {
		again, err := send()
		if err == nil || !again || time.Now().After(deadline) {
			return err
		}
		c.t.Logf("will ask again: %v", err)
	}
}

// errNotWritten: the workspace is fine and has no such file.
var errNotWritten = errors.New("the run wrote no such file")

// workspaceFile reads one file of a stored workspace.
func workspaceFile(image, name string) (string, error) {
	raw, err := os.ReadFile(image)
	if err != nil {
		return "", err
	}
	if len(raw) < agentrunproto.InputHeaderBytes {
		return "", errors.New("short image")
	}
	archive, err := gzip.NewReader(bytes.NewReader(raw[agentrunproto.InputHeaderBytes:]))
	if err != nil {
		return "", err
	}
	archive.Multistream(false)
	for files := tar.NewReader(archive); ; {
		hdr, err := files.Next()
		if errors.Is(err, io.EOF) {
			return "", errNotWritten
		}
		if err != nil {
			return "", err
		}
		if filepath.Clean(hdr.Name) == name {
			content, err := io.ReadAll(io.LimitReader(files, 1<<20))
			return string(content), err
		}
	}
}
