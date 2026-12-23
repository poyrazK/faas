package state_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type runtimeFailureTestStore interface {
	state.RuntimeFailureEventReader
	AppendEventAt(ctx context.Context, actor, kind string, subject *string, data []byte, at time.Time) error
}

// ADR-20261215205834: the projector reads each runtime failure once, in
// cursor order, and the node rule finds a liveness failure's node through
// its instance row.
func checkRuntimeFailureReader(t *testing.T, ctx context.Context, s runtimeFailureTestStore, appID, deploymentID, instanceID, nodeID string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Millisecond)
	other := uuid.NewString()
	for _, ev := range []struct {
		kind string
		data map[string]any
		ago  time.Duration
	}{
		{"instances.workload_oom_failed", map[string]any{"app_id": appID, "deployment_id": deploymentID, "instance_id": instanceID, "peak_mb": 600, "plan_mb": 512}, 5 * time.Minute},
		{"wake.boot_failed", map[string]any{"app_id": appID, "deployment_id": deploymentID, "node_id": nodeID, "reason": "vmm_boot_failed"}, 4 * time.Minute},
		// Not read: schedd's own failure, a mirror boot, an untyped audit twin.
		{"wake.boot_failed", map[string]any{"app_id": appID, "deployment_id": deploymentID, "node_id": nodeID, "reason": "record_runtime_failed"}, 4 * time.Minute},
		{"wake.boot_failed", map[string]any{"app_id": appID, "deployment_id": deploymentID, "node_id": nodeID, "reason": "vmm_boot_failed", "mirror": true}, 4 * time.Minute},
		{"instances.parked_liveness_exhausted", map[string]any{"app": appID, "deployment": deploymentID}, 2 * time.Minute},
		{"instances.liveness_failed", map[string]any{"app_id": appID, "deployment_id": deploymentID, "instance_id": instanceID, "reason": "liveness_timeout"}, 3 * time.Minute},
		{"instances.parked_liveness_exhausted", map[string]any{"app_id": appID, "deployment_id": deploymentID}, 2 * time.Minute},
		{"wake.boot_completed", map[string]any{"app_id": other, "deployment_id": other, "node_id": nodeID}, 3 * time.Minute},
		// Committed after the projector's until: read on a later tick.
		{"instances.workload_oom_failed", map[string]any{"app_id": appID, "deployment_id": deploymentID}, 0},
	} {
		data, _ := json.Marshal(ev.data)
		if err := s.AppendEventAt(ctx, "schedd", ev.kind, nil, data, now.Add(-ev.ago)); err != nil {
			t.Fatal(err)
		}
	}
	until := now.Add(-time.Second)
	rows, err := s.ListRuntimeFailureEventsAfter(ctx, now.Add(-time.Hour), 0, until, 10)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, r := range rows {
		kinds = append(kinds, r.Kind)
	}
	want := []string{"instances.workload_oom_failed", "wake.boot_failed", "instances.liveness_failed", "instances.parked_liveness_exhausted"}
	if len(kinds) != len(want) {
		t.Fatalf("read %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("read %v, want %v", kinds, want)
		}
	}
	if more, err := s.ListRuntimeFailureEventsAfter(ctx, rows[1].At, rows[1].ID, until, 10); err != nil || len(more) != 2 {
		t.Fatalf("after the second row: %d rows, %v; want 2", len(more), err)
	}

	served := func(node, instance, deployment string) bool {
		t.Helper()
		ok, err := s.RuntimeFailureNodeServedOtherDeployment(ctx, node, instance, deployment, now.Add(-10*time.Minute), now)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !served(nodeID, "", deploymentID) || !served("", instanceID, deploymentID) {
		t.Fatal("the node completed another deployment's boot, but the rule did not see it")
	}
	if served("", instanceID, other) {
		t.Fatal("a deployment's own boot vouched for its node")
	}
	if served("", "not-a-uuid", deploymentID) || served("", uuid.NewString(), deploymentID) {
		t.Fatal("an unknown instance resolved to a node")
	}

	failures, err := s.ListDeploymentLivenessFailures(ctx, deploymentID, now.Add(-10*time.Minute), now, 20)
	if err != nil || len(failures) != 1 || failures[0].Kind != "instances.liveness_failed" {
		t.Fatalf("liveness failures = %+v, %v", failures, err)
	}
}

func TestRuntimeFailureReaderMem(t *testing.T) {
	ctx := context.Background()
	m := state.NewMemStore()
	appID, deploymentID, nodeID := uuid.NewString(), uuid.NewString(), "node-"+uuid.NewString()
	ins, err := m.CreateInstance(ctx, appID, "", "stopped", 512, nodeID, "")
	if err != nil {
		t.Fatal(err)
	}
	checkRuntimeFailureReader(t, ctx, m, appID, deploymentID, ins.ID, nodeID)
}

