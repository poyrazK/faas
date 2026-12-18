// ADR-20261214175700. Exercise the RAP contract and actual PostgreSQL
// scheduler. Only callback URL issuance and immediate tool replies use fakes.
package agents_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func scheduleFixture(t *testing.T) (*eventFixture, *state.PgStore) {
	t.Helper()
	f := newEventFixture(t, "")
	pg := state.NewPgStore(f.pool)
	f.h.Sleeps = pg
	f.h.SchedulesEnabled = func() bool { return true }
	f.now = f.now.Truncate(time.Microsecond)
	return f, pg
}

func scheduleInvocation(t *testing.T, f *eventFixture, thread, call string, args any) map[string]any {
	t.Helper()
	token, code := f.issueAs(t, f.caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread,
		Kinds: []string{api.AgentCallbackKindToolResult, api.AgentCallbackKindEvent}})
	if code != 201 {
		t.Fatalf("callback: %d", code)
	}
	inv := invocation(token, thread, call, args)
	inv["operation"] = "gregale_create_schedule"
	return inv
}

func addSchedule(t *testing.T, f *eventFixture, thread, call string, args any) string {
	t.Helper()
	inv := scheduleInvocation(t, f, thread, call, args)
	if code := f.invokeAs(t, inv, &f.caller); code != 200 {
		t.Fatalf("create: %d", code)
	}
	msg := f.inbox.messages[len(f.inbox.messages)-1]
	var receipt struct {
		ID string `json:"schedule_id"`
	}
	if json.Unmarshal([]byte(resultText(t, msg)), &receipt) != nil || !strings.HasPrefix(receipt.ID, api.AgentSchedulePrefix) || !bytes.Contains(msg.Data, []byte(`"subscription":true`)) {
		t.Fatalf("schedule receipt %s", msg.Data)
	}
	return receipt.ID
}

func makeScheduleDue(t *testing.T, f *eventFixture, pg *state.PgStore, id string) state.ManagedRealtimeSchedule {
	t.Helper()
	f.sql(t, `UPDATE managed_realtime_schedules SET deliver_at=now()-interval '1 second',next_attempt_at=NULL WHERE schedule_id=$1`, id)
	due, err := pg.ListDueManagedRealtimeSchedules(t.Context(), 10)
	if err != nil || len(due) != 1 || due[0].ID != id {
		t.Fatalf("due %+v %v", due, err)
	}
	return due[0]
}

func TestAgentScheduleRecurringDelivery(t *testing.T) {
	f, pg := scheduleFixture(t)
	ctx := t.Context()
	for _, name := range []string{"create_schedule", "list_schedules", "get_schedule", "cancel_schedule"} {
		if !hasTool(t, f.callbackFixture, "gregale_"+name) {
			t.Fatal(name)
		}
	}
	args := map[string]any{"every": "15m", "task": "check build status", "max_runs": 2}
	id := addSchedule(t, f, "worker", "create", args)
	first := f.now.Add(15 * time.Minute)
	f.now = f.now.Add(5 * time.Second)
	if addSchedule(t, f, "worker", "create", args) != id || len(f.inbox.messages) != 1 {
		t.Fatal("retry duplicated schedule")
	}
	for n := 1; n <= 2; n++ {
		row := makeScheduleDue(t, f, pg, id)
		if !row.InitialDeliverAt.Equal(first) || row.IntervalSeconds != 900 || row.Occurrence != int64(n) || row.MaxOccurrences != 2 {
			t.Fatalf("row %+v", row)
		}
		if live, err := f.h.CheckAgentSchedule(ctx, row); !live || err != nil {
			t.Fatalf("dispatch %v %v", live, err)
		}
		msg, err := pg.PublishManagedRealtimeSchedule(ctx, row)
		if err != nil {
			t.Fatal(err)
		}
		if msg.Metadata["thread_id"] != "worker" || msg.Metadata["kind"] != "event" || msg.Metadata["schedule_id"] != id ||
			msg.Metadata["schedule_occurrence"] != fmt.Sprint(n) || msg.Metadata["message_id"] != fmt.Sprintf("%s-%d", id, n) ||
			len(msg.Metadata) != 5 || len(msg.Metadata["message_id"]) > api.AgentCallbackMessageIDMaxBytes {
			t.Fatal(msg.Metadata)
		}
		if !bytes.Contains(msg.Data, []byte(`"type":"subscription_event"`)) || !bytes.Contains(msg.Data, []byte(`"tool_call_id":"create"`)) ||
			!bytes.Contains(msg.Data, []byte("schedule.tick")) || !bytes.Contains(msg.Data, []byte("check build status")) {
			t.Fatal(string(msg.Data))
		}
		if _, err = pg.PublishManagedRealtimeSchedule(ctx, row); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("stale publication: %v", err)
		}
		ref := map[string]string{"schedule_id": id}
		get := f.call(t, "worker", "get_schedule", fmt.Sprint("get", n), ref)
		if strings.Count(get, `"event":"published"`) != n || !strings.Contains(get, fmt.Sprintf(`"delivered":%d`, n)) || strings.Contains(get, "next_at") != (n == 1) {
			t.Fatal(get)
		}
		if list := f.call(t, "worker", "list_schedules", fmt.Sprint("list", n), map[string]string{}); strings.Contains(list, id) != (n == 1) {
			t.Fatal(list)
		}
	}
	rows, err := pg.ListManagedRealtimeSchedules(ctx, eventEndpoint, api.AgentInboxChannel)
	if err != nil || len(rows) != 1 || rows[0].Status != "published" {
		t.Fatalf("max_runs: %+v %v", rows, err)
	}
}

