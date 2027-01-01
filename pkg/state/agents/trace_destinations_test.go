package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261222121500 — amendment 4: a run is queued once, when it ends, for
// each enabled destination of its own account; one sender holds a destination
// at a time, and what it could not send waits.
func TestTraceDestinations(t *testing.T) {
	r := newRollout(t) // four runs have finished before any destination exists
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := r.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	add := func(accountID, name string, limit int) (agents.TraceDestination, error) {
		return r.s.CreateTraceDestination(ctx, agents.NewTraceDestination{ID: uuid.NewString(), AccountID: accountID, Name: name, Max: limit,
			TraceTarget: agents.TraceTarget{Endpoint: "https://otel.example.com", Auth: "bearer", SecretGroup: "obs", SecretKey: "KEY", Headers: map[string]string{"X-A": "b"}}})
	}
	a, err := add(account, "a", 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := add(account, "a", 2); !errors.Is(err, agents.ErrTraceDestinationExists) {
		t.Errorf("same name: %v", err)
	}
	if _, err := add(account, "off", 2); err != nil {
		t.Fatal(err)
	}
	var limit *agents.LimitError
	if _, err := add(account, "third", 2); !errors.As(err, &limit) {
		t.Errorf("past the plan: %v", err)
	}
	if _, err := add(other, "theirs", 2); err != nil {
		t.Fatal(err)
	}
	off := false
	if d, err := r.s.UpdateTraceDestination(ctx, account, "off", agents.TraceDestinationUpdate{Enabled: &off}); err != nil || d.Enabled || d.Headers["X-A"] != "b" || d.SecretKey != "KEY" {
		t.Fatalf("disable: %+v, %v", d, err)
	}
	claim := func() []agents.TraceClaim {
		t.Helper()
		got, err := r.s.ClaimTraceDestinations(ctx, time.Minute, 10)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	r.runs(1, 1)
	r.finish(1, agents.StateSucceeded, "", 100)
	if got := claim(); len(got) != 0 {
		t.Fatalf("claimed %+v before the run is ready", got)
	}
	exec(`UPDATE agent_trace_exports SET ready_at=now()-interval '1 second'`)
	got := claim()
	if len(got) != 1 || got[0].ID != a.ID || got[0].AccountID != account || got[0].Plan != "pro" || got[0].SecretGroup != "obs" {
		t.Fatalf("claimed %+v", got)
	}
	if again := claim(); len(again) != 0 {
		t.Errorf("a leased destination was claimed again")
	}
	runs, err := r.s.TraceExports(ctx, a.ID, 10)
	if err != nil || len(runs) != 1 || runs[0] != r.lastID {
		t.Fatalf("waiting runs %v, %v; want %s", runs, err, r.lastID)
	}
	settle := func(c agents.TraceClaim, in agents.TraceSettle) bool {
		t.Helper()
		ok, err := r.s.SettleTraceDestination(ctx, c, in)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !settle(got[0], agents.TraceSettle{Later: runs, LastError: "the endpoint answered 503", RetryAfter: time.Minute}) || settle(got[0], agents.TraceSettle{Done: runs}) {
		t.Error("only the lease's holder settles, once")
	}
	list, err := r.s.TraceDestinations(ctx, account)
	if err != nil || len(list) != 2 || list[0].LastError != "the endpoint answered 503" || list[0].LastSuccessAt != nil {
		t.Fatalf("list %+v, %v", list, err)
	}
	if got := claim(); len(got) != 0 {
		t.Error("tried again before the wait is over")
	}
	exec(`UPDATE agent_trace_exports SET ready_at=now()-interval '1 second'`)
	exec(`UPDATE agent_trace_destinations SET next_attempt_at=now()-interval '1 second'`)
	if got = claim(); len(got) != 1 || got[0].FailingSince == nil {
		t.Fatalf("second claim %+v", got)
	}
	settle(got[0], agents.TraceSettle{Done: runs, Sent: 1})
	if list, err = r.s.TraceDestinations(ctx, account); err != nil || list[0].SentTotal != 1 || list[0].LastError != "" || list[0].LastSuccessAt == nil {
		t.Fatalf("after a delivery %+v, %v", list, err)
	}

	// A run that waited too long is dropped and counted.
	r.runs(1, 1)
	r.finish(1, agents.StateFailed, "exit_code", 100)
	if err := r.s.ExpireTraceExports(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if list, err = r.s.TraceDestinations(ctx, account); err != nil || list[0].DroppedTotal != 1 {
		t.Fatalf("after expiry %+v, %v", list, err)
	}
	if err := r.s.DeleteTraceDestination(ctx, other, "a"); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account deleted it: %v", err)
	}
	if err := r.s.DeleteTraceDestination(ctx, account, "a"); err != nil {
		t.Error(err)
	}
	if _, err := r.s.RunContents(ctx, account, r.lastID, 100); err != nil {
		t.Error(err)
	}
}
