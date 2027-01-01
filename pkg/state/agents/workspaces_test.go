package agents_test

// adr: 20261223080000 — a follow-up run takes over a finished run's
// workspace, tenant, version and taint, and nothing after it expired.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestContinueRun(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	account := uuid.NewString()
	exec(`INSERT INTO accounts (id, plan) VALUES ($1, 'hobby')`, account)
	version := spec()
	version.KeepWorkspace = true
	for _, name := range []string{"triage", "other"} {
		if _, v, err := s.CreateAgent(ctx, account, name, "", version, 10); err != nil || !v.KeepWorkspace {
			t.Fatalf("version %+v %v", v, err)
		}
	}
	base := agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: roomy}
	digest := strings.Repeat("ab", 32)
	// finish claims the oldest queued run and ends it with a workspace.
	finish := func(w *agents.SavedWorkspace) agents.Claim {
		t.Helper()
		lease := uuid.NewString()
		claim, found, err := s.ClaimRun(ctx, "agentd-1", lease, time.Minute, func(string) int { return 5 })
		if err != nil || !found || !claim.KeepWorkspace {
			t.Fatalf("claim %+v %v %v", claim, found, err)
		}
		if err := s.MarkRunning(ctx, claim.RunID, lease, "agents-1", "agent-"+claim.RunID, 1000); err != nil {
			t.Fatal(err)
		}
		if err := s.ReserveWorkspace(ctx, account, claim.RunID, uuid.NewString(), "k/"+claim.RunID); !errors.Is(err, agents.ErrLeaseLost) {
			t.Fatalf("reserved without the lease: %v", err)
		}
		if w.Reason == "" {
			// A lost attempt may have saved its files in the other form.
			for _, key := range []string{"lost/" + claim.RunID, "k/" + claim.RunID} {
				if err := s.ReserveWorkspace(ctx, account, claim.RunID, lease, key); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := s.FinishRun(ctx, account, claim.RunID, lease, agents.Finish{State: agents.StateFailed, Workspace: w}); err != nil {
			t.Fatal(err)
		}
		return claim
	}
	first := base
	first.Inputs = json.RawMessage(`{"pr": 7}`)
	run := admit(t, s, first)

	next := base
	prompt := "now fix the tests"
	next.Prompt, next.ContinueFrom = &prompt, run.ID
	try := func(a agents.Admission) error { _, _, err := s.AdmitRun(ctx, a); return err }
	if err := try(next); !errors.Is(err, agents.ErrNotFinished) {
		t.Fatalf("continued an unfinished run: %v", err)
	}
	exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, calls) VALUES ($1, $2, 1)`, run.ID, account)
	finish(&agents.SavedWorkspace{SHA256: digest, Bytes: 42, Session: true})
	got, err := s.Run(ctx, account, run.ID)
	if err != nil || got.Workspace == nil || !got.Workspace.Kept || got.Workspace.Bytes != 42 || !got.Workspace.Session {
		t.Fatalf("workspace %+v %v", got.Workspace, err)
	}
	// The first run read the web; a new version must not change its follow-up.
	exec(`INSERT INTO agent_run_capability_summaries (run_id, account_id, tainted_at, taint_source) VALUES ($1, $2, now(), 'web_fetch')`, run.ID, account)
	if _, _, err := s.AddVersion(ctx, account, "triage", version, 10); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*agents.Admission){
		"another agent":   func(a *agents.Admission) { a.Agent = "other" },
		"an unknown run":  func(a *agents.Admission) { a.ContinueFrom = uuid.NewString() },
		"not even a UUID": func(a *agents.Admission) { a.ContinueFrom = "x" },
	} {
		a := next
		change(&a)
		if err := try(a); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	second := admit(t, s, next)
	if second.ContinuedFrom != run.ID || second.AgentVersion != 1 || string(second.Inputs) != `{"pr": 7}` || second.Workspace != nil {
		t.Fatalf("follow-up %+v", second)
	}
	if tainted, err := s.RunTainted(ctx, account, second.ID); err != nil || !tainted {
		t.Errorf("the follow-up lost its taint: %v %v", tainted, err)
	}

	// An expired workspace a queued run needs is not deleted, and cannot be
	// continued again.
	exec(`UPDATE agent_run_workspaces SET expires_at=now() - interval '1 hour'`)
	if due, err := s.ExpiredWorkspaces(ctx); err != nil || len(due) != 0 {
		t.Fatalf("deleting a workspace in use: %+v %v", due, err)
	}
	if err := try(next); !errors.Is(err, agents.ErrWorkspaceUnavailable) {
		t.Errorf("continued an expired run: %v", err)
	}
	claim := finish(&agents.SavedWorkspace{Reason: "too_large"})
	if c := claim.Continue; c == nil || *c != (agents.Continuation{FromRunID: run.ID, FromUnsuccessful: true, Key: "k/" + run.ID, SHA256: digest, Bytes: 42, Session: true}) {
		t.Fatalf("claimed continuation %+v", c)
	}
	if got, err := s.Run(ctx, account, second.ID); err != nil || got.Workspace == nil || got.Workspace.Kept || got.Workspace.Reason != "too_large" {
		t.Errorf("refused workspace %+v %v", got.Workspace, err)
	}
	next.ContinueFrom = second.ID
	if err := try(next); !errors.Is(err, agents.ErrWorkspaceUnavailable) {
		t.Errorf("continued a run without a workspace: %v", err)
	}
	due, err := s.ExpiredWorkspaces(ctx)
	if err != nil || len(due) != 1 || due[0] != (agents.ExpiredWorkspace{RunID: run.ID, AccountID: account, Key: "k/" + run.ID}) {
		t.Fatalf("due %+v %v", due, err)
	}
	if err := s.DeleteWorkspace(ctx, run.ID); err != nil {
		t.Fatal(err)
	}

	// Past the plan's count the oldest expires, and only the account's own.
	limit := api.AgentRunWorkspacesKept[api.PlanHobby.PlanIndex()]
	exec(`INSERT INTO agent_run_workspaces (run_id, account_id, status, storage_key, sha256, size_bytes, created_at, expires_at)
		SELECT gen_random_uuid(), a, 'kept', 'k', $3, 1, now() - make_interval(mins=>i), now() + interval '1 day'
		  FROM generate_series(1, $4::int) i, unnest(ARRAY[$1::uuid, $2::uuid]) a`, account, uuid.NewString(), digest, limit)
	admit(t, s, base)
	finish(&agents.SavedWorkspace{SHA256: digest, Bytes: 1})
	var mine, theirs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE account_id=$1), count(*) FILTER (WHERE account_id<>$1)
		FROM agent_run_workspaces WHERE status='kept' AND expires_at > now()`, account).Scan(&mine, &theirs); err != nil || mine != limit || theirs != limit {
		t.Errorf("kept %d and %d of %d: %v", mine, theirs, limit, err)
	}
}

