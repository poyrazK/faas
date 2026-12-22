//go:build sandbox_node && !no_pg

package agents_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/workflowcode"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

// Exercise the wire contract across Node process restarts, Go job admission,
// the durable worker and Postgres. The input archive, model and compute
// transport are local fixtures. Never execute a command supplied by the client.
// Build sdk/node first or point GREGALE_WORKFLOW_TEST_SDK at its workflows.js.
func TestNodeSandboxToolWorkflow(t *testing.T) {
	for _, stop := range []bool{false, true} {
		name := "complete"
		if stop {
			name = "cancel-parent"
		}
		t.Run(name, func(t *testing.T) { nodeSandboxWorkflow(t, stop) })
	}
}

func nodeSandboxWorkflow(t *testing.T, stop bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	pool, store, input := workflowJobFixture(t, "running")
	runID := input.WorkflowRunID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sql := func(query string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, query, args...); must(err) }
	sql(`ALTER TABLE workflow_runs ADD COLUMN current_step text;
 CREATE TABLE customer_operations(workflow_run_id uuid, record jsonb);
 CREATE TABLE workflow_steps(run_id uuid, step_name text,status text, input jsonb, output jsonb, started_at timestamptz, finished_at timestamptz)`)
	acct := state.Account{ID: account, Plan: api.PlanPro}
	issuer, err := sandboxtoken.NewIssuer(bytes.Repeat([]byte{7}, 32))
	must(err)
	h := &sandboxes.Handler{Store: store, Jobs: store, Tokens: issuer, Log: slog.Default(),
		Audit:      func(context.Context, string, string, map[string]any) {},
		JobAccount: func(context.Context, string) (state.Account, error) { return acct, nil },
	}
	dir := t.TempDir()
	const repo = "acme/shop"
	ref := strings.Repeat("a", 40)
	const root = "acme-shop-aaaaaaa"
	testCode := "require('node:assert/strict').equal(2 + 2, 4)"
	if stop {
		testCode = "require('node:fs').writeFileSync('started','ready');setInterval(()=>{},1000)"
	}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	must(tw.WriteHeader(&tar.Header{Name: root + "/check.test.js", Mode: 0644, Size: int64(len(testCode))}))
	_, err = io.WriteString(tw, testCode)
	must(err)
	must(tw.Close())
	must(gz.Close())
	h.OpenCheckout = func(_ context.Context, _ state.Account, r api.SandboxCheckoutRequest, _ int64) (sandboxes.CheckoutArchive, *api.Problem) {
		if r.Repository != repo || r.Ref != ref {
			t.Errorf("wrong checkout %v", r)
		}
		return sandboxes.CheckoutArchive{Body: io.NopCloser(bytes.NewReader(archive.Bytes())), Repository: repo, Ref: ref,
			Receipt: func() (string, bool) { return ref, false }}, nil
	}
	h.PublishCheckout = func(_ context.Context, _, _, path string, body io.Reader) error {
		if !filepath.IsLocal(path) {
			return fmt.Errorf("wrong checkout root %q", path)
		}
		fs, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer fs.Close()
		return workspacearchive.Extract(body, fs, 1<<20, 10)
	}
	mux := http.NewServeMux()
	control := func(fn func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer local-test-only" {
				http.Error(w, "invalid fixture token", 401)
				return
			}
			fn(w, r, acct)
		}
	}
	mux.HandleFunc("POST /v1/sandbox-jobs", control(h.CreateJob))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}", control(h.GetJob))
	// There is deliberately no cancel endpoint: stopping the parent must be enough.
	const handle = "c0000000000000001"
	var starts atomic.Int32
	verifier := sandboxtoken.NewVerifier(issuer.PublicKey())
	guest, shutdown := context.WithCancel(ctx)
	defer shutdown()
	exited := make(chan error, 1)
	mux.HandleFunc("POST /v1/sandboxes/{id}/exec", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Cmd []string }
		claims, err := verifier.Verify(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), time.Now())
		if err != nil || claims.AccountID != account || claims.SandboxID != r.PathValue("id") || json.NewDecoder(r.Body).Decode(&body) != nil ||
			!slices.Equal(body.Cmd, []string{"node", "--test", "check.test.js"}) || starts.Add(1) != 1 {
			t.Error("unexpected dispatch")
			http.Error(w, "invalid dispatch", 400)
			return
		}
		// Run only the fixed test fixture, in-process test runner mode so that
		// terminating it cannot orphan a child process.
		command := exec.CommandContext(guest, "node", "--test", "--test-isolation=none", "check.test.js")
		command.Dir = filepath.Join(dir, root)
		command.Env = []string{"PATH=" + os.Getenv("PATH")}
		if err := command.Start(); err != nil {
			t.Error(err)
			http.Error(w, "start", 500)
			return
		}
		go func() { exited <- command.Wait() }()
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecResult{Handle: handle})
	})
	mux.HandleFunc("GET /v1/sandboxes/{id}/exec/{handle}", func(w http.ResponseWriter, r *http.Request) {
		if stop || r.PathValue("handle") != handle {
			t.Error("unexpected poll")
			http.Error(w, "poll", 400)
			return
		}
		select {
		case err := <-exited:
			if err != nil {
				t.Error(err)
			}
		case <-ctx.Done():
			t.Error(ctx.Err())
			return
		}
		zero := 0
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: handle, ExitCode: &zero}})
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	h.JobClient = api.NewClient(server.URL, "").SetCompletionCache(nil)
	sdk := os.Getenv("GREGALE_WORKFLOW_TEST_SDK")
	if sdk == "" {
		sdk = "../../../sdk/node/dist/workflows.js"
	}
	var rows []workflowcode.Row
	var jobID string
	for invocation := 1; invocation <= 12; invocation++ {
		journal, err := workflowcode.BuildJournal(rows)
		must(err)
		request, err := json.Marshal(workflowcode.Request{Protocol: api.WorkflowCodeProtocol, Workflow: "check", RunID: runID, Invocation: invocation, Journal: journal.Sent(time.Now())})
		must(err)
		cmd := exec.CommandContext(ctx, "node", "testdata/sandbox-agent.mjs", sdk, server.URL)
		cmd.Stdin = bytes.NewReader(request)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		output, err := cmd.Output()
		if err != nil {
			t.Fatalf("entry invocation %d: %v %s", invocation, err, stderr.String())
		}
		var res workflowcode.Response
		must(json.Unmarshal(output, &res))
		plan, err := workflowcode.Validate(journal, res, workflowcode.DefaultLimits(time.Hour, api.WorkflowRetrySpec{MaxAttempts: 1}))
		must(err)
		if plan.Result.Status == workflowcode.ResultFailed {
			t.Fatal(plan.Result.Error)
		}
		if plan.Result.Status == workflowcode.ResultSucceeded {
			var id string
			must(json.Unmarshal(plan.Result.Output, &id))
			if stop || jobID == "" || id != jobID || starts.Load() != 1 {
				t.Fatalf("invalid workflow output %q, starts %d", id, starts.Load())
			}
			t.Logf("one job, verified receipt, %d invocations, %d journal entries", invocation, len(rows))
			return
		}
		for _, op := range plan.Ops {
			row := workflowcode.Row{Name: op.Name, Input: workflowcode.EncodeDescriptor(op.Descriptor), Status: workflowcode.RowSucceeded, Attempt: op.Attempt, Output: op.Output}
			if op.Kind == workflowcode.KindStep {
				if op.Status != workflowcode.EntrySucceeded {
					t.Fatalf("%s failed: %s", op.Name, op.Error)
				}
			} else if op.Kind == workflowcode.KindEvent {
				jobID = strings.TrimPrefix(op.Event, "sandbox.job.")
				job, err := store.SandboxJob(ctx, account, jobID)
				must(err)
				if job.Request.WorkflowRunID != runID || job.State != api.SandboxJobQueued {
					t.Fatalf("unexpected job %s", job.State)
				}
				sql("INSERT INTO workflow_steps(run_id,step_name,status,input) VALUES ($1,$2,'pending',$3)", runID, op.Name, row.Input)
				pg := state.NewPgStore(pool)
				wait := func() *state.WorkflowEvent {
					event, timedOut, _, err := pg.ParkWorkflowCodeEvent(ctx, runID, op.Name, op.Event, op.Descriptor.Timeout())
					must(err)
					if timedOut {
						t.Fatal("completion timed out")
					}
					return event
				}
				if wait() != nil {
					t.Fatal("premature event")
				}
				const lease = "lease"
				claim, found, err := store.ClaimSandbox(ctx, "local", lease, 2*time.Minute, func(string) int { return 5 })
				must(err)
				if !found || claim.ID != job.SandboxID {
					t.Fatal("missing claim")
				}
				must(store.MarkSandboxPlaced(ctx, claim.ID, lease, "node-a", "instance"))
				must(store.MarkSandboxReady(ctx, claim.ID, lease, "node-a", "instance"))
				step := func() {
					t.Helper()
					// Move only the retry horizon. Claims, leases and checkpoints are real.
					sql("UPDATE sandbox_jobs SET next_at=now() WHERE id=$1", jobID)
					must(h.ProcessJob(ctx))
					job, err = store.SandboxJob(ctx, account, jobID)
					must(err)
					t.Logf("worker checkpoint %s cancel=%v", job.State, job.CancelRequested)
				}
				step() // checkout
				step() // dispatch
				if job.State != api.SandboxJobRunning || starts.Load() != 1 {
					t.Fatalf("dispatch %s: %+v", job.State, job.Progress.Problem)
				}
				if stop {
					for {
						if _, err := os.Stat(filepath.Join(dir, root, "started")); err == nil {
							break
						}
						select {
						case err := <-exited:
							t.Fatalf("command ended early %v", err)
						case <-ctx.Done():
							t.Fatal(ctx.Err())
						case <-time.After(10 * time.Millisecond):
						}
					}
					// Write the terminal state directly. The public cancellation route
					// and the agentd VM shutdown path require a separate live check.
					sql("UPDATE workflow_runs SET status='failed' WHERE id=$1", runID)
				}
				step() // observe exit or notice the parent stopped
				if job.State != api.SandboxJobClosing || job.CancelRequested != stop {
					t.Fatalf("closing %s cancellation %t", job.State, job.CancelRequested)
				}
				step() // request session close
				owner, err := store.RenewSandbox(ctx, claim.ID, lease, time.Minute, time.Now())
				must(err)
				if !owner.CloseRequested {
					t.Fatal("worker did not request cleanup")
				}
				shutdown()
				if stop {
					select {
					case err := <-exited:
						if err == nil {
							t.Fatal("expected interrupted command")
						}
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
				}
				must(store.FinishSandbox(ctx, claim.ID, lease, agents.SandboxClosed, "closed", ""))
				step() // commit terminal state and signal an active parent only
				var count int
				var status string
				must(pool.QueryRow(ctx, "SELECT status,(SELECT count(*) FROM workflow_events WHERE run_id=$1) FROM workflow_runs WHERE id=$1", runID).Scan(&status, &count))
				if stop {
					if status != "failed" || job.State != api.SandboxJobCancelled || count != 0 {
						t.Fatalf("stopped parent %s, job %s, events %d", status, job.State, count)
					}
					return
				}
				if status != "pending" || job.State != api.SandboxJobSucceeded || count != 1 {
					t.Fatalf("active parent %s, job %s, events %d", status, job.State, count)
				}
				event := wait()
				if event == nil || event.EventName != op.Event {
					t.Fatal("missing completion")
				}
				row.Output = event.Payload
				op.Descriptor.EventID = event.ID
				row.Input = workflowcode.EncodeDescriptor(op.Descriptor)
			} else {
				t.Fatalf("unexpected operation %s", op.Kind)
			}
			rows = append(rows, row)
		}
	}
	t.Fatal("agent did not finish")
}
