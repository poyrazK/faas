package sched_test

// adr: 20261225110748

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// agentScheduleFixture has one app with one agent schedule.
type agentScheduleFixture struct {
	MemStore *state.MemStore
	admitErr error
	pruned   []time.Time
}

func (f *agentScheduleFixture) AppAgentTriggers(context.Context, string) (string, json.RawMessage, error) {
	return "", nil, errors.ErrUnsupported
}

func (f *agentScheduleFixture) ListAgentTriggerScheduleCandidates(context.Context, string, string, int) ([]state.WorkflowScheduleCandidate, error) {
	return []state.WorkflowScheduleCandidate{{AppID: "app", DeploymentID: "dep",
		Workflows: json.RawMessage(`[{"name":"gregale.agent.triage.schedule","trigger":{"type":"schedule","schedule":"0 * * * *"}}]`)}}, nil
}

func (f *agentScheduleFixture) AdmitAgentTriggerSchedule(context.Context, string, string, string, time.Time) (state.WorkflowScheduleCursor, bool, error) {
	return state.WorkflowScheduleCursor{}, false, f.admitErr
}

func (f *agentScheduleFixture) PruneRetiredAgentScheduleCursors(_ context.Context, idleBefore time.Time) (int64, error) {
	f.pruned = append(f.pruned, idleBefore)
	return 0, nil
}

// A finished pass forgets the schedules it no longer visits, once a minute. A
// pass with a failure does not: it may have left a wanted schedule unvisited.
func TestAgentSchedulePassPrunesRetiredCursors(t *testing.T) {
	fixture := &agentScheduleFixture{MemStore: state.NewMemStore(), admitErr: errors.New("db down")}
	engine, _ := sched.MakeEngine(t, statetest.NewMem(fixture), &sched.FakeWakeVMM{})
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	loop := sched.NewLoop(nil, engine, nil).WithWorkflowsDispatched(true).WithClock(func() time.Time { return now })
	if err := loop.RunWorkflowSchedulesTick(t.Context()); !errors.Is(err, fixture.admitErr) || len(fixture.pruned) != 0 {
		t.Fatalf("failed pass: %v, pruned %v", err, fixture.pruned)
	}
	fixture.admitErr = nil
	for range 2 {
		if err := loop.RunWorkflowSchedulesTick(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(fixture.pruned) != 1 || !fixture.pruned[0].Equal(now.Add(-api.AgentScheduleCursorIdle)) {
		t.Fatalf("pruned %v, want once, before %s", fixture.pruned, now.Add(-api.AgentScheduleCursorIdle))
	}
	now = now.Add(time.Minute)
	if err := loop.RunWorkflowSchedulesTick(t.Context()); err != nil || len(fixture.pruned) != 2 {
		t.Fatalf("next minute: %v, pruned %v", err, fixture.pruned)
	}
}
