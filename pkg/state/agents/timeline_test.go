package agents_test

// adr: 20261222121500 — a run's timeline is one gap-free order across every
// writer, holds what happened to the run, is capped, belongs to one account,
// and is pruned by plan.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func timelineRun(t *testing.T, pool *pgxpool.Pool, s *agents.Store, plan string) (account, run string) {
	t.Helper()
	ctx := context.Background()
	account = uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (id, plan) VALUES ($1, $2)`, account, plan); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	return account, admit(t, s, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: roomy}).ID
}

func eventStates(t *testing.T, items []agents.RunEvent) []string {
	t.Helper()
	var out []string
	for i, e := range items {
		if e.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d", i, e.Seq)
		}
		var d struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal(e.Data, &d); err != nil {
			t.Fatal(err)
		}
		out = append(out, e.Type+":"+d.State)
	}
	return out
}

func TestRunTimelineFollowsTheRun(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	account, run := timelineRun(t, pool, s, "pro")
	claim := func() string {
		t.Helper()
		lease := uuid.NewString()
		if _, found, err := s.ClaimRun(ctx, "agentd-1", lease, time.Minute, func(string) int { return 5 }); err != nil || !found {
			t.Fatalf("claim %v %v", found, err)
		}
		return lease
	}
	// A run that cannot be placed goes round the queue without new events.
	for range 3 {
		if err := s.Requeue(ctx, run, claim()); err != nil {
			t.Fatal(err)
		}
		retryNow(t, pool)
	}
	lease := claim()
	if err := s.MarkRunning(ctx, run, lease, "agents-1", "agent-"+run, 1000); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordBoot(ctx, run, lease, 900*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordOutput(ctx, account, run, lease, 42, agentcontent.Part{}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordOutput(ctx, account, run, uuid.NewString(), 7, agentcontent.Part{}); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a replica without the lease recorded output: %v", err)
	}
	if page, err := s.RunEvents(ctx, account, run, 0, 100); err != nil || page.Finished {
		t.Fatalf("a live run's timeline %+v %v", page, err)
	}
	for range 2 {
		if _, err := s.CancelRun(ctx, account, run); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FinishRun(ctx, account, run, lease, agents.Finish{State: agents.StateCancelled, OutcomeCode: "cancelled"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordOutput(ctx, account, run, lease, 7, agentcontent.Part{}); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a finished run recorded output: %v", err)
	}
	page, err := s.RunEvents(ctx, account, run, 0, 100)
	if err != nil || !page.Finished || page.Dropped != 0 {
		t.Fatalf("finished timeline %+v %v", page, err)
	}
	want := []string{"state:queued", "state:starting", "state:running", "boot:", "output:", "cancel_requested:", "state:cancelled"}
	if got := eventStates(t, page.Items); !slices.Equal(got, want) {
		t.Fatalf("timeline %v, want %v", got, want)
	}
	if rest, err := s.RunEvents(ctx, account, run, 5, 1); err != nil || len(rest.Items) != 1 || rest.Items[0].Seq != 6 {
		t.Fatalf("after 5 %+v %v", rest, err)
	}
	if _, err := s.RunEvents(ctx, uuid.NewString(), run, 0, 100); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account read the timeline: %v", err)
	}
	totals, err := s.RunTotals(ctx, account, run)
	if err != nil || totals.ModelBudgetMillicents != 1000 || totals.BootMillis == nil || *totals.BootMillis != 900 || totals.PeakMemoryMB != nil {
		t.Fatalf("totals %+v %v", totals, err)
	}
	if _, err := s.RunTotals(ctx, uuid.NewString(), run); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account read the totals: %v", err)
	}
}

func TestRunTimelineConcurrentWritersAndCap(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	account, run := timelineRun(t, pool, s, "pro")
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for range 8 {
		wg.Go(func() {
			for range 5 {
				_, err := pool.Exec(ctx, `SELECT append_agent_run_event($1::uuid, $2::uuid, 'output', '{"bytes":1}', 21)`, run, account)
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	// 1 queued event, then 20 of the 40 writes fit under the cap of 21.
	page, err := s.RunEvents(ctx, account, run, 0, 100)
	if err != nil || len(page.Items) != 21 || page.Dropped != 20 {
		t.Fatalf("%d events, %d dropped, %v", len(page.Items), page.Dropped, err)
	}
	eventStates(t, page.Items)
	// A full timeline still records how the run ends.
	if _, err := s.CancelRun(ctx, account, run); err != nil {
		t.Fatal(err)
	}
	page, err = s.RunEvents(ctx, account, run, 21, 100)
	if err != nil || len(page.Items) != 2 || page.Items[1].Type != api.AgentRunEventState || !page.Finished {
		t.Fatalf("end of a full timeline %+v %v", page, err)
	}
}

func TestPruneTimelines(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	type row struct {
		plan string
		age  string
		kept bool
	}
	rows := []row{{"hobby", "6 days", true}, {"hobby", "8 days", false}, {"pro", "8 days", true}, {"pro", "31 days", false},
		{"scale", "89 days", true}, {"free", "1 hour", true}, {"free", "2 days", false}, {"pro", "", true}}
	ids := make([][2]string, len(rows))
	for i, r := range rows {
		account, run := timelineRun(t, pool, s, r.plan)
		ids[i] = [2]string{account, run}
		if r.age == "" {
			continue
		}
		if _, err := s.CancelRun(ctx, account, run); err != nil {
			t.Fatal(err)
		}
		if tag, err := pool.Exec(ctx, `UPDATE agent_run_timelines SET finished_at=now()-$2::text::interval
			WHERE run_id=$1 AND finished_at IS NOT NULL`, run, r.age); err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("age %v %v", tag, err)
		}
	}
	// Another replica pruning leaves the work to it.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('agent-run-timeline-prune', 0))`); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PruneTimelines(ctx); err != nil || n != 0 {
		t.Fatalf("pruned %d beside another replica, %v", n, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	// Three expired runs, each with queued, cancel_requested and cancelled.
	if n, err := s.PruneTimelines(ctx); err != nil || n != 3*3+3 {
		t.Fatalf("pruned %d %v", n, err)
	}
	// A late event of a pruned run makes a timeline that is pruned again.
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET queued_at=now()-interval '3 days', finished_at=now()-interval '2 days' WHERE id=$1`, ids[6][1]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `SELECT append_agent_run_event($1::uuid, $2::uuid, 'model_call', '{}', 100)`, ids[6][1], ids[6][0]); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PruneTimelines(ctx); err != nil || n != 2 {
		t.Fatalf("pruned %d of a late event, %v", n, err)
	}
	for i, r := range rows {
		page, err := s.RunEvents(ctx, ids[i][0], ids[i][1], 0, 10)
		if err != nil || (len(page.Items) > 0) != r.kept {
			t.Errorf("%s run of age %q has %d events, %v", r.plan, r.age, len(page.Items), err)
		}
	}
}
