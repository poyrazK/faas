package agents_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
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
		if (w.Header().Get("Gregale-Inbox-Status") == "gone") != (want == 404) {
			t.Fatalf("wrong terminal signal for status %d", w.Code)
		}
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

func TestPrivateAgentInboxEventRequiresLiveCallback(t *testing.T) {
	f := newInputFixture(t)
	pg := state.NewPgStore(f.pool).WithAgentPayloadKeys(f.keys)
	f.h.Revocations = f.store
	now := time.Now()
	const thread = "mcp-notice"
	ctx := state.WithPrivateAgentInbox(t.Context(), state.AgentInboxGrant{AccountID: callbackAccount, IssuedAt: now.Add(-time.Minute)})
	appendEvent := func(id string, expiresAt time.Time) error {
		md := map[string]string{"thread_id": thread, "message_id": id, "kind": api.AgentCallbackKindEvent}
		_, err := pg.AppendManagedRealtimeChannelMetadata(state.WithAgentInboxEventDeadline(ctx, expiresAt),
			eventEndpoint, api.AgentInboxChannel, []byte(`{"status":"denied"}`), false, id, md)
		return err
	}
	if err := appendEvent("evt-live", now.Add(time.Hour)); err != nil {
		t.Fatal("publish live event", err)
	}
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "UPDATE managed_realtime_endpoints SET enabled=false WHERE id=$1", eventEndpoint); err != nil {
		t.Fatal(err)
	}
	var lockError *pgconn.PgError
	if err := appendEvent("evt-busy", now.Add(time.Hour)); !errors.As(err, &lockError) || lockError.Code != "55P03" {
		t.Fatalf("publication should retry while the endpoint changes: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := appendEvent("evt-disabled", now.Add(time.Hour)); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("disabled endpoint", err)
	}
	f.sql(t, "UPDATE managed_realtime_endpoints SET enabled=true WHERE id=$1", eventEndpoint)
	if err := appendEvent("evt-expired", now.Add(-time.Second)); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("expired event", err)
	}
	if f.revoke(t, callbackAccount, eventEndpoint, thread) != 200 {
		t.Fatal("revoke failed")
	}
	if err := appendEvent("evt-revoked", now.Add(time.Hour)); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("revoked event", err)
	}
	var messages, payloads int
	err = f.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM managed_realtime_channel_messages),
		(SELECT count(*) FROM agent_inbox_payloads)`).Scan(&messages, &payloads)
	if err != nil || messages != 1 || payloads != 1 {
		t.Fatalf("expected one published event and payload, got %d and %d: %v", messages, payloads, err)
	}
}

func TestHostedApprovalInboxEventRequiresLiveKey(t *testing.T) {
	f := newInputFixture(t)
	pg := state.NewPgStore(f.pool).WithAgentPayloadKeys(f.keys)
	ctx := t.Context()
	owner := callbackAccount
	org, err := pg.CreateOrg(ctx, state.Org{
		Slug: state.PersonalOrgSlug(owner), Personal: true, PersonalOwnerAccountID: &owner,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := pg.CreateAPIKey(ctx, callbackAccount, hash, "approval-agent", []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	scope := state.HostedApprovalScope{
		AccountID: callbackAccount, OrgID: org.ID, KeyID: key.ID, AppID: eventApp,
		EndpointID: eventEndpoint, ThreadID: "approval-notice", IssuedAt: now, ExpiresAt: now.Add(time.Hour),
	}
	ctx = state.WithPrivateAgentInbox(ctx, state.AgentInboxGrant{AccountID: scope.AccountID, IssuedAt: scope.IssuedAt})
	ctx = state.WithHostedApprovalInboxEvent(ctx, scope, nil)
	appendEvent := func(id string) error {
		md := map[string]string{"thread_id": scope.ThreadID, "message_id": id, "kind": api.AgentCallbackKindEvent}
		_, err := pg.AppendManagedRealtimeChannelMetadata(ctx, scope.EndpointID, api.AgentInboxChannel,
			[]byte(`{"status":"approved"}`), false, id, md)
		return err
	}
	if err := appendEvent("evt-current"); err != nil {
		t.Fatal("publish event with current key", err)
	}
	f.sql(t, "UPDATE api_keys SET expires_at=$2 WHERE id=$1", key.ID, now.Add(-time.Minute))
	if err := appendEvent("evt-expired-key"); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("publish event with expired key", err)
	}
	f.sql(t, "UPDATE api_keys SET expires_at=NULL, status='revoked', revoked_at=clock_timestamp() WHERE id=$1", key.ID)
	if err := appendEvent("evt-revoked-key"); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("publish event with revoked key", err)
	}
	var messages, payloads int
	err = f.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM managed_realtime_channel_messages),
		(SELECT count(*) FROM agent_inbox_payloads)`).Scan(&messages, &payloads)
	if err != nil || messages != 1 || payloads != 1 {
		t.Fatalf("expected one published event and payload, got %d and %d: %v", messages, payloads, err)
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

func TestPrivateAgentInboxAsyncOutputs(t *testing.T) {
	f := newInputFixture(t)
	pg := state.NewPgStore(f.pool).WithAgentPayloadKeys(f.keys)
	f.h.Inbox = pg
	ctx := t.Context()
	end := runEnd("run", "t-1", "run", f.now)
	end.Callback.EndpointID = eventEndpoint
	end.Result = json.RawMessage(`{"text":"private-run-output"}`)
	runs := &fakeRunCallbacks{ends: []agentstore.RunCallbackEnd{end}, delivered: map[string]bool{}, markErr: errors.New("lost acknowledgement")}
	f.h.RunCallbacks = runs
	if _, err := f.h.DeliverRunCallbacks(ctx); err == nil {
		t.Fatal("expected lost acknowledgement")
	}
	runs.markErr = nil
	if n, err := f.h.DeliverRunCallbacks(ctx); err != nil || n != 1 {
		t.Fatalf("run retry: %d %v", n, err)
	}
	feed := &taskFeed{
		link: state.ExecutionTaskInvocation{AccountID: callbackAccount, ExecutionID: "task", Callback: &state.ExecutionTaskCallback{
			EndpointID: eventEndpoint, ThreadID: "t-1", ToolCallID: "task", IssuedAt: f.now}},
		row: state.Execution{ID: "task", Status: api.ExecutionStatusSucceeded, Result: json.RawMessage(`{"text":"private-task-output"}`)},
	}
	f.h.TaskCallbacks, f.h.TaskExecutions = feed, feed
	if n, err := f.h.DeliverTaskCallbacks(ctx); err != nil || n != 1 {
		t.Fatalf("task: %d %v", n, err)
	}

	_, _, sessions := newSandboxFixture(t)
	f.h.BrowserSessions = sessions
	zero := 0
	stdout, _ := json.Marshal(api.SandboxExecResult{Stdout: "private-shell-output"})
	sessions.ends = []agentstore.SandboxActionEnd{
		actionEnd("a-1", "sbx-1", "browser", "navigate", 1, &zero, `{"url":"https://example.test","status":200,"title":"private-browser-output"}`),
		actionEnd("e-1", "sbx-exec", "shell", "exec", 1, &zero, string(stdout)),
	}
	for i := range sessions.ends {
		sessions.ends[i].Call.EndpointID = eventEndpoint
		sessions.ends[i].Call.IssuedAt = f.now
	}
	if n, err := f.h.DeliverSandboxActions(ctx); err != nil || n != 2 {
		t.Fatalf("actions: %d %v", n, err)
	}
	var count int
	if err := f.pool.QueryRow(ctx, "select count(*) from agent_inbox_payloads").Scan(&count); err != nil || count != 4 {
		t.Fatalf("want exactly four sealed replies after redelivery: %d %v", count, err)
	}
	for _, call := range []string{"run", "task", "browser", "shell"} {
		mid := "rap-tool-result-" + call
		var data []byte
		if err := f.pool.QueryRow(ctx, "SELECT data FROM managed_realtime_channel_messages WHERE metadata->>'message_id'=$1", mid).Scan(&data); err != nil {
			t.Fatal(err)
		}
		var ref map[string]string
		if json.Unmarshal(data, &ref) != nil || len(ref) != 1 || ref["gregale_inbox_payload"] == "" {
			t.Fatalf("%s reply was not private", call)
		}
		addr := state.AgentInboxAddress{EndpointID: eventEndpoint, AccountID: callbackAccount, AppID: eventApp, ThreadID: "t-1", MessageID: mid, Kind: "tool_result"}
		opened, err := pg.AgentInboxPayload(ctx, addr, ref["gregale_inbox_payload"])
		if err != nil || !bytes.Contains(opened.Data, []byte("private-"+call+"-output")) {
			t.Fatalf("could not recover %s output: %v", call, err)
		}
	}
}

func TestDeferredReplyOwnsInboxAndOriginalGrant(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	ctx := t.Context()
	store := &fakeStore{}
	access := &fakeCallbackAccess{member: true, revision: 7, status: state.AccountActive}
	f.h.Inbox, f.h.Store, f.h.Access = pg, store, access
	caller := f.caller
	caller.Issuer = func(state.ManagedRealtimeEndpoint) (agents.CallbackIssuer, *api.Problem) {
		return agents.CallbackIssuer{OrgID: "org", AccountID: "issuer", Revision: access.revision}, nil
	}
	const thread = "deferred:one"
	token, code := f.issueAs(t, caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread})
	if code != 201 {
		t.Fatal(code)
	}
	call := strings.Repeat("long:", 20)
	request := runInvocation(token, thread, call, map[string]string{"agent": "reviewer"})
	for range 2 {
		if code := f.invokeAs(t, request, &caller); code != 200 {
			t.Fatalf("admission/retry: %d", code)
		}
	}
	if store.admission.Callback == nil {
		t.Fatal("missing run callback")
	}
	original := *store.admission.Callback
	if code := f.invokeAs(t, runInvocation(token, thread, call, map[string]string{"agent": "other"}), &caller); code != 409 {
		t.Fatalf("changed arguments: %d", code)
	}
	expectToolCallConflict(t, f, thread, "claim_work", call, map[string]any{"queue": "jobs", "wait_seconds": 120})
	id := agentinbox.MessageID(agentinbox.ResultPrefix, call)
	alias := strings.TrimPrefix(id, agentinbox.ResultPrefix)
	req := state.AgentQueueRequest{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: thread,
		CallID: alias, Operation: state.AgentClaimWork, Queue: "jobs", Wait: 120, IssuedAt: f.now}
	if _, err := pg.AgentQueue(ctx, req); !errors.Is(err, state.ErrAgentQueueCall) {
		t.Fatalf("alias wait: %v", err)
	}
	if code, _ := f.post(t, token, toolResult(id, "{}")); code != 409 {
		t.Fatalf("direct post: %d", code)
	}
	end := runEnd("test", thread, call, f.now)
	end.Callback = original
	runs := &fakeRunCallbacks{ends: []agentstore.RunCallbackEnd{end}, delivered: map[string]bool{}}
	// Resolve the reservation through a fresh store, as on a second apid.
	fresh := state.NewPgStore(f.pool).WithAgentPayloadKeys(f.keys)
	f.h.WorkQueues, f.h.Inbox, f.h.RunCallbacks = fresh, fresh, runs
	if n, err := f.h.DeliverRunCallbacks(ctx); err != nil || n != 1 {
		t.Fatalf("delivery: %d %v", n, err)
	}
	var raw []byte
	if err := f.pool.QueryRow(ctx, "SELECT data FROM managed_realtime_channel_messages WHERE metadata->>'message_id'=$1", id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var ref map[string]string
	if err := json.Unmarshal(raw, &ref); err != nil || ref["gregale_inbox_payload"] == "" {
		t.Fatal("missing reference", err)
	}
	ref["endpoint_id"], ref["message_id"], ref["thread_id"], ref["kind"] = eventEndpoint, id, thread, "tool_result"
	body, _ := json.Marshal(ref)
	resolve := func(want int) {
		t.Helper()
		w := httptest.NewRecorder()
		f.h.ResolveInboxPayload(w, httptest.NewRequest("POST", "/", bytes.NewReader(body)), caller)
		if w.Code != want {
			t.Fatalf("resolve: got %d want %d", w.Code, want)
		}
	}
	resolve(200)
	access.revision++
	resolve(404)
	if code := f.invokeAs(t, request, &caller); code != 404 {
		t.Fatalf("changed membership: %d", code)
	}
}

func TestDeferredReplyRejectedBeforeDelivery(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	access := &fakeCallbackAccess{member: true, revision: 1, status: state.AccountActive}
	store := &fakeStore{}
	f.h.Inbox, f.h.Store, f.h.Access = pg, store, access
	caller := f.caller
	caller.Issuer = func(state.ManagedRealtimeEndpoint) (agents.CallbackIssuer, *api.Problem) {
		return agents.CallbackIssuer{OrgID: "org", AccountID: "issuer", Revision: access.revision}, nil
	}
	token, code := f.issueAs(t, caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "worker"})
	if code != 201 {
		t.Fatal(code)
	}
	if code := f.invokeAs(t, runInvocation(token, "worker", "run", map[string]string{"agent": "reviewer"}), &caller); code != 200 {
		t.Fatal(code)
	}
	end := runEnd("lost", "worker", "run", f.now)
	end.Callback = *store.admission.Callback
	f.h.RunCallbacks = &fakeRunCallbacks{ends: []agentstore.RunCallbackEnd{end}, delivered: map[string]bool{}}
	access.member = false
	if _, err := f.h.DeliverRunCallbacks(t.Context()); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := f.pool.QueryRow(t.Context(), "select count(*) from agent_inbox_payloads").Scan(&count); err != nil || count != 0 {
		t.Fatalf("revoked publication: %d %v", count, err)
	}
}