// A follow-up run needs no GitHub installation: its checkout is in the
// workspace. Its session is one only if a model ever answered.
func TestContinueRunCheckoutAndSession(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	account, prompt, digest := uuid.NewString(), "go on", strings.Repeat("ab", 32)
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (id, plan) VALUES ($1, 'hobby')`, account); err != nil {
		t.Fatal(err)
	}
	version := spec()
	version.KeepWorkspace = true
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", version, 10); err != nil {
		t.Fatal(err)
	}
	from := ""
	// The second run calls a model; the third resumes it and calls none.
	for i, want := range []bool{false, true, true} {
		a := agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: roomy, ContinueFrom: from}
		if from != "" {
			a.Prompt = &prompt
		}
		run := admit(t, s, a)
		if i == 0 {
			if _, err := pool.Exec(ctx, `UPDATE agent_runs SET checkout_repository='o/r', checkout_commit=$2, checkout_installation_id=7 WHERE id=$1`,
				run.ID, strings.Repeat("a", 40)); err != nil {
				t.Fatal(err)
			}
		} else if run.Checkout == nil || run.Checkout.InstallationID != 7 {
			t.Fatalf("run %d lost its checkout: %+v", i, run.Checkout)
		}
		if i == 1 {
			if _, err := pool.Exec(ctx, `INSERT INTO agent_run_ai_spend (run_id, account_id, calls) VALUES ($1, $2, 1)`, run.ID, account); err != nil {
				t.Fatal(err)
			}
		}
		lease := uuid.NewString()
		if _, found, err := s.ClaimRun(ctx, "agentd-1", lease, time.Minute, func(string) int { return 5 }); err != nil || !found {
			t.Fatalf("claim %v %v", found, err)
		}
		if err := s.MarkRunning(ctx, run.ID, lease, "agents-1", "agent-"+run.ID, 1000); err != nil {
			t.Fatal(err)
		}
		if err := s.ReserveWorkspace(ctx, account, run.ID, lease, "k/"+run.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRun(ctx, account, run.ID, lease, agents.Finish{State: agents.StateFailed,
			Workspace: &agents.SavedWorkspace{SHA256: digest, Bytes: 1, Session: true}}); err != nil {
			t.Fatal(err)
		}
		got, err := s.Run(ctx, account, run.ID)
		if err != nil || got.Workspace == nil || got.Workspace.Session != want {
			t.Errorf("run %d: workspace %+v, want session %v: %v", i, got.Workspace, want, err)
		}
		from = run.ID
	}
}

// adr: 20261225190000 — a follow-up goes on from the last run of the same
// version about the same pull request and commit, and otherwise starts afresh.
func TestFollowUpRun(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	account, prompt, commit := uuid.NewString(), "fix the second point too", strings.Repeat("a", 40)
	exec(`INSERT INTO accounts (id, plan) VALUES ($1, 'hobby')`, account)
	exec(`INSERT INTO github_installations (account_id, installation_id) VALUES ($1, 7)`, account)
	version := spec()
	version.KeepWorkspace = true
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", version, 10); err != nil {
		t.Fatal(err)
	}
	ask := func(number int64, commit string) agents.Run {
		t.Helper()
		return admit(t, s, agents.Admission{AccountID: account, Agent: "triage", Trigger: "workflow", Limits: roomy, Prompt: &prompt, FollowUp: true,
			Inputs: json.RawMessage(`{"n":1}`), GitHub: &agents.GitHubTarget{Repository: "Acme/App", Number: number}, Checkout: &agents.Checkout{Repository: "Acme/App", Commit: commit}})
	}
	from := func(run agents.Run) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `SELECT coalesce((SELECT from_run_id::text FROM agent_run_continuations WHERE run_id=$1),'')`, run.ID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	finish := func(run agents.Run) {
		t.Helper()
		lease := uuid.NewString()
		exec(`UPDATE agent_runs SET state='starting', lease_token=$2, lease_expires_at=now()+interval '1 minute', started_at=now() WHERE id=$1`, run.ID, lease)
		if err := s.MarkRunning(ctx, run.ID, lease, "agents-1", "agent-"+run.ID, 1000); err != nil {
			t.Fatal(err)
		}
		if err := s.ReserveWorkspace(ctx, account, run.ID, lease, "k/"+run.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRun(ctx, account, run.ID, lease, agents.Finish{State: agents.StateSucceeded, DeliveriesOff: true,
			Workspace: &agents.SavedWorkspace{SHA256: strings.Repeat("ab", 32), Bytes: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	first := ask(7, commit)
	if got := from(first); got != "" {
		t.Fatalf("the first run continues %s", got)
	}
	if got := from(ask(7, commit)); got != "" {
		t.Fatalf("continued %s, which has not finished", got)
	}
	finish(first)
	second := ask(7, commit)
	if got := from(second); got != first.ID {
		t.Fatalf("follow-up continues %q, want %s", got, first.ID)
	}
	if second.Checkout == nil || second.Checkout.InstallationID != 7 || second.GitHub == nil || string(second.Inputs) == "" {
		t.Fatalf("follow-up %+v", second)
	}
	finish(second)
	if got := from(ask(7, commit)); got != second.ID {
		t.Fatalf("follow-up continues %q, want the newest %s", got, second.ID)
	}
	// adr: 20261229103500 §4 — a run of a mission's task did other work.
	exec(`BEGIN; SET LOCAL session_replication_role = replica;
	 INSERT INTO agent_mission_task_claims (mission_id, number, claim_number, participant_id, participant, claimed_at, run_id, run_budget_millicents)
	 VALUES (gen_random_uuid(), 1, 1, gen_random_uuid(), 'triage', now(), '` + second.ID + `', 1); COMMIT`)
	if got := from(ask(7, commit)); got != first.ID {
		t.Fatalf("follow-up continues %q, want %s, not the mission task's run", got, first.ID)
	}
	for name, run := range map[string]agents.Run{"another pull request": ask(8, commit), "new commits": ask(7, strings.Repeat("b", 40))} {
		if got := from(run); got != "" {
			t.Errorf("%s: continues %s", name, got)
		}
	}
	version.PromptTemplate += " Be brief."
	if _, _, err := s.AddVersion(ctx, account, "triage", version, 10); err != nil {
		t.Fatal(err)
	}
	if got := from(ask(7, commit)); got != "" {
		t.Errorf("a new version continues a run of the old one: %s", got)
	}
}
