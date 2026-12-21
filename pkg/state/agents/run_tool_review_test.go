package agents_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

// A session the run asked to close frees its place under the run's cap at
// once: closed_at waits for agentd to tear the VM down, and the run's next
// open must not be refused meanwhile. The gateway can also find the session
// an opening call admitted, to close one whose answer it lost.
func TestRunToolSessionCapAndLostOpenLookup(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const lease = "66666666-6666-6666-6666-666666666666"
	run := admit(t, s, agents.Admission{})
	caller := agents.RunCaller{AccountID: account, RunID: run.ID, LeaseToken: lease, AgentID: run.AgentID, AgentVersion: run.AgentVersion}
	if _, found, err := s.ClaimRun(ctx, "agentd-1", lease, ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	if err := s.MarkRunning(ctx, run.ID, lease, "node-1", "instance-1", 50_000); err != nil {
		t.Fatal(err)
	}
	open := func(callID string) (agents.Sandbox, error) {
		sb, _, err := s.CreateRunActionSession(ctx, sandboxAdmission(agents.SandboxAdmission{Browser: true, NetworkMode: "web"}), "navigate",
			agents.SandboxActionArgs{URL: "https://example.com/", MaxChars: 4000},
			agents.RunToolCall{Run: caller, CallID: callID, Tool: "gregale_browser"}, 1)
		return sb, err
	}
	first, err := open("call-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := open("call-2"); !errors.Is(err, agents.ErrRunToolSessionsFull) {
		t.Fatalf("an open past the cap = %v", err)
	}
	// What closing a claimed session records: the request, not the end.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET close_requested_at=now() WHERE id=$1`, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := open("call-2"); err != nil {
		t.Fatalf("an open after the first session was asked to close = %v", err)
	}

	if id, err := s.RunSandboxSessionOfCall(ctx, account, run.ID, "call-1"); err != nil || id != first.ID {
		t.Fatalf("the session of call-1 = %q, %v", id, err)
	}
	for name, who := range map[string][3]string{
		"a call that admitted nothing": {account, run.ID, "call-9"},
		"another account":              {lease, run.ID, "call-1"},
		"not an ID":                    {account, "run-1", "call-1"},
	} {
		if id, err := s.RunSandboxSessionOfCall(ctx, who[0], who[1], who[2]); !errors.Is(err, agents.ErrNotFound) || id != "" {
			t.Errorf("%s: %q, %v", name, id, err)
		}
	}
}

// apid admits a call to a tool in approve mode only with the seller's
// approval of that run, tool and arguments.
func TestRunToolCallApproved(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	run := admit(t, s, agents.Admission{})
	other := admit(t, s, agents.Admission{})
	sum := sha256.Sum256([]byte(`{"action":"open"}`))
	args := hex.EncodeToString(sum[:])
	const approval = "88888888-8888-8888-8888-888888888888"
	if _, err := pool.Exec(ctx, `INSERT INTO agent_run_approvals (id, run_id, account_id, tool, arguments_sha256, expires_at)
		VALUES ($1, $2, $3, 'gregale_sandbox', $4, now() + interval '10 minutes')`, approval, run.ID, account, args); err != nil {
		t.Fatal(err)
	}
	approved := func(runID, id, tool string, sums ...string) bool {
		t.Helper()
		ok, err := s.RunToolCallApproved(ctx, account, runID, id, tool, sums)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if approved(run.ID, approval, "gregale_sandbox", args) {
		t.Fatal("an undecided approval let the call through")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_run_approval_decisions (approval_id, account_id, decision) VALUES ($1, $2, 'deny')`,
		approval, account); err != nil {
		t.Fatal(err)
	}
	if approved(run.ID, approval, "gregale_sandbox", args) {
		t.Fatal("a denied approval let the call through")
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_run_approval_decisions SET decision='approve' WHERE approval_id=$1`, approval); err != nil {
		t.Fatal(err)
	}
	if !approved(run.ID, approval, "gregale_sandbox", "0000", args) {
		t.Fatal("the approved call was refused")
	}
	for name, ok := range map[string]bool{
		"another run":       approved(other.ID, approval, "gregale_sandbox", args),
		"another tool":      approved(run.ID, approval, "gregale_browser", args),
		"other arguments":   approved(run.ID, approval, "gregale_sandbox", "0000"),
		"no arguments":      approved(run.ID, approval, "gregale_sandbox"),
		"an approval no ID": approved(run.ID, "nope", "gregale_sandbox", args),
	} {
		if ok {
			t.Errorf("%s: let the call through", name)
		}
	}
}