func TestDeferredReplyAllowsOnlyOriginalSleep(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.Inbox, f.h.Sleeps = pg, pg
	ctx := t.Context()
	const thread, call = "sleep:test", "wake"
	token, status := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread})
	if status != 201 {
		t.Fatal(status)
	}
	if code := f.invoke(t, invocation(token, thread, call, map[string]any{"seconds": 120})); code != 200 {
		t.Fatal(code)
	}
	expectToolCallConflict(t, f, thread, "claim_work", call, map[string]any{"queue": "jobs", "wait_seconds": 60})
	f.sql(t, "UPDATE managed_realtime_schedules SET deliver_at=now()-interval '1 second' WHERE endpoint_id=$1", eventEndpoint)
	rows, err := pg.ListDueManagedRealtimeSchedules(ctx, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("due schedules = %d, %v", len(rows), err)
	}
	proof, err := f.h.AuthorizeAgentSleep(ctx, rows[0])
	if err != nil {
		t.Fatal(err)
	}
	ctx = state.WithAgentDeferredReply(ctx, proof)
	other := rows[0]
	other.ID = "other"
	if _, err := pg.PublishManagedRealtimeSchedule(ctx, other); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("different schedule: %v", err)
	}
	if _, err := pg.PublishManagedRealtimeSchedule(ctx, rows[0]); err != nil {
		t.Fatalf("wake: %v", err)
	}
}

