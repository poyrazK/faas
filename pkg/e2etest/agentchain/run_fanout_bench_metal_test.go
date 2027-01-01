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
	"sync/atomic"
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

// benchTry is one candidate, with the file it wrote, for scoring later.
type benchTry struct {
	Task, Retry, RunID, State, Verdict, Reason, Detail, Solution string
	Rep, Try                                                     int
	SpendMillicents, ModelCalls                                  int64
	Seconds                                                      float64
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
		n, err := strconv.ParseInt(os.Getenv(name), 10, 64)
		if err != nil {
			return fallback
		}
		return n
	}
	reps, firstRep := int(number("FAAS_E2E_FANOUT_BENCH_REPS", 1)), int(number("FAAS_E2E_FANOUT_BENCH_FIRST_REP", 1))
	budget, until := number("FAAS_E2E_FANOUT_BENCH_BUDGET_MILLICENTS", 100_000), time.Now().Add(time.Duration(number("FAAS_E2E_FANOUT_BENCH_MINUTES", 20))*time.Minute)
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
		Harness: api.AgentHarness{Preset: "claude-code"}, PromptTemplate: "{{prompt}}", TimeoutSec: 600,
		Integrations: map[string]string{"anthropic": integration.ID}, AIBudgetMillicents: number("FAAS_E2E_FANOUT_BENCH_RUN_MILLICENTS", 20_000),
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
	var spent atomic.Int64
	var mu sync.Mutex
	var workers sync.WaitGroup
	for range number("FAAS_E2E_FANOUT_BENCH_PARALLEL", 5) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for j := range jobs {
				for _, try := range benchRun(ctx, t, c, j.benchTask, j.retry) {
					try.Rep = j.rep
					spent.Add(try.SpendMillicents)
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
	// A failed request ends its worker; without this the queue would wait for
	// one forever.
	gone := make(chan struct{})
	go func() { workers.Wait(); close(gone) }()
	// Both arms of a task run close together, so neither gets a better hour.
queue:
	for rep := firstRep; rep < firstRep+reps; rep++ {
		for _, task := range tasks {
			for _, retry := range []string{api.AgentFanoutRetryFeedback, api.AgentFanoutRetryFresh} {
				if spent.Load() >= budget || time.Now().After(until) {
					t.Logf("stopped before rep %d of %s (%s)", rep, task.Name, retry)
					break queue
				}
				select {
				case jobs <- job{task, retry, rep}:
				case <-gone:
					t.Fatal("every worker stopped")
				}
			}
		}
	}
	close(jobs)
	workers.Wait()
	t.Logf("spent %d millicents", spent.Load())
}

// benchRun runs one escalation and reads what each try wrote.
func benchRun(ctx context.Context, t *testing.T, c workspaceChain, task benchTask, retry string) []benchTry {
	var run api.AgentRun
	c.client.do(http.MethodPost, "/v1/agents/coder/runs", api.CreateAgentRunRequest{Prompt: &task.Prompt,
		Fanout: &api.AgentFanout{Count: 3, Pick: api.AgentFanoutPickEscalate, Retry: retry, Test: task.Test}}, &run)
	for deadline := time.Now().Add(40 * time.Minute); run.FinishedAt == nil; time.Sleep(2 * time.Second) {
		if time.Now().After(deadline) {
			t.Errorf("%s: run %s is still %s", task.Name, run.ID, run.State)
			return nil
		}
		c.client.getRun(run.ID, &run)
	}
	var tries []benchTry
	for i, candidate := range run.Fanout.Candidates {
		var member api.AgentRun
		c.client.getRun(candidate.RunID, &member)
		try := benchTry{Task: task.Name, Retry: retry, Try: i + 1, RunID: candidate.RunID, State: candidate.State, Verdict: candidate.Verdict,
			Reason: candidate.Reason, SpendMillicents: candidate.ModelSpendMillicents}
		if member.Usage != nil {
			try.ModelCalls = member.Usage.ModelCalls
		}
		if member.State != "succeeded" {
			log := c.client.outputs(candidate.RunID).LogTail
			if member.Outcome != nil {
				try.Detail = member.Outcome.Message + "\n"
			}
			try.Detail += log[max(0, len(log)-1500):]
			t.Logf("%s try %d: %s", task.Name, i+1, try.Detail)
		}
		if member.FinishedAt != nil {
			try.Seconds = member.FinishedAt.Sub(member.QueuedAt).Seconds()
		}
		if member.Workspace != nil && member.Workspace.Status == api.AgentRunWorkspaceKept {
			solution, err := workspaceFile(storedWorkspace(ctx, t, c.pool, c.storageRoot, candidate.RunID), "work/"+task.File)
			if err != nil {
				t.Logf("%s try %d left no %s: %v", task.Name, i+1, task.File, err)
			}
			try.Solution = solution
		}
		tries = append(tries, try)
	}
	return tries
}

// getRun reads a run, and asks again while a busy host answers 503.
func (c apiClient) getRun(id string, out *api.AgentRun) {
	c.t.Helper()
	get := func() error {
		req, err := http.NewRequest(http.MethodGet, c.base+"/v1/agent-runs/"+id, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = res.Body.Close() }()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			return err
		}
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("%d %s", res.StatusCode, raw)
		}
		return json.Unmarshal(raw, out)
	}
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(5 * time.Second) {
		err := get()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("read run %s: %v", id, err)
		}
		c.t.Logf("read run %s, will ask again: %v", id, err)
	}
}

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
			return "", os.ErrNotExist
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
