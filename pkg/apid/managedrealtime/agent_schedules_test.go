package managedrealtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type agentScheduleTestStore struct {
	roundScheduleStore
	canceled string
	version  int64
}

func (s *agentScheduleTestStore) UpdateManagedRealtimeSchedule(_ context.Context, _, _, id string, version int64, deadline *time.Time) (state.ManagedRealtimeSchedule, error) {
	if deadline == nil {
		s.canceled, s.version = id, version
	}
	return state.ManagedRealtimeSchedule{}, nil
}

func TestAgentScheduleDispatch(t *testing.T) {
	store := &agentScheduleTestStore{roundScheduleStore: roundScheduleStore{published: map[string][]string{}}}
	row := state.ManagedRealtimeSchedule{ID: api.AgentSchedulePrefix + "example", Channel: api.AgentInboxChannel, Version: 7,
		IntervalSeconds: 60, Metadata: map[string]string{"agent_request": "test"}}
	s := &Service{}
	publish := func() error {
		_, err := s.publishCheckedSchedule(t.Context(), store, row)
		return err
	}
	if publish() == nil {
		t.Fatal("published without an access check")
	}
	unavailable := errors.New("store unavailable")
	s.CheckAgentSchedule = func(context.Context, state.ManagedRealtimeSchedule) (bool, error) { return false, unavailable }
	if !errors.Is(publish(), unavailable) || store.canceled != "" {
		t.Fatal("transient errors should go to the scheduler's retry policy")
	}
	s.CheckAgentSchedule = func(context.Context, state.ManagedRealtimeSchedule) (bool, error) { return false, nil }
	if !errors.Is(publish(), state.ErrManagedRealtimeScheduleSkipped) || store.canceled != row.ID || store.version != row.Version || len(store.published) > 0 {
		t.Fatal("revoked occurrence was not canceled at its observed version")
	}
	s.CheckAgentSchedule = func(context.Context, state.ManagedRealtimeSchedule) (bool, error) { return true, nil }
	if err := publish(); err != nil || len(store.published[row.Channel]) != 1 {
		t.Fatalf("authorized schedule: %v", err)
	}
	row.ID = "agent-sleep-example"
	s.CheckAgentSchedule = nil
	if err := publish(); err != nil || len(store.published[row.Channel]) != 2 {
		t.Fatal("an unrelated scheduled message must not need an agent grant")
	}
	row.Metadata = map[string]string{"thread_id": "worker", "kind": "tool_result", "message_id": "rap-tool-result-call"}
	store.canceled = ""
	if err := publish(); err == nil {
		t.Fatal("published an unchecked sleep")
	}
	s.AuthorizeAgentSleep = func(context.Context, state.ManagedRealtimeSchedule) (state.AgentDeferredReply, error) {
		return state.AgentDeferredReply{}, unavailable
	}
	if err := publish(); !errors.Is(err, unavailable) || store.canceled != "" {
		t.Fatal("temporary lookup failure canceled the wake")
	}
	s.AuthorizeAgentSleep = func(context.Context, state.ManagedRealtimeSchedule) (state.AgentDeferredReply, error) {
		return state.AgentDeferredReply{}, state.ErrNotFound
	}
	if err := publish(); !errors.Is(err, state.ErrManagedRealtimeScheduleSkipped) || store.canceled != row.ID || store.version != row.Version || len(store.published[row.Channel]) != 2 {
		t.Fatal("revoked sleep must be canceled at its observed version without publishing")
	}
	s.AuthorizeAgentSleep = func(context.Context, state.ManagedRealtimeSchedule) (state.AgentDeferredReply, error) {
		return state.AgentDeferredReply{Operation: "gregale_sleep", CallID: "call"}, nil
	}
	if err := publish(); err != nil || len(store.published[row.Channel]) != 3 {
		t.Fatalf("checked wake: %v", err)
	}
}
