package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// A run's gateway tool call (ADR-20261027090016 amendment 4): the policy is
// read, and a task linked, only while the run is running under the caller's
// lease; a retried call finds its task.
func TestRunToolCalls(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const lease, otherLease = "66666666-6666-6666-6666-666666666666", "77777777-7777-7777-7777-777777777777"
	run := admit(t, s, agents.Admission{})
	caller := agents.RunCaller{AccountID: account, RunID: run.ID, LeaseToken: lease, AgentID: run.AgentID, AgentVersion: run.AgentVersion}
	task := &agents.SandboxTask{Kind: agents.SandboxTaskBrowse, URL: "https://example.com/", MaxChars: 500}
	admission := func() agents.SandboxAdmission {
		return sandboxAdmission(agents.SandboxAdmission{Browser: true, NetworkMode: "web", Task: task})
	}
	call := agents.RunToolCall{Run: caller, CallID: "call-1", Tool: "gregale_browse"}
	sessions := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_sessions`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// A queued run has no lease: nothing is read and nothing admitted.
	if _, ok, err := s.RunCapabilityPolicy(ctx, caller); err != nil || ok {
		t.Fatalf("a queued run's policy = %v, %v", ok, err)
	}
	if _, _, err := s.CreateRunSandboxTask(ctx, admission(), call); !errors.Is(err, agents.ErrRunNotRunning) || sessions() != 0 {
		t.Fatalf("a queued run's call = %v, with %d sessions", err, sessions())
	}

	if _, found, err := s.ClaimRun(ctx, "agentd-1", lease, ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	if err := s.MarkRunning(ctx, run.ID, lease, "node-1", "instance-1", 50_000); err != nil {
		t.Fatal(err)
	}
	if policy, ok, err := s.RunCapabilityPolicy(ctx, caller); err != nil || !ok || policy != nil {
		t.Fatalf("a running run without a policy = %+v, %v, %v", policy, ok, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_versions SET capability_policy = $1 WHERE agent_id = $2 AND version = $3`,
		`{"tools":[{"name":"gregale_browse","mode":"allow"}]}`, run.AgentID, run.AgentVersion); err != nil {
		t.Fatal(err)
	}
	if policy, ok, err := s.RunCapabilityPolicy(ctx, caller); err != nil || !ok || !policy.Lists("gregale_browse") ||
		policy.Mode("gregale_browse") != api.AgentCapabilityAllow {
		t.Fatalf("a running run's policy = %+v, %v, %v", policy, ok, err)
	}

	// Every claim of the identity must match the run.
	for name, wrong := range map[string]agents.RunCaller{
		"another lease":   {AccountID: account, RunID: run.ID, LeaseToken: otherLease, AgentID: run.AgentID, AgentVersion: run.AgentVersion},
		"another account": {AccountID: otherLease, RunID: run.ID, LeaseToken: lease, AgentID: run.AgentID, AgentVersion: run.AgentVersion},
		"another agent":   {AccountID: account, RunID: run.ID, LeaseToken: lease, AgentID: otherLease, AgentVersion: run.AgentVersion},
		"another version": {AccountID: account, RunID: run.ID, LeaseToken: lease, AgentID: run.AgentID, AgentVersion: run.AgentVersion + 1},
		"a tenant":        {AccountID: account, RunID: run.ID, LeaseToken: lease, TenantID: otherLease, AgentID: run.AgentID, AgentVersion: run.AgentVersion},
		"no lease":        {AccountID: account, RunID: run.ID, AgentID: run.AgentID, AgentVersion: run.AgentVersion},
	} {
		if _, ok, err := s.RunCapabilityPolicy(ctx, wrong); err != nil || ok {
			t.Errorf("%s reads the policy: %v, %v", name, ok, err)
		}
	}
	stolen := call
	stolen.Run.LeaseToken = otherLease
	if _, _, err := s.CreateRunSandboxTask(ctx, admission(), stolen); !errors.Is(err, agents.ErrRunNotRunning) || sessions() != 0 {
		t.Fatalf("a call under another lease = %v, with %d sessions", err, sessions())
	}

	sb, existing, err := s.CreateRunSandboxTask(ctx, admission(), call)
	if err != nil || existing || sb.ID == "" {
		t.Fatalf("create = %+v, %v, %v", sb, existing, err)
	}
	again, existing, err := s.CreateRunSandboxTask(ctx, admission(), call)
	if err != nil || !existing || again.ID != sb.ID || sessions() != 1 {
		t.Fatalf("a retried call = %+v, %v, %v; want %s and one session", again, existing, err, sb.ID)
	}
	second := call
	second.CallID = "call-2"
	other, existing, err := s.CreateRunSandboxTask(ctx, admission(), second)
	if err != nil || existing || other.ID == sb.ID {
		t.Fatalf("a second call = %+v, %v, %v", other, existing, err)
	}
	// A run's task answers its call, not a thread: nothing is listed for
	// delivery into one.
	if ends, err := s.UndeliveredSandboxTasks(ctx, 10); err != nil || len(ends) != 0 {
		t.Fatalf("a run's task is listed for a thread: %+v, %v", ends, err)
	}
	for name, bad := range map[string]agents.RunToolCall{
		"no call ID":      {Run: caller, Tool: "gregale_browse"},
		"no tool":         {Run: caller, CallID: "call-3"},
		"an unknown tool": {Run: caller, CallID: "call-3", Tool: "gregale_sleep"},
	} {
		if _, _, err := s.CreateRunSandboxTask(ctx, admission(), bad); err == nil {
			t.Errorf("a call with %s was admitted", name)
		}
	}

	// A cancelled run admits nothing more, but a retry of a call it made
	// still finds its task.
	if _, err := s.CancelRun(ctx, account, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.RunCapabilityPolicy(ctx, caller); err != nil || ok {
		t.Fatalf("a cancelled run's policy = %v, %v", ok, err)
	}
	third := call
	third.CallID = "call-3"
	if _, _, err := s.CreateRunSandboxTask(ctx, admission(), third); !errors.Is(err, agents.ErrRunNotRunning) || sessions() != 2 {
		t.Fatalf("a cancelled run's call = %v, with %d sessions", err, sessions())
	}
	if again, existing, err := s.CreateRunSandboxTask(ctx, admission(), call); err != nil || !existing || again.ID != sb.ID {
		t.Fatalf("a cancelled run's retried call = %+v, %v, %v", again, existing, err)
	}
}