func TestRuntimeFailureReaderPG(t *testing.T) {
	s, _, ctx := pgStoreWithPool(t)
	node, err := s.CreateComputeNode(ctx, state.ComputeNode{
		Name: "runtime-failures", TargetURL: "tcp://10.0.0.3:7000",
		VPCPUs: 80, MemMB: 28000, MaxConcurrency: 100, AdmissionCeilingMB: 23800,
		VCPUBudget: api.VCPUSlots, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	appID, instanceID := seedRunningInstance(t, s, ctx, node.ID)
	ins, err := s.InstanceByID(ctx, instanceID)
	if err != nil {
		t.Fatal(err)
	}
	checkRuntimeFailureReader(t, ctx, s, appID, ins.DeploymentID, instanceID, node.ID)
}

// ADR-20261215205834 slice 2: a runtime occurrence's log evidence is queued
// once, settles once, shows in issue detail, and goes with the occurrence.
func TestIssueRuntimeLogEvidencePG(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	deployment := seedPgDeployment(t, s, ctx, app)
	now := time.Now().UTC().Truncate(time.Microsecond)
	event := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: "RuntimeOutOfMemory", SourceKind: "runtime", GroupingStrategy: "runtime-v1"}
	response, err := s.RecordIssue(ctx, state.RecordIssueParams{Credential: state.IssueCredential{AccountID: account.ID, AppID: app.ID, DeploymentID: deployment.ID, Environment: "application"},
		Event: event, Fingerprint: strings.Repeat("c", 64), Title: "Out of memory", PayloadHash: strings.Repeat("d", 64), GroupingVersion: 5, Limits: api.PlanPro.IssueLimits(), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	key := state.IssueRuntimeLogEvidenceKey{AppID: app.ID, DeploymentID: deployment.ID, EventID: event.EventID}
	instance := uuid.NewString()
	for i, want := range []bool{true, false} {
		queued, err := s.EnqueueIssueRuntimeLogEvidence(ctx, key, account.ID, instance, now, now.Add(time.Minute))
		if err != nil || queued != want {
			t.Fatalf("enqueue %d = %v, %v; want %v", i, queued, err, want)
		}
	}
	unknown := key
	unknown.EventID = uuid.NewString()
	if queued, err := s.EnqueueIssueRuntimeLogEvidence(ctx, unknown, account.ID, instance, now, now); err != nil || queued {
		t.Fatalf("an occurrence that was never stored queued evidence: %v, %v", queued, err)
	}
	detail := func() *api.IssueRuntimeLogs {
		t.Helper()
		d, err := s.GetIssueDetail(ctx, app.ID, response.IssueID, now.Add(-time.Minute), now.Add(time.Minute), state.IssueDetailCursors{})
		if err != nil || len(d.Events) != 1 {
			t.Fatalf("detail: %d events, %v", len(d.Events), err)
		}
		return d.Events[0].RuntimeLogs
	}
	if got := detail(); got == nil || got.Status != api.IssueRuntimeLogsPending || len(got.Lines) != 0 {
		t.Fatalf("pending evidence = %+v", got)
	}
	if due, err := s.ListDueIssueRuntimeLogEvidence(ctx, now, 10); err != nil || len(due) != 0 {
		t.Fatalf("evidence due before its first attempt: %d, %v", len(due), err)
	}
	due, err := s.ListDueIssueRuntimeLogEvidence(ctx, now.Add(2*time.Minute), 10)
	if err != nil || len(due) != 1 || due[0].InstanceID != instance || due[0].AccountID != account.ID || !due[0].FailedAt.Equal(now) {
		t.Fatalf("due = %+v, %v", due, err)
	}
	lines := []api.IssueRuntimeLogLine{{At: now.Add(-time.Second), Stream: "stderr", Line: "killed"}}
	if err := s.SettleIssueRuntimeLogEvidence(ctx, key, api.IssueRuntimeLogsAttached, lines, now); err != nil {
		t.Fatal(err)
	}
	// A second apid settling the same evidence changes nothing.
	if err := s.SettleIssueRuntimeLogEvidence(ctx, key, api.IssueRuntimeLogsNone, nil, now); err != nil {
		t.Fatal(err)
	}
	if got := detail(); got == nil || got.Status != api.IssueRuntimeLogsAttached || len(got.Lines) != 1 || got.Lines[0].Line != "killed" {
		t.Fatalf("attached evidence = %+v", got)
	}
	if due, _ := s.ListDueIssueRuntimeLogEvidence(ctx, now.Add(time.Hour), 10); len(due) != 0 {
		t.Fatalf("settled evidence is still due: %d", len(due))
	}
	if _, err := pool.Exec(ctx, `DELETE FROM issue_events WHERE app_id=$1`, app.ID); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM issue_runtime_log_evidence WHERE app_id=$1`, app.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("evidence outlived its occurrence: %d, %v", left, err)
	}
}