func TestAgentScheduleOwnershipAndRevocation(t *testing.T) {
	f, pg := scheduleFixture(t)
	ctx := t.Context()
	args := map[string]string{"every": "24h", "task": "report", "start_at": f.now.Add(time.Hour).Format(time.RFC3339Nano), "until": f.now.Add(48 * time.Hour).Format(time.RFC3339Nano)}
	id := addSchedule(t, f, "worker", "same-call", args)
	other := addSchedule(t, f, "peer", "same-call", args)
	if id == other {
		t.Fatal("two threads shared a schedule")
	}
	ref := map[string]string{"schedule_id": id}
	for _, op := range []string{"get_schedule", "cancel_schedule"} {
		if text := f.call(t, "peer", op, op, ref); !strings.Contains(text, "No such") {
			t.Fatal(text)
		}
	}
	if text := f.call(t, "peer", "list_schedules", "list", map[string]string{}); strings.Contains(text, id) || !strings.Contains(text, other) {
		t.Fatal(text)
	}
	row := makeScheduleDue(t, f, pg, id)
	if err := pg.FailManagedRealtimeSchedule(ctx, row, "realtime_schedule_unavailable"); err != nil {
		t.Fatal(err)
	}
	if text := f.call(t, "worker", "get_schedule", "retry", ref); !strings.Contains(text, "attempt_failed") || !strings.Contains(text, "next_at") {
		t.Fatal(text)
	}
	for i := range 2 {
		if text := f.call(t, "worker", "cancel_schedule", fmt.Sprint("cancel", i), ref); !strings.Contains(text, `"status":"canceled"`) {
			t.Fatal(text)
		}
	}
	if _, err := pg.PublishManagedRealtimeSchedule(ctx, row); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("canceled candidate: %v", err)
	}
	row = makeScheduleDue(t, f, pg, other)
	enabled := f.h.AgentsEnabled
	outage := errors.New("account lookup unavailable")
	f.h.AgentsEnabled = func(context.Context, string) (bool, error) { return false, outage }
	if live, err := f.h.CheckAgentSchedule(ctx, row); live || !errors.Is(err, outage) {
		t.Fatalf("lookup failure must be retryable: live %v, err %v", live, err)
	}
	f.h.AgentsEnabled = enabled
	if live, err := f.h.CheckAgentSchedule(ctx, row); !live || err != nil {
		t.Fatalf("schedule no longer live after recovery: %v", err)
	}
	f.enabled[callbackAccount] = false
	if live, err := f.h.CheckAgentSchedule(ctx, row); live || err != nil {
		t.Fatal("disabled agent can receive")
	}
	f.enabled[callbackAccount] = true
	f.now = f.now.Add(time.Second)
	if code := f.revoke(t, callbackAccount, eventEndpoint, "peer"); code != 200 {
		t.Fatal(code)
	}
	if live, err := f.h.CheckAgentSchedule(ctx, row); live || err != nil {
		t.Fatal("revoked thread can receive")
	}
	rows, err := pg.ListManagedRealtimeSchedules(ctx, eventEndpoint, api.AgentInboxChannel)
	if err != nil || len(rows) != 2 || rows[0].Status != "canceled" || rows[1].Status != "canceled" {
		t.Fatalf("revocation %+v %v", rows, err)
	}
}

