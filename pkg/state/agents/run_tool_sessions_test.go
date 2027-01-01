package agents_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// The sessions a run drives through the gateway (ADR-20261027090016
// amendment 4, rollout step 5): a session is linked to the run that opened
// it, within the plan's AgentRunToolSessionsMax; only that run acts on it
// and reads its actions; and it ends with the run.
func TestRunToolSessions(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const lease, otherLease = "66666666-6666-6666-6666-666666666666", "77777777-7777-7777-7777-777777777777"
	run := admit(t, s, agents.Admission{})
	other := admit(t, s, agents.Admission{})
	caller := agents.RunCaller{AccountID: account, RunID: run.ID, LeaseToken: lease, AgentID: run.AgentID, AgentVersion: run.AgentVersion}
	stranger := agents.RunCaller{AccountID: account, RunID: other.ID, LeaseToken: otherLease, AgentID: other.AgentID, AgentVersion: other.AgentVersion}
	admission := func() agents.SandboxAdmission {
		return sandboxAdmission(agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	}
	navigate := agents.SandboxActionArgs{URL: "https://example.com/", MaxChars: 4000}
	open := func(c agents.RunCaller, callID string, maxSessions int) (agents.Sandbox, bool, error) {
		return s.CreateRunActionSession(ctx, admission(), "navigate", navigate,
			agents.RunToolCall{Run: c, CallID: callID, Tool: "gregale_browser"}, maxSessions)
	}
	count := func(table string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// A queued run has no lease: nothing is admitted.
	if _, _, err := open(caller, "call-1", 2); !errors.Is(err, agents.ErrRunNotRunning) || count("sandbox_sessions") != 0 {
		t.Fatalf("a queued run's open = %v, with %d sessions", err, count("sandbox_sessions"))
	}
	if claim, found, err := s.ClaimRun(ctx, "agentd-1", lease, ttl, maxLive(5)); err != nil || !found || claim.RunID != run.ID {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
	if err := s.MarkRunning(ctx, run.ID, lease, "node-1", "instance-1", 50_000); err != nil {
		t.Fatal(err)
	}
	stolen := caller
	stolen.LeaseToken = otherLease
	if _, _, err := open(stolen, "call-1", 2); !errors.Is(err, agents.ErrRunNotRunning) || count("sandbox_sessions") != 0 ||
		count("sandbox_actions") != 0 {
		t.Fatalf("an open under another lease = %v, with %d sessions", err, count("sandbox_sessions"))
	}

	// open admits the session, its link and its first action together; a
	// retried open finds them.
	first, existing, err := open(caller, "call-1", 2)
	if err != nil || existing || first.ID == "" {
		t.Fatalf("open = %+v, %v, %v", first, existing, err)
	}
	again, existing, err := open(caller, "call-1", 2)
	if err != nil || !existing || again.ID != first.ID || count("sandbox_sessions") != 1 || count("sandbox_actions") != 1 {
		t.Fatalf("a retried open = %+v, %v, %v; %d sessions, %d actions", again, existing, err, count("sandbox_sessions"),
			count("sandbox_actions"))
	}
	if tool, err := s.RunSandboxSessionTool(ctx, account, run.ID, first.ID); err != nil || tool != "gregale_browser" {
		t.Fatalf("the session's tool = %q, %v", tool, err)
	}
	if th, err := s.BrowserSessionThread(ctx, account, first.ID); err != nil || !th.RunOpened {
		t.Fatalf("the session's thread = %+v, %v; want it marked as a run's", th, err)
	}
	plain := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	// A session without actions has no thread to read.
	if th, err := s.BrowserSessionThread(ctx, account, plain.ID); !errors.Is(err, agents.ErrNotFound) || th.RunOpened {
		t.Fatalf("an ordinary session's thread = %+v, %v", th, err)
	}

	// The plan's cap counts the run's open sessions; a retry of an
	// admitted open is not refused by it.
	second, _, err := open(caller, "call-2", 2)
	if err != nil || second.ID == first.ID {
		t.Fatalf("a second open = %+v, %v", second, err)
	}
	room := func(callID string, limit int) error {
		return s.RunToolSessionRoom(ctx, account, agents.RunToolCall{Run: caller, CallID: callID, Tool: "gregale_browser"}, limit)
	}
	if err := room("call-3", 2); !errors.Is(err, agents.ErrRunToolSessionsFull) {
		t.Fatalf("room for a third session = %v", err)
	}
	if err := errors.Join(room("call-3", 3), room("call-2", 2)); err != nil {
		t.Fatalf("room under the cap, or for a retry = %v", err)
	}
	if _, _, err := open(caller, "call-3", 2); !errors.Is(err, agents.ErrRunToolSessionsFull) || count("sandbox_sessions") != 3 {
		t.Fatalf("an open past the cap = %v, with %d sessions", err, count("sandbox_sessions"))
	}
	if again, existing, err := open(caller, "call-2", 2); err != nil || !existing || again.ID != second.ID {
		t.Fatalf("a retried open at the cap = %+v, %v, %v", again, existing, err)
	}

	// No ID a run sends names a session it did not open.
	for name, who := range map[string][3]string{
		"another run":         {account, other.ID, first.ID},
		"another account":     {lease, run.ID, first.ID},
		"an ordinary session": {account, run.ID, plain.ID},
		"not an ID":           {account, run.ID, "sb-1"},
		"no session":          {account, run.ID, ""},
	} {
		if _, err := s.RunSandboxSessionTool(ctx, who[0], who[1], who[2]); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s: the session's tool = %v", name, err)
		}
		if _, _, err := s.RunSandboxAction(ctx, who[0], who[1], who[2], 1); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s reads the action: %v", name, err)
		}
	}
	for name, c := range map[string]struct {
		run     agents.RunCaller
		session string
	}{"another run": {stranger, first.ID}, "an ordinary session": {caller, plain.ID}} {
		if _, _, err := s.CreateRunSandboxAction(ctx, c.run, c.session, "snapshot", agents.SandboxActionArgs{MaxChars: 4000}, "call-9", 500); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s acts on the session: %v", name, err)
		}
	}
	if count("sandbox_actions") != 2 {
		t.Fatalf("a refused action was recorded: %d actions", count("sandbox_actions"))
	}

	// The run's own action is the session's next; a retried call finds it.
	click, existing, err := s.CreateRunSandboxAction(ctx, caller, first.ID, "click", agents.SandboxActionArgs{Ref: 7, MaxChars: 4000}, "call-4", 500)
	if err != nil || existing || click.Seq != 2 {
		t.Fatalf("an action = %+v, %v, %v", click, existing, err)
	}
	retried, existing, err := s.CreateRunSandboxAction(ctx, caller, first.ID, "click", agents.SandboxActionArgs{Ref: 7, MaxChars: 4000}, "call-4", 500)
	if err != nil || !existing || retried.ID != click.ID || count("sandbox_actions") != 3 {
		t.Fatalf("a retried action = %+v, %v, %v", retried, existing, err)
	}
	if _, _, err := s.CreateRunSandboxAction(ctx, caller, first.ID, "snapshot", agents.SandboxActionArgs{MaxChars: 4000}, "call-5", 2); !errors.Is(err, agents.ErrSandboxActionsFull) {
		t.Fatalf("an action past the session's cap = %v", err)
	}

	// The action is read while it runs, and once it ends.
	if end, done, err := s.RunSandboxAction(ctx, account, run.ID, first.ID, 1); err != nil || done || end.Kind != "navigate" || end.ExitCode != nil {
		t.Fatalf("a pending action = %+v, %v, %v", end, done, err)
	}
	if _, _, err := s.RunSandboxAction(ctx, account, run.ID, first.ID, 9); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("an action the session does not have = %v", err)
	}
	claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5))
	if err != nil || !found || claim.ID != first.ID {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
	next, err := s.NextSandboxActions(ctx, []string{first.ID})
	if err != nil || len(next) != 1 || next[0].Seq != 1 || next[0].Args.URL != navigate.URL {
		t.Fatalf("next actions = %+v, %v", next, err)
	}
	if ok, err := s.StartSandboxAction(ctx, next[0].ID, "tok"); err != nil || !ok {
		t.Fatalf("start = %v, %v", ok, err)
	}
	code := 0
	if err := s.FinishSandboxAction(ctx, next[0].ID, "tok", &code, []byte(`{"title":"Example"}`), agents.SandboxActionKept{}); err != nil {
		t.Fatal(err)
	}
	end, done, err := s.RunSandboxAction(ctx, account, run.ID, first.ID, 1)
	if err != nil || !done || end.ExitCode == nil || *end.ExitCode != 0 || string(end.Output) != `{"title":"Example"}` {
		t.Fatalf("an ended action = %+v, %v, %v", end, done, err)
	}
	// A run's action answers its call, not a thread: nothing is listed for
	// delivery into one.
	if ends, err := s.UndeliveredSandboxActions(ctx, 10); err != nil || len(ends) != 0 {
		t.Fatalf("a run's action is listed for a thread: %+v, %v", ends, err)
	}

	// A closed session frees its place under the cap.
	if _, err := s.CloseSandbox(ctx, account, second.ID); err != nil {
		t.Fatal(err)
	}
	third, _, err := open(caller, "call-6", 2)
	if err != nil || third.ID == "" {
		t.Fatalf("an open after a close = %+v, %v", third, err)
	}

	// The run's sessions end with it: the queued one closes, the claimed
	// one is asked to, and the pending action reads as done with the reason.
	if closed, asked, err := s.CloseEndedRunSandboxSessions(ctx); err != nil || closed != 0 || asked != 0 {
		t.Fatalf("a running run's sessions: closed %d, asked %d, %v", closed, asked, err)
	}
	if _, err := s.CancelRun(ctx, account, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := open(caller, "call-7", 9); !errors.Is(err, agents.ErrRunNotRunning) {
		t.Fatalf("a cancelled run's open = %v", err)
	}
	// Nor does it record an action on a session it still holds.
	before := count("sandbox_actions")
	if _, _, err := s.CreateRunSandboxAction(ctx, caller, third.ID, "snapshot", agents.SandboxActionArgs{MaxChars: 4000}, "call-8", 500); !errors.Is(err, agents.ErrRunNotRunning) ||
		count("sandbox_actions") != before {
		t.Fatalf("a cancelled run's action = %v, %d actions (was %d)", err, count("sandbox_actions"), before)
	}
	if closed, asked, err := s.CloseEndedRunSandboxSessions(ctx); err != nil || closed != 1 || asked != 1 {
		t.Fatalf("a cancelled run's sessions: closed %d, asked %d, %v", closed, asked, err)
	}
	if end, done, err := s.RunSandboxAction(ctx, account, run.ID, third.ID, 1); err != nil || !done || end.ExitCode != nil ||
		end.OutcomeCode != "run_ended" {
		t.Fatalf("the closed session's action = %+v, %v, %v", end, done, err)
	}
	if sb, err := s.Sandbox(ctx, account, plain.ID); err != nil || sb.State != agents.SandboxQueued {
		t.Fatalf("a session no run opened = %+v, %v", sb, err)
	}
}

// A run's gregale_sandbox session is an exec session: its first action is
// the workspace listing, agentd claims it as one, and the link names the
// tool, so no other tool of the run drives it.
func TestRunToolExecSession(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const lease = "66666666-6666-6666-6666-666666666666"
	run := admit(t, s, agents.Admission{})
	if _, found, err := s.ClaimRun(ctx, "agentd-1", lease, ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	if err := s.MarkRunning(ctx, run.ID, lease, "node-1", "instance-1", 50_000); err != nil {
		t.Fatal(err)
	}
	caller := agents.RunCaller{AccountID: account, RunID: run.ID, LeaseToken: lease, AgentID: run.AgentID, AgentVersion: run.AgentVersion}
	list := agents.SandboxActionArgs{Exec: &api.SandboxExecAction{}}
	open := func(callID, tool string) (agents.Sandbox, error) {
		sb, _, err := s.CreateRunActionSession(ctx, sandboxAdmission(agents.SandboxAdmission{}), api.SandboxExecActionFileList, list,
			agents.RunToolCall{Run: caller, CallID: callID, Tool: tool}, 4)
		return sb, err
	}
	// The link's tool is one of the catalog's session tools; a refused
	// link leaves no session behind.
	if _, err := open("call-0", "web_fetch"); err == nil {
		t.Fatal("a session was linked to a tool that opens none")
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_sessions`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a refused link left %d sessions, %v", n, err)
	}

	sb, err := open("call-1", "gregale_sandbox")
	if err != nil {
		t.Fatal(err)
	}
	if tool, err := s.RunSandboxSessionTool(ctx, account, run.ID, sb.ID); err != nil || tool != "gregale_sandbox" {
		t.Fatalf("the session's tool = %q, %v", tool, err)
	}
	if th, err := s.BrowserSessionThread(ctx, account, sb.ID); err != nil || !th.Exec || !th.RunOpened || th.Browser {
		t.Fatalf("the session's thread = %+v, %v", th, err)
	}
	claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5))
	if err != nil || !found || claim.ID != sb.ID || !claim.Exec {
		t.Fatalf("claim = %+v, %v, %v; want an exec session", claim, found, err)
	}
	exec := agents.SandboxActionArgs{Exec: &api.SandboxExecAction{Shell: "echo hi", TimeoutS: 30}}
	action, existing, err := s.CreateRunSandboxAction(ctx, caller, sb.ID, api.SandboxExecActionExec, exec, "call-2", 500)
	if err != nil || existing || action.Seq != 2 {
		t.Fatalf("an exec = %+v, %v, %v", action, existing, err)
	}
	code := 0
	for range 2 {
		next, err := s.NextSandboxActions(ctx, []string{sb.ID})
		if err != nil || len(next) != 1 {
			t.Fatalf("next actions = %+v, %v", next, err)
		}
		if ok, err := s.StartSandboxAction(ctx, next[0].ID, "tok"); err != nil || !ok {
			t.Fatalf("start = %v, %v", ok, err)
		}
		answer := `{"entries":[]}`
		if next[0].Seq == 2 {
			answer = `{"exit_code":0,"wall_time_ms":5,"stdout":"hi\n","stderr":""}`
			if next[0].Args.Exec == nil || next[0].Args.Exec.Shell != "echo hi" || next[0].Args.Exec.TimeoutS != 30 {
				t.Fatalf("the exec agentd runs = %+v", next[0].Args.Exec)
			}
		}
		if err := s.FinishSandboxAction(ctx, next[0].ID, "tok", &code, []byte(answer), agents.SandboxActionKept{}); err != nil {
			t.Fatal(err)
		}
	}
	end, done, err := s.RunSandboxAction(ctx, account, run.ID, sb.ID, 2)
	if err != nil || !done || end.Kind != api.SandboxExecActionExec || end.ExitCode == nil || !strings.Contains(string(end.Output), `"stdout":"hi\n"`) {
		t.Fatalf("the exec's end = %+v, %v, %v", end, done, err)
	}
}