// A run reads only the tasks its own calls admitted, and its sessions end
// with it (ADR-20261027090016 amendment 4, "Sessions a run opens").
func TestRunSandboxTaskEndsWithItsRun(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	const lease = "66666666-6666-6666-6666-666666666666"
	run := admit(t, s, agents.Admission{})
	other := admit(t, s, agents.Admission{})
	if claim, found, err := s.ClaimRun(ctx, "agentd-1", lease, ttl, maxLive(5)); err != nil || !found || claim.RunID != run.ID {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
	if err := s.MarkRunning(ctx, run.ID, lease, "node-1", "instance-1", 50_000); err != nil {
		t.Fatal(err)
	}
	caller := agents.RunCaller{AccountID: account, RunID: run.ID, LeaseToken: lease, AgentID: run.AgentID, AgentVersion: run.AgentVersion}
	task := &agents.SandboxTask{Kind: agents.SandboxTaskBrowse, URL: "https://example.com/", MaxChars: 500}
	open := func(callID string) agents.Sandbox {
		t.Helper()
		sb, _, err := s.CreateRunSandboxTask(ctx, sandboxAdmission(agents.SandboxAdmission{Browser: true, NetworkMode: "web", Task: task}),
			agents.RunToolCall{Run: caller, CallID: callID, Tool: "gregale_browse"})
		if err != nil {
			t.Fatal(err)
		}
		return sb
	}
	first := open("call-1")
	plain := admitSandbox(t, s, agents.SandboxAdmission{})

	queued, err := s.RunSandboxTask(ctx, account, run.ID, first.ID)
	if err != nil || queued.Ended() || queued.URL != task.URL {
		t.Fatalf("a queued task = %+v, %v", queued, err)
	}
	for name, read := range map[string][3]string{
		"another run":         {account, other.ID, first.ID},
		"another account":     {lease, run.ID, first.ID},
		"an ordinary session": {account, run.ID, plain.ID},
		"no session":          {account, run.ID, ""},
	} {
		if _, err := s.RunSandboxTask(ctx, read[0], read[1], read[2]); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s reads the task: %v", name, err)
		}
	}

	if claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5)); err != nil || !found || claim.ID != first.ID {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
	if err := s.RecordSandboxTaskResult(ctx, first.ID, "tok", 0, []byte(`{"title":"Example"}`)); err != nil {
		t.Fatal(err)
	}
	if live, err := s.RunSandboxTask(ctx, account, run.ID, first.ID); err != nil || live.Ended() {
		t.Fatalf("a live task = %+v, %v", live, err)
	}
	if err := s.FinishSandbox(ctx, first.ID, "tok", "closed", "task_done", ""); err != nil {
		t.Fatal(err)
	}
	ended, err := s.RunSandboxTask(ctx, account, run.ID, first.ID)
	if err != nil || !ended.Ended() || ended.ExitCode == nil || *ended.ExitCode != 0 || string(ended.Output) != `{"title":"Example"}` ||
		ended.OutcomeCode != "task_done" {
		t.Fatalf("an ended task = %+v, %v", ended, err)
	}

	// While the run is running, its sessions are left alone.
	held, waiting := open("call-2"), open("call-3")
	if claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok-2", ttl, maxLive(5)); err != nil || !found || claim.ID != plain.ID {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
	if claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok-3", ttl, maxLive(5)); err != nil || !found || claim.ID != held.ID {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
	if closed, asked, err := s.CloseEndedRunSandboxSessions(ctx); err != nil || closed != 0 || asked != 0 {
		t.Fatalf("a running run's sessions: closed %d, asked %d, %v", closed, asked, err)
	}

	// Once the run is asked to cancel, the queued one closes and the
	// claimed one is asked to; sessions no run opened are not touched.
	if _, err := s.CancelRun(ctx, account, run.ID); err != nil {
		t.Fatal(err)
	}
	if closed, asked, err := s.CloseEndedRunSandboxSessions(ctx); err != nil || closed != 1 || asked != 1 {
		t.Fatalf("a cancelled run's sessions: closed %d, asked %d, %v", closed, asked, err)
	}
	if sb, err := s.Sandbox(ctx, account, waiting.ID); err != nil || sb.State != agents.SandboxClosed {
		t.Fatalf("the queued session = %+v, %v", sb, err)
	}
	if res, err := s.RunSandboxTask(ctx, account, run.ID, waiting.ID); err != nil || !res.Ended() || res.OutcomeCode != "run_ended" {
		t.Fatalf("the queued session's task = %+v, %v", res, err)
	}
	renewed, err := s.RenewSandbox(ctx, held.ID, "tok-3", ttl, time.Now())
	if err != nil || !renewed.CloseRequested || renewed.CloseCode != "run_ended" {
		t.Fatalf("the claimed session's lease = %+v, %v", renewed, err)
	}
	if renewed, err := s.RenewSandbox(ctx, plain.ID, "tok-2", ttl, time.Now()); err != nil || renewed.CloseRequested {
		t.Fatalf("an ordinary session's lease = %+v, %v", renewed, err)
	}
	if closed, asked, err := s.CloseEndedRunSandboxSessions(ctx); err != nil || closed != 0 || asked != 0 {
		t.Fatalf("a second pass: closed %d, asked %d, %v", closed, asked, err)
	}
}