func TestAgentScheduleHistoryAndDeadline(t *testing.T) {
	f, pg := scheduleFixture(t)
	ctx := t.Context()
	deadline := f.now.Add(4 * 24 * time.Hour)
	args := map[string]any{"every": "2h", "until": deadline, "task": "check imports"}
	id := addSchedule(t, f, "owner", "create", args)
	// A subscription can deliver after the URL used to register it has expired.
	f.now = f.now.Add(25 * time.Hour)
	for range api.AgentSchedulePageSize {
		row := makeScheduleDue(t, f, pg, id)
		if live, err := f.h.CheckAgentSchedule(ctx, row); !live || err != nil {
			t.Fatalf("active after callback expiry: %v %v", live, err)
		}
		if _, err := pg.PublishManagedRealtimeSchedule(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	ref := map[string]any{"schedule_id": id}
	last := f.call(t, "owner", "get_schedule", "recent", ref)
	if strings.Contains(last, `"event":"created"`) || strings.Count(last, `"event":"published"`) != api.AgentSchedulePageSize {
		t.Fatal(last)
	}
	ref["after_version"] = 0
	first := f.call(t, "owner", "get_schedule", "oldest", ref)
	if !strings.Contains(first, `"next_after_version":5`) || !strings.Contains(first, `"event":"created"`) {
		t.Fatal(first)
	}
	ref["after_version"] = 5
	if next := f.call(t, "owner", "get_schedule", "more", ref); strings.Count(next, `"event":"published"`) != 1 || strings.Contains(next, "next_after_version") {
		t.Fatal(next)
	}
	row := makeScheduleDue(t, f, pg, id)
	if row.EndAt == nil || !row.EndAt.Equal(deadline) || row.MaxOccurrences != api.AgentScheduleDefaultRuns {
		t.Fatalf("schedule limits %+v", row)
	}
	f.now = deadline
	if live, err := f.h.CheckAgentSchedule(ctx, row); live || err != nil {
		t.Fatalf("past deadline: %v %v", live, err)
	}
}

func TestAgentScheduleValidationAndPaging(t *testing.T) {
	f, pg := scheduleFixture(t)
	args := map[string]string{"task": "daily", "every": "24h"}
	inv := scheduleInvocation(t, f, "worker", "no-key", args)
	if status := f.invoke(t, inv); status != 401 {
		t.Fatal(status)
	}
	f.h.SchedulesEnabled = func() bool { return false }
	if hasTool(t, f.callbackFixture, "gregale_create_schedule") {
		t.Fatal("available without worker")
	}
	f.h.SchedulesEnabled = func() bool { return true }
	if result := f.call(t, "worker", "create_schedule", "no-events", args); !strings.Contains(result, "event") {
		t.Fatal(result)
	}
	for i, a := range []map[string]any{
		{"task": "daily", "every": "59s"}, {"task": "daily", "every": "1m0.5s"}, {"task": " ", "every": "1m"},
		{"task": "daily", "every": "24h", "max_runs": 0}, {"task": "daily", "every": "24h", "max_runs": 1001},
		{"task": "daily", "every": "24h", "start_at": f.now.Add(-time.Second)},
		{"task": "daily", "every": "24h", "until": f.now.Add(time.Hour)},
		{"task": "daily", "every": "24h", "until": f.now.Add(31 * 24 * time.Hour)},
		{"task": "daily", "every": "24h", "thread_id": "peer"},
	} {
		inv := scheduleInvocation(t, f, "worker", fmt.Sprint("bad", i), a)
		if code := f.invokeAs(t, inv, &f.caller); code != 200 {
			t.Fatalf("invalid %d: %d", i, code)
		}
	}
	if rows, err := pg.ListManagedRealtimeSchedules(t.Context(), eventEndpoint, api.AgentInboxChannel); err != nil || len(rows) != 0 {
		t.Fatalf("invalid calls created rows %v %v", rows, err)
	}
	want := map[string]bool{}
	for i := 0; i <= api.AgentSchedulePageSize; i++ {
		id := addSchedule(t, f, "worker", fmt.Sprint("page", i), map[string]string{"task": strings.Repeat("X", api.AgentScheduleTaskBytes), "every": "1h"})
		want[id] = true
	}
	after := ""
	for page := 0; page <= api.AgentSchedulePageSize; page++ {
		text := f.call(t, "worker", "list_schedules", fmt.Sprint("read", page), map[string]string{"after": after})
		var p struct {
			Rows []struct {
				ID string `json:"schedule_id"`
			} `json:"schedules"`
			Next string `json:"next_after"`
		}
		if json.Unmarshal([]byte(text), &p) != nil || len(p.Rows) == 0 || len(p.Rows) > api.AgentSchedulePageSize {
			t.Fatal(text)
		}
		for _, r := range p.Rows {
			if !want[r.ID] {
				t.Fatal("duplicate or unowned schedule")
			}
			delete(want, r.ID)
		}
		after = p.Next
		if after == "" {
			break
		}
	}
	if after != "" || len(want) != 0 {
		t.Fatalf("incomplete pagination %v", want)
	}
}
