// adr: 20261207200000 §2 — a gregale_sandbox session opens with a workspace
// listing as its first action, which marks its thread as an exec session,
// and records exec and file actions with their fields; the table refuses
// any other kind.
package agents_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestExecSessions(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const endpoint = "77777777-7777-7777-7777-777777777777"
	if _, err := pool.Exec(ctx, `INSERT INTO managed_realtime_endpoints VALUES ($1)`, endpoint); err != nil {
		t.Fatal(err)
	}
	call := agents.SandboxTaskCall{EndpointID: endpoint, ThreadID: "thread-x", ToolCallID: "call_open", IssuedAt: time.Now().UTC()}
	if _, _, err := s.CreateExecSession(ctx, sandboxAdmission(agents.SandboxAdmission{Browser: true}), call); err == nil {
		t.Fatal("a browser session opened as an exec session")
	}
	plain := sandboxAdmission(agents.SandboxAdmission{})
	sb, existing, err := s.CreateExecSession(ctx, plain, call)
	if err != nil || existing {
		t.Fatalf("open = %+v, %v, %v", sb, existing, err)
	}
	if again, existing, err := s.CreateExecSession(ctx, plain, call); err != nil || !existing || again.ID != sb.ID {
		t.Fatalf("a retried open = %+v, %v, %v", again, existing, err)
	}
	if th, err := s.BrowserSessionThread(ctx, account, sb.ID); err != nil || th.ThreadID != "thread-x" || th.Actions != 1 ||
		!th.Exec || th.Browser || th.Desktop {
		t.Fatalf("thread = %+v, %v", th, err)
	}
	claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5))
	if err != nil || !found || claim.ID != sb.ID || !claim.Exec {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
	next, err := s.NextSandboxActions(ctx, []string{sb.ID})
	if err != nil || len(next) != 1 || next[0].Kind != api.SandboxExecActionFileList || next[0].Args.Exec == nil {
		t.Fatalf("first = %+v, %v", next, err)
	}
	code := 0
	if ok, err := s.StartSandboxAction(ctx, next[0].ID, "tok"); err != nil || !ok {
		t.Fatalf("start = %v, %v", ok, err)
	}
	if err := s.FinishSandboxAction(ctx, next[0].ID, "tok", &code, []byte(`{"entries":[]}`), agents.SandboxScreenshot{}); err != nil {
		t.Fatal(err)
	}
	for i, step := range []struct {
		kind string
		exec api.SandboxExecAction
	}{
		{api.SandboxExecActionExec, api.SandboxExecAction{Argv: []string{"go", "test"}, Workdir: "/workspace/app", Env: map[string]string{"CI": "1"}, TimeoutS: 60}},
		{api.SandboxExecActionFileWrite, api.SandboxExecAction{Path: "a/b.txt", Content: []byte{0, 1, 2}, Mode: 0o644}},
		{api.SandboxExecActionFileRead, api.SandboxExecAction{Path: "a/b.txt"}},
	} {
		call.ToolCallID = "call_" + step.kind
		exec := step.exec
		if _, _, err := s.CreateSandboxAction(ctx, account, sb.ID, step.kind, agents.SandboxActionArgs{Exec: &exec}, call); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		next, err := s.NextSandboxActions(ctx, []string{sb.ID})
		if err != nil || len(next) != 1 || next[0].Kind != step.kind || next[0].Args.Exec == nil || !reflect.DeepEqual(*next[0].Args.Exec, step.exec) {
			t.Fatalf("step %d = %+v, %v", i, next, err)
		}
		if ok, err := s.StartSandboxAction(ctx, next[0].ID, "tok"); err != nil || !ok {
			t.Fatalf("step %d start = %v, %v", i, ok, err)
		}
		if err := s.FinishSandboxAction(ctx, next[0].ID, "tok", &code, []byte(`{}`), agents.SandboxScreenshot{}); err != nil {
			t.Fatal(err)
		}
		// An exec action's env values leave the row as it ends.
		var env *string
		if err := pool.QueryRow(ctx, `SELECT args->'exec'->>'env' FROM sandbox_actions WHERE id=$1`, next[0].ID).Scan(&env); err != nil || env != nil {
			t.Fatalf("step %d keeps env %v, %v", i, env, err)
		}
	}
	call.ToolCallID = "call_bad"
	if _, _, err := s.CreateSandboxAction(ctx, account, sb.ID, "exec_background", agents.SandboxActionArgs{}, call); err == nil {
		t.Fatal("the table took a kind it does not know")
	}
}
