// adr: 20261207200000 §1 — a gregale_sandbox call is answered when its session
// ends without an agentd to end its action.
package agents_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestEndedSessionsAnswerTheirOpenCalls(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const endpoint = "77777777-7777-7777-7777-777777777777"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO managed_realtime_endpoints VALUES ($1)`, endpoint)
	var job string
	if err := pool.QueryRow(ctx, `INSERT INTO jobs (account_id) VALUES ($1) RETURNING id::text`, account).Scan(&job); err != nil {
		t.Fatal(err)
	}
	open := func(name string, a agents.SandboxAdmission) string {
		t.Helper()
		sb, _, err := s.CreateExecSession(ctx, sandboxAdmission(a),
			agents.SandboxTaskCall{EndpointID: endpoint, ThreadID: "thread-x", ToolCallID: name, IssuedAt: time.Now().UTC()})
		if err != nil {
			t.Fatalf("open %s: %v", name, err)
		}
		return sb.ID
	}
	answers := func() map[string]string {
		t.Helper()
		if _, _, _, err := s.ExpireSandboxLeases(ctx); err != nil {
			t.Fatal(err)
		}
		ends, err := s.UndeliveredSandboxActions(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, end := range ends {
			if end.ExitCode != nil || len(end.Output) != 0 {
				t.Errorf("%s ended with a result: %+v", end.Call.ToolCallID, end)
			}
			out[end.Call.ToolCallID] = end.SessionState + " " + end.OutcomeCode
		}
		return out
	}
	open("image", agents.SandboxAdmission{Preset: "image", ImageRef: "ghcr.io/acme/broken:1", ImageJobID: job})
	late := open("late", agents.SandboxAdmission{})
	closed := open("closed", agents.SandboxAdmission{})
	open("waiting", agents.SandboxAdmission{})
	if got := answers(); len(got) != 0 {
		t.Fatalf("answered live sessions: %v", got)
	}
	exec(`UPDATE jobs SET image_materialization_status='failed', image_materialization_error='manifest unknown' WHERE id=$1`, job)
	exec(`UPDATE sandbox_sessions SET expires_at=now()-interval '1 second' WHERE id=$1`, late)
	exec(`UPDATE sandbox_sessions SET state='closed', outcome_code='closed', closed_at=now() WHERE id=$1`, closed)
	got := answers()
	want := map[string]string{"image": "failed image_unavailable", "late": "expired lifetime", "closed": "closed closed"}
	if len(got) != len(want) {
		t.Fatalf("answered %v, want %v", got, want)
	}
	for call, end := range want {
		if got[call] != end {
			t.Errorf("%s = %q, want %q", call, got[call], end)
		}
	}
	// A second pass ends nothing again.
	before := slices.Sorted(func(yield func(string) bool) {
		for call := range answers() {
			if !yield(call) {
				return
			}
		}
	})
	if !slices.Equal(before, []string{"closed", "image", "late"}) {
		t.Fatalf("after another pass: %v", before)
	}
}
