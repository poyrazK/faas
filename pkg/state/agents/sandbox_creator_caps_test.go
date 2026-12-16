// adr: 20261213183141 §1–§2 — an agent connection holds at most its cap of
// open sessions, a keyless run at most its own across the run's tokens; a
// closed session frees its place, and other keys are not counted.
package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	runTokenA     = "bbbbbbbb-0000-0000-0000-000000000001"
	runTokenB     = "bbbbbbbb-0000-0000-0000-000000000002"
	otherRunToken = "bbbbbbbb-0000-0000-0000-000000000003"
)

func wantCap(t *testing.T, err error, limit string, max, observed int) {
	t.Helper()
	var le *agents.LimitError
	if !errors.As(err, &le) || le.Limit != limit || le.Max != max || le.Observed != observed {
		t.Fatalf("err = %v, want %s %d/%d", err, limit, observed, max)
	}
}

func TestSandboxCreatorCaps(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO api_keys (id, account_id, org_id, scopes, label) VALUES
		($1, $3, $3, '{agent,sandboxes:write}', NULL), ($2, $3, $3, '{agent,sandboxes:write}', NULL)`,
		agentKey, plainKey, account); err != nil {
		t.Fatal(err)
	}
	keyCaps := agents.CreatorCaps{Enforce: true, KeyMax: 2}
	first := admitSandbox(t, s, agents.SandboxAdmission{CreatedByKeyID: agentKey, Caps: keyCaps})
	admitSandbox(t, s, agents.SandboxAdmission{CreatedByKeyID: agentKey, Caps: keyCaps})
	// Another key's sessions and a signed-in one count against nothing here.
	admitSandbox(t, s, agents.SandboxAdmission{CreatedByKeyID: plainKey, Caps: keyCaps})
	admitSandbox(t, s, agents.SandboxAdmission{})
	_, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{CreatedByKeyID: agentKey, Caps: keyCaps}))
	wantCap(t, err, agents.LimitAgentConnectionSandboxes, 2, 3)
	if _, err := s.CloseSandbox(ctx, account, first.ID); err != nil {
		t.Fatal(err)
	}
	admitSandbox(t, s, agents.SandboxAdmission{CreatedByKeyID: agentKey, Caps: keyCaps})

	// A keyless run: tokens A and B are one run; its cap spans both.
	runCaps := func(token string, run ...string) agents.CreatorCaps {
		return agents.CreatorCaps{Enforce: true, KeyMax: 10, RunTokenID: token, RunTokenIDs: run, RunMax: 1}
	}
	viaA := admitSandbox(t, s, agents.SandboxAdmission{CreatedByKeyID: plainKey, Caps: runCaps(runTokenA, runTokenA, runTokenB)})
	if got, _ := s.Sandbox(ctx, account, viaA.ID); got.CreatedByKeyID != plainKey {
		t.Fatalf("creator = %q", got.CreatedByKeyID)
	}
	_, err = s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{CreatedByKeyID: plainKey, Caps: runCaps(runTokenB, runTokenA, runTokenB)}))
	wantCap(t, err, agents.LimitKeylessRunSandboxes, 1, 2)
	// Another run of the same connection has its own place.
	admitSandbox(t, s, agents.SandboxAdmission{CreatedByKeyID: plainKey, Caps: runCaps(otherRunToken, otherRunToken)})
	var recorded int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_sessions WHERE created_by_run_token_id IS NOT NULL`).Scan(&recorded); err != nil || recorded != 2 {
		t.Fatalf("sessions recording a run token = %d, %v; want 2", recorded, err)
	}
}
