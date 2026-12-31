// adr: 20261225110748
package agentd_test

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// queueCheckedRun admits a run of an agent that must have written one row.
func queueCheckedRun(t *testing.T, s *agentstore.Store, name string) string {
	t.Helper()
	ctx, rows := context.Background(), 1
	spec := agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"ok", "{prompt}"}},
		PromptTemplate: "Write", RAMMB: 1024, TimeoutSec: 60, OutcomeChecks: []api.AgentOutcomeCheck{{Name: "written", WithinSec: 60,
			SQL: &api.AgentOutcomeSQLCheck{Database: "main", Query: "SELECT 1 FROM invoices WHERE run_id = $1", Params: []string{"{{run.id}}"},
				Expect: api.AgentOutcomeSQLExpect{Rows: &rows}}}}}
	if _, _, err := s.CreateAgent(ctx, account, name, "", spec, 10); err != nil {
		t.Fatal(err)
	}
	run, _, err := s.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: name, Trigger: "api",
		Limits: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	if err != nil {
		t.Fatal(err)
	}
	return run.ID
}

func checksOn(c *agentd.Config) { c.OutcomeChecks = true }

// Off, which is the default, a finished run ends as it always did.
func TestOutcomeChecksAreOffByDefault(t *testing.T) {
	_, store := openStore(t)
	id := queueCheckedRun(t, store, "invoices")
	if claimed, err := newAgentd(t, store, &fakeSchedd{}).ClaimOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if run := runState(t, store, id); run.State != agentstore.StateSucceeded || run.CheckStatus == api.AgentOutcomeCheckPassed {
		t.Fatalf("run %+v", run)
	}
}

// A run waits for its checks, and even a replica that starts none moves it on.
func TestVerifyingRunIsSettled(t *testing.T) {
	_, store := openStore(t)
	ctx, reg := context.Background(), prometheus.NewRegistry()
	metrics, err := agentd.NewMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	id := queueCheckedRun(t, store, "invoices")
	if claimed, err := newAgentdWith(t, store, &fakeSchedd{}, checksOn).ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if run := runState(t, store, id); run.State != agentstore.StateVerifying || run.CheckStatus != api.AgentOutcomeCheckPending {
		t.Fatalf("after the harness %+v", run)
	}
	off := newAgentd(t, store, &fakeSchedd{}).WithMetrics(metrics)
	if err := off.SettleVerifiedOnce(ctx); err != nil || runState(t, store, id).State != agentstore.StateVerifying {
		t.Fatalf("moved on with an open check: %v", err)
	}
	claims, err := store.ClaimOutcomeChecks(ctx, "apid-1", time.Minute, []string{api.AgentOutcomeCheckSQL}, 10, 10)
	if err != nil || len(claims) != 1 {
		t.Fatalf("claims %+v %v", claims, err)
	}
	if err := store.EndOutcomeCheckTry(ctx, claims[0], agentstore.OutcomeCheckVerdict{State: api.AgentOutcomeCheckFailed,
		Code: api.AgentOutcomeCodeNotMet, Message: "query returned 0 rows, expected 1"}); err != nil {
		t.Fatal(err)
	}
	loop, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- off.Run(loop) }()
	deadline := time.Now().Add(10 * time.Second)
	for runState(t, store, id).State == agentstore.StateVerifying && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	<-done
	if run := runState(t, store, id); run.State != agentstore.StateFailed || run.OutcomeCode != "outcome_check_failed" {
		t.Fatalf("run %+v", run)
	}
	if got := counterValue(t, reg, "agent_runs_total", map[string]string{"outcome": agentstore.StateFailed}); got != 1 {
		t.Fatalf("counted %v failed runs, want 1", got)
	}
}
