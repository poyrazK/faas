package agents_test

// adr: 20261222121500 amendment 1 — content belongs to one account, stops at
// the run's and the account's limits without losing events, and expires
// before the timeline does.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestRunContent(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	account := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (id, plan) VALUES ($1, 'pro')`, account); err != nil {
		t.Fatal(err)
	}
	version := spec()
	version.RecordContent = true
	if _, v, err := s.CreateAgent(ctx, account, "triage", "", version, 10); err != nil || !v.RecordContent {
		t.Fatalf("version %+v %v", v, err)
	}
	admission := agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: roomy}
	start := func(run string) (lease string) {
		t.Helper()
		lease = uuid.NewString()
		if claim, found, err := s.ClaimRun(ctx, "agentd-1", lease, time.Minute, func(string) int { return 5 }); err != nil || !found || !claim.RecordContent {
			t.Fatalf("claim %v %v", found, err)
		}
		if err := s.MarkRunning(ctx, run, lease, "agents-1", "agent-"+run, 1000); err != nil {
			t.Fatal(err)
		}
		return lease
	}
	run := admit(t, s, admission).ID
	lease := start(run)
	write := func(run, lease, text string) agents.RunEvent {
		t.Helper()
		if err := s.RecordOutput(ctx, account, run, lease, int64(len(text)), agentcontent.Part{Text: text}); err != nil {
			t.Fatal(err)
		}
		page, err := s.RunEvents(ctx, account, run, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		return page.Items[len(page.Items)-1]
	}
	first := write(run, lease, "hello")
	content, err := s.RunEventContent(ctx, account, run, first.Seq)
	if err != nil || !first.HasContent || content.Type != api.AgentRunEventOutput || content.Input != nil || *content.Output != "hello" {
		t.Fatalf("content %+v %v", content, err)
	}
	if _, err := s.RunEventContent(ctx, uuid.NewString(), run, first.Seq); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account read it: %v", err)
	}
	if _, err := s.RunEventContent(ctx, account, run, 1); !errors.Is(err, agents.ErrNoContent) {
		t.Errorf("a state event has content: %v", err)
	}

	// A full run keeps its events and counts the content it leaves out.
	if _, err := pool.Exec(ctx, `UPDATE agent_run_timelines SET content_bytes=$2 WHERE run_id=$1`, run, api.AgentRunContentRunMaxBytes-3); err != nil {
		t.Fatal(err)
	}
	if e := write(run, lease, "more"); e.HasContent || e.Seq != first.Seq+1 {
		t.Errorf("past the run's limit: %+v", e)
	}
	if e := write(run, lease, "fit"); !e.HasContent {
		t.Errorf("content that still fits: %+v", e)
	}
	if page, err := s.RunEvents(ctx, account, run, 0, 100); err != nil || page.ContentDropped != 1 || page.Dropped != 0 {
		t.Errorf("dropped %+v %v", page, err)
	}
	// An account at its daily limit starts no further recording.
	if _, err := pool.Exec(ctx, `UPDATE agent_run_timelines SET content_bytes=$2 WHERE run_id=$1`, run, api.AgentRunContentDayMaxBytes[api.PlanPro.PlanIndex()]); err != nil {
		t.Fatal(err)
	}
	second := admit(t, s, admission).ID
	secondLease := start(second)
	if e := write(second, secondLease, "x"); e.HasContent {
		t.Errorf("past the account's limit: %+v", e)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_run_timelines SET created_at=now()-interval '2 days' WHERE run_id=$1`, run); err != nil {
		t.Fatal(err)
	}
	if e := write(second, secondLease, strings.Repeat("é", 10)); !e.HasContent {
		t.Errorf("a day later: %+v", e)
	}

	// Content expires on its own; the events stay.
	if _, err := pool.Exec(ctx, `UPDATE agent_run_event_contents SET created_at=now()-make_interval(days=>$2, mins=>1) WHERE run_id=$1`, run, api.AgentRunContentRetentionDays); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RunEventContent(ctx, account, run, first.Seq); !errors.Is(err, agents.ErrNoContent) {
		t.Errorf("expired content was read: %v", err)
	}
	if n, err := s.PruneTimelines(ctx); err != nil || n != 2 {
		t.Errorf("pruned %d %v", n, err)
	}
	if page, err := s.RunEvents(ctx, account, run, 0, 100); err != nil || len(page.Items) == 0 || page.Items[first.Seq-1].HasContent {
		t.Errorf("after pruning %+v %v", page, err)
	}
}
