package agents_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPrivateAgentInboxAnswer(t *testing.T) {
	f := newInputFixture(t)
	q := inputReply(t, f.call(t, "triage", "ask_human", "ask", map[string]string{"question": "Where?"}), "pending")
	const answer = "synthetic-private-answer"
	if w := f.human(keyCaller(callbackAccount), nil, q.ID, answer); w.Code != 200 {
		t.Fatal(w.Code)
	}
	// Persist through the real history and consumer-group stores.
	pg := state.NewPgStore(f.pool).WithAgentPayloadKeys(f.keys)
	f.h.Inbox = pg
	f.inputPass(t, 1)
	f.sql(t, "UPDATE agent_human_inputs SET next_attempt_at=closed_at WHERE id=$1", q.ID)
	f.inputPass(t, 1)
	f.checkSealed(t, "select body from agent_inbox_payloads", "inbox")
	var data []byte
	var md map[string]string
	var count int
	if err := f.pool.QueryRow(t.Context(), "select data,metadata,(select count(*) from agent_inbox_payloads) from managed_realtime_channel_messages").Scan(&data, &md, &count); err != nil {
		t.Fatal(err)
	}
	var req map[string]string
	if count != 1 || json.Unmarshal(data, &req) != nil || len(req) != 1 || req["gregale_inbox_payload"] == "" || bytes.Contains(data, []byte(answer)) {
		t.Fatalf("expected one reference, got %d payloads and %s", count, data)
	}
	f.sql(t, "insert into managed_realtime_consumer_groups(endpoint_id,channel,name,assigned_sequence,lease_seconds,max_attempts,ordering_metadata_key) values ($1,'agent-inbox','slices',0,120,5,'thread_id')", eventEndpoint)
	claim, err := pg.ClaimRealtimeConsumerGroup(t.Context(), eventEndpoint, api.AgentInboxChannel, "slices", "test")
	if err != nil || claim == nil || claim.Message.DataBase64 != base64.StdEncoding.EncodeToString(data) {
		t.Fatalf("consumer did not get the reference: %v", err)
	}
	req["endpoint_id"] = eventEndpoint
	for k, v := range md {
		req[k] = v
	}
	resolve := func(c agents.CallbackCaller, want int) {
		t.Helper()
		body, _ := json.Marshal(req)
		w := httptest.NewRecorder()
		f.h.ResolveInboxPayload(w, httptest.NewRequest("POST", "/", bytes.NewReader(body)), c)
		if w.Code != want || strings.Contains(w.Body.String(), answer) != (want == 200) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("resolve: %d %s", w.Code, w.Body)
		}
	}
	resolve(f.caller, 200)
	other := f.caller
	other.AppID = otherEventApp
	resolve(other, 404)
	for k, v := range map[string]string{"thread_id": "other", "kind": "tool_result", "message_id": "other"} {
		req[k] = v
		resolve(f.caller, 404)
		req[k] = md[k]
	}
	if f.revoke(t, callbackAccount, eventEndpoint, "triage") != 200 {
		t.Fatal("revoke failed")
	}
	resolve(f.caller, 404)
	f.sql(t, "update agent_inbox_payloads set created_at=clock_timestamp()-interval '49 hours'")
	if err := pg.SweepAgentQueueCalls(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(t.Context(), "select count(*) from agent_inbox_payloads").Scan(&count); err != nil || count != 0 {
		t.Fatalf("cleanup: %d %v", count, err)
	}
}

func TestAgentInboxMaxSizeAndConflict(t *testing.T) {
	f := newInputFixture(t)
	pg := state.NewPgStore(f.pool)
	md := map[string]string{"thread_id": "worker", "message_id": "reply", "kind": "tool_result"}
	data := bytes.Repeat([]byte("x"), api.AgentCallbackPayloadMaxBytes)
	ctx := state.WithPrivateAgentInbox(t.Context(), state.AgentInboxGrant{AccountID: callbackAccount, IssuedAt: f.now})
	appendReply := func(s *state.PgStore) (state.ManagedRealtimeChannelMessage, error) {
		return s.AppendManagedRealtimeChannelMetadata(ctx, eventEndpoint, api.AgentInboxChannel, data, false, "reply", md)
	}
	if _, err := appendReply(pg); err == nil {
		t.Fatal("missing keys allowed plaintext write")
	}
	pg = pg.WithAgentPayloadKeys(f.keys)
	first, err := appendReply(pg)
	if err != nil || first.Sequence != 1 || bytes.Equal(first.Data, data) {
		t.Fatalf("first append: %v", err)
	}
	second, err := appendReply(pg)
	if err != nil || first.Sequence != second.Sequence || !bytes.Equal(first.Data, second.Data) {
		t.Fatalf("changed reference: %v", err)
	}
	data[0] = 'y'
	if _, err := appendReply(pg); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("changed content: %v", err)
	}
}

func TestPrivateAgentInboxToolResults(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	id := handoffID(t, f.call(t, "source", "handoff", "send", map[string]string{
		"agent": "other-app", "task": "synthetic-private-task",
	}), "pending")
	submitBatch(t, f, "job", "other")
	work := queueResult(t, f.call(t, "worker", "claim_work", "claim", map[string]string{"queue": "jobs"}), "claimed")
	queueResult(t, f.call(t, "worker", "complete_work", "finish", map[string]string{
		"queue": "jobs", "claim_id": work.ClaimID, "result": "synthetic-private-result",
	}), "completed")

	f.h.Inbox = pg
	for _, tc := range []struct {
		operation, endpoint, app, thread, marker string
		args                                     map[string]string
	}{
		{"get_handoff", receivingEndpoint, otherEventApp, "handoff-" + id, "synthetic-private-task", map[string]string{"handoff_id": id}},
		{"get_work_result", eventEndpoint, eventApp, "producer", "synthetic-private-result", map[string]string{"queue": "jobs", "message_id": work.MessageID}},
	} {
		t.Run(tc.operation, func(t *testing.T) {
			caller := f.caller
			caller.AppID = tc.app
			token, code := f.issueAs(t, caller, api.CreateAgentCallbackRequest{EndpointID: tc.endpoint, ThreadID: tc.thread})
			if code != 201 {
				t.Fatalf("issue: %d", code)
			}
			inv := invocation(token, tc.thread, "inspect", tc.args)
			inv["operation"] = "gregale_" + tc.operation
			if code := f.invokeAs(t, inv, &caller); code != 200 {
				t.Fatalf("invoke: %d", code)
			}
			var data []byte
			var md, ref map[string]string
			if err := f.pool.QueryRow(t.Context(), "SELECT data,metadata FROM managed_realtime_channel_messages WHERE endpoint_id=$1", tc.endpoint).Scan(&data, &md); err != nil {
				t.Fatal(err)
			}
			if json.Unmarshal(data, &ref) != nil || len(ref) != 1 || ref["gregale_inbox_payload"] == "" || bytes.Contains(data, []byte(tc.marker)) {
				t.Fatal("expected only an inbox reference")
			}
			a := state.AgentInboxAddress{AccountID: callbackAccount, AppID: tc.app, EndpointID: tc.endpoint, ThreadID: tc.thread, Kind: "tool_result", MessageID: md["message_id"]}
			body, err := pg.AgentInboxPayload(t.Context(), a, ref["gregale_inbox_payload"])
			if err != nil || !bytes.Contains(body.Data, []byte(tc.marker)) {
				t.Fatalf("private tool result unavailable: %v", err)
			}
		})
	}
}