func TestSensitiveHostedResultsUsePrivateInbox(t *testing.T) {
	f := newEventFixture(t, "")
	pg := state.NewPgStore(f.pool).WithAgentPayloadKeys(f.keys)
	f.h.Inbox = pg
	f.h.Observations = &agents.Observations{Store: pg, PostgresEnabled: true, StorageEnabled: func() bool { return true }, StorageLinks: true}
	caller := keyCaller(callbackAccount)
	caller.KeyID = uuid.NewString()
	bucket := uuid.NewString()
	storage := &storageFixture{b: state.ObjectBucket{ID: bucket}, version: uuid.NewString()}
	caller.Storage = storage
	caller.Observe = func(context.Context, state.App, string) bool { return true }
	const secret = "sensitive-hosted-result"
	const databaseID = "orders-db"
	caller.Postgres = &agents.PostgresAccess{
		Bindings: func(context.Context, state.App) ([]agents.PostgresBinding, error) {
			return []agents.PostgresBinding{{ID: databaseID, BindingID: uuid.NameSpaceOID.String()}}, nil
		},
		Query: func(context.Context, string, api.ManagedPostgresQueryRequest) (api.ManagedPostgresQueryResponse, error) {
			value := secret
			return api.ManagedPostgresQueryResponse{DatabaseID: databaseID,
				Columns: []api.ManagedPostgresQueryColumn{{Name: "value"}}, Rows: [][]*string{{&value}}, RowCount: 1}, nil
		},
	}
	f.h.InvokeMCP = func(context.Context, agentmcp.Thread, agentmcp.Request) (any, error) {
		return map[string]string{"result": secret}, nil
	}
	const thread = "private-results"
	token, code := f.issueAs(t, caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread})
	if code != 201 {
		t.Fatal("issue callback", code)
	}
	cases := []struct {
		operation string
		args      map[string]string
		marker    string
		access    state.AgentInboxAccess
	}{
		{"gregale_query_postgres", map[string]string{"database_id": databaseID, "sql": "select value"}, secret,
			state.AgentInboxAccess{Scope: api.ScopeDataRead, AppID: eventApp}},
		{agentmcp.Status, map[string]string{"action_id": uuid.NewString()}, secret, state.AgentInboxAccess{}},
		{"gregale_create_download_link", map[string]string{"bucket_id": bucket, "key": "reports/private"}, "https://objects.example.test/file",
			state.AgentInboxAccess{Scope: api.ScopeStorageRead, AppID: eventApp, BucketID: bucket, IssuerKeyID: caller.KeyID}},
	}
	for _, tt := range cases {
		inv := invocation(token, thread, tt.operation, tt.args)
		inv["operation"] = tt.operation
		if code := f.invokeAs(t, inv, &caller); code != 200 {
			t.Fatal(tt.operation, code)
		}
		if tt.access.Scope == api.ScopeStorageRead {
			if code := f.invokeAs(t, inv, &caller); code != 200 || storage.links != 1 {
				t.Fatal("link retry changed the receipt or signed again", code, storage.links)
			}
			inv["arguments"] = map[string]string{"bucket_id": bucket, "key": "reports/different"}
			if code := f.invokeAs(t, inv, &caller); code != 409 || storage.links != 1 {
				t.Fatal("changed link request reached the signer", code, storage.links)
			}
		}
	}
	history, err := pg.ReadManagedRealtimeChannelHistory(t.Context(), eventEndpoint, api.AgentInboxChannel, 0, 10)
	if err != nil || len(history.Messages) != len(cases) {
		t.Fatal("read receipts", err)
	}
	for i, msg := range history.Messages {
		var ref map[string]string
		if err := json.Unmarshal(msg.Data, &ref); err != nil || len(ref) != 1 || ref["gregale_inbox_payload"] == "" {
			t.Fatal("results must be sealed before entering realtime history", err)
		}
		payload, err := pg.AgentInboxPayload(t.Context(), state.AgentInboxAddress{
			AccountID: callbackAccount, AppID: eventApp, EndpointID: eventEndpoint, ThreadID: thread,
			MessageID: msg.Metadata["message_id"], Kind: api.AgentCallbackKindToolResult,
		}, ref["gregale_inbox_payload"])
		tt := cases[i]
		if err != nil || payload.Grant.Access != tt.access || !bytes.Contains(payload.Data, []byte(tt.marker)) {
			t.Fatal("private payload or authorization did not round-trip", err, payload.Grant.Access)
		}
		for _, allow := range []bool{false, true} {
			reader := caller
			reader.AuthorizeInboxAccess = func(_ context.Context, access state.AgentInboxAccess) error {
				if allow && access == tt.access {
					return nil
				}
				return state.ErrNotFound
			}
			for k, v := range msg.Metadata {
				ref[k] = v
			}
			ref["endpoint_id"] = eventEndpoint
			body, _ := json.Marshal(ref)
			rec := httptest.NewRecorder()
			f.h.ResolveInboxPayload(rec, httptest.NewRequest("POST", "/", bytes.NewReader(body)), reader)
			want := 404
			if allow || tt.access.Scope == "" {
				want = 200
			}
			if rec.Code != want || strings.Contains(rec.Body.String(), tt.marker) != (want == 200) {
				t.Fatal(tt.operation, allow, rec.Code)
			}
		}
	}
}
