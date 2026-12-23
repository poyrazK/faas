// adr: 20261216063414
package agents_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/appmetrics"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const hostedIssueID = "55555555-5555-4555-8555-555555555555"

type evidenceStore struct {
	*state.MemStore // teststorecheck:allow statetest.Mem does not dispatch the optional trace and log reader overrides
	app             state.App
	deployment      state.Deployment
	reads           int
}

func (s *evidenceStore) AppByID(_ context.Context, id string) (state.App, error) {
	if id != s.app.ID {
		return state.App{}, state.ErrNotFound
	}
	return s.app, nil
}
func (s *evidenceStore) DeploymentByID(_ context.Context, id string) (state.Deployment, error) {
	s.reads++
	if id != s.deployment.ID {
		return state.Deployment{}, state.ErrNotFound
	}
	return s.deployment, nil
}
func (s *evidenceStore) ListIssues(_ context.Context, id string, f state.IssueListFilter, _ state.IssueCursor) (api.ListIssuesResponse, error) {
	s.reads++
	if id != s.app.ID || f.State != "open" {
		return api.ListIssuesResponse{}, state.ErrInvalidArgument
	}
	return api.ListIssuesResponse{Items: []api.Issue{{ID: "i", AppID: id, Title: "Fault for hidden@example.com", EventCount: 8}}}, nil
}
func (s *evidenceStore) GetIssueDetail(_ context.Context, app, id string, since, until time.Time, _ state.IssueDetailCursors) (api.IssueDetail, error) {
	s.reads++
	if app != s.app.ID || until.Sub(since) < 24*time.Hour {
		return api.IssueDetail{}, state.ErrInvalidArgument
	}
	if id != hostedIssueID {
		return api.IssueDetail{}, state.ErrNotFound
	}
	// Quotes double in size at each of the inbox's two JSON encodings.
	event := api.IssueEvent{ExceptionType: "TypeError", Message: "mail hidden@example.com " + strings.Repeat("\"", 2000)}
	for range 32 {
		event.Frames = append(event.Frames, api.IssueFrame{File: "handler.js" + strings.Repeat("\"", 400), InApp: true})
	}
	return api.IssueDetail{Issue: api.Issue{ID: id, AppID: app, Title: "Fault"}, Releases: []api.IssueRelease{{DeploymentID: s.deployment.ID}},
		Events: []api.IssueOccurrence{{DeploymentID: s.deployment.ID, VerifiedConsumerID: "hidden", IssueEvent: event}}}, nil
}
func (s *evidenceStore) ListLogEvents(_ context.Context, f state.LogEventFilter) ([]state.LogEvent, bool, error) {
	s.reads++
	if f.AccountID != s.app.AccountID || f.AppID != s.app.ID || f.Timeout <= 0 || f.Limit > 3 || f.Query != "timeout" {
		return nil, false, state.ErrInvalidArgument
	}
	return []state.LogEvent{{AccountID: f.AccountID, AppID: f.AppID, Message: "timeout hidden@example.com", Fields: json.RawMessage(`{"x":"hidden"}`)}}, true, nil
}
func (s *evidenceStore) ListSelectedTraceRequests(_ context.Context, a sqlc.ListSelectedTraceRequestsParams) ([]sqlc.ListSelectedTraceRequestsRow, error) {
	s.reads++
	if len(a.AppIds) != 1 || uuid.UUID(a.AppIds[0].Bytes).String() != s.app.ID {
		return nil, state.ErrInvalidArgument
	}
	return []sqlc.ListSelectedTraceRequestsRow{{AppID: a.AppIds[0], Status: 503, Route: "hidden"}}, nil
}

func TestAgentObservations(t *testing.T) {
	f, _ := newToolFixture(t)
	id := uuid.NewString()
	store := &evidenceStore{MemStore: state.NewMemStore(), app: state.App{ID: id, AccountID: callbackAccount, Slug: "demo", Status: state.AppActive},
		deployment: state.Deployment{ID: uuid.NewString(), AppID: id, CommitSHA: "hidden", Status: state.DeployFailed}}
	ep := f.inbox.endpoints["ep-1"]
	ep.Enabled = true
	ep.AppID = id
	f.inbox.endpoints[ep.ID] = ep
	f.h.Observations = &agents.Observations{
		Store: store,
		Health: func(context.Context, state.Account, state.App) api.AppHealthResponse {
			store.reads++
			return api.AppHealthResponse{Status: "unhealthy", EvaluatedAt: time.Now().UTC().Format(time.RFC3339)}
		},
		Metrics: func(context.Context, string, string) (api.AppMetricsResponse, string) {
			store.reads++
			return api.AppMetricsResponse{RequestCount: 19}, appmetrics.SourcePrometheus
		},
		Previous: func(context.Context, string, state.Deployment) (*state.Deployment, error) {
			return &state.Deployment{ID: uuid.NewString(), AppID: id}, nil
		},
		Logs: func() state.LogEventStore { return store },
	}
	caller := keyCaller(callbackAccount)
	allowed := true
	caller.Observe = func(_ context.Context, app state.App, route string) bool {
		return allowed && app.ID == id && strings.HasPrefix(route, "GET /v1/")
	}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: ep.ID, ThreadID: "thread"})
	run := func(op string, args map[string]string) string {
		t.Helper()
		inv := invocation(token, "thread", uuid.NewString(), args)
		inv["operation"] = "gregale_" + op
		before := len(f.inbox.messages)
		if code := f.invokeAs(t, inv, &caller); code != 200 || len(f.inbox.messages) != before+1 {
			t.Fatal(op, code)
		}
		return resultText(t, f.inbox.messages[before])
	}
	empty := map[string]string{}
	dep := map[string]string{"deployment_id": store.deployment.ID}
	trace := map[string]string{"trace_id": "123456789012345678901234567890ab"}
	logs := map[string]string{"query": "timeout"}
	issue := map[string]string{"issue_id": hostedIssueID}
	for _, tc := range []struct {
		op   string
		args map[string]string
		want string
	}{
		{"get_app_health", empty, "unhealthy"}, {"search_logs", logs, "timeout"}, {"query_metrics", empty, `"requests":19`},
		{"get_trace", trace, "503"}, {"list_issues", empty, "Fault"}, {"get_issue", issue, "handler.js"}, {"get_issue", issue, "previous_release_id"}, {"get_deployment_diff", dep, "commit"}, {"diagnose_failure", dep, "unhealthy"},
	} {
		body := run(tc.op, tc.args)
		if !strings.Contains(body, tc.want) || strings.Contains(body, "hidden") {
			t.Fatal(tc.op, body)
		}
	}
	previous := f.h.Observations.Previous
	f.h.Observations.Previous = func(context.Context, string, state.Deployment) (*state.Deployment, error) {
		return nil, state.ErrConflict
	}
	if body := run("get_issue", issue); !strings.Contains(body, "handler.js") || !strings.Contains(body, `"previous_release"`) {
		t.Fatal("failed baseline lookup lost the issue or went unnamed", body)
	}
	f.h.Observations.Previous = previous
	f.h.Observations.RecoveryEnabled = true
	store.deployment.Status, store.deployment.TrafficPercent = state.DeployLive, 100
	health := api.AppHealthResponse{AppID: id, Scope: api.DefaultEnvScope, Status: "healthy", EvaluatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		ValidForSeconds: 60, ServingDeploymentIDs: []string{store.deployment.ID}, Capacity: api.AppHealthCapacity{Known: true, Ready: 1, Required: 1}}
	f.h.Observations.Health = func(context.Context, state.Account, state.App) api.AppHealthResponse { store.reads++; return health }
	checkServing := func(want bool) {
		t.Helper()
		body := run("verify_release", dep)
		if strings.Contains(body, `"verified_serving":true`) != want || !strings.Contains(body, `"application_response_verified":false`) {
			t.Fatal("serving check", body)
		}
	}
	checkServing(true)
	health.Capacity.Ready = 0
	checkServing(false)
	health.Capacity.Ready = 1
	health.ServingDeploymentIDs = append(health.ServingDeploymentIDs, uuid.NewString())
	checkServing(false)
	health.ServingDeploymentIDs = health.ServingDeploymentIDs[:1]
	health.EvaluatedAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	checkServing(false)
	before := store.reads
	allowed = false
	run("get_app_health", empty)
	run("search_logs", logs)
	allowed = true
	run("query_metrics", map[string]string{"range": "1y"})
	run("list_issues", map[string]string{"account_id": "other"})
	run("get_trace", map[string]string{"trace_id": "not-a-trace"})
	run("get_issue", map[string]string{"issue_id": "not-an-issue"})
	caller.AppID = id
	run("get_app_health", map[string]string{"app": "other"})
	run("search_logs", logs)
	run("get_issue", issue)
	run("get_trace", trace)
	if store.reads != before {
		t.Fatal("unauthorized or malformed request read evidence")
	}
	store.deployment.AppID = uuid.NewString()
	if got := run("get_deployment_diff", dep); !strings.Contains(got, "unavailable") {
		t.Fatal("cross app deployment", got)
	}
}

type testMCPInbox struct{ *fakeInbox }

func (inbox testMCPInbox) AppendAgentInboxSubscription(ctx context.Context, endpoint string, data []byte, key string, metadata map[string]string, register func(context.Context, pgx.Tx) error) (state.ManagedRealtimeChannelMessage, error) {
	if err := register(ctx, nil); err != nil {
		return state.ManagedRealtimeChannelMessage{}, err
	}
	return inbox.AppendManagedRealtimeChannelMetadata(ctx, endpoint, api.AgentInboxChannel, data, false, key, metadata)
}

func TestAgentMCPSubscription(t *testing.T) {
	for _, events := range []bool{true, false} {
		f, _ := newToolFixture(t)
		f.h.Inbox = testMCPInbox{f.inbox}
		ep := f.inbox.endpoints["ep-1"]
		ep.Enabled = true
		f.inbox.endpoints[ep.ID] = ep
		kinds := []string{api.AgentCallbackKindToolResult}
		if events {
			kinds = append(kinds, api.AgentCallbackKindEvent)
		}
		token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: ep.ID, ThreadID: "thread", Kinds: kinds})
		caller := keyCaller(callbackAccount)
		var thread agentmcp.Thread
		registered := false
		var send agentmcp.Send
		f.h.DeliverMCP = func(_ context.Context, s agentmcp.Send) error { send = s; return nil }
		f.h.InvokeMCP = func(_ context.Context, target agentmcp.Thread, r agentmcp.Request) (any, error) {
			if r.Notify != events {
				t.Fatal("event permission")
			}
			thread = target
			initial := map[string]string{"action_id": "a", "status": "pending"}
			if !events {
				return initial, nil
			}
			return agentmcp.Subscription{Receipt: initial, Register: func(context.Context, pgx.Tx) error {
				if len(f.inbox.messages) != 0 {
					t.Fatal("receipt became visible before registration")
				}
				registered = true
				return nil
			}}, nil
		}
		inv := invocation(token, "thread", "ask", map[string]any{"connection_id": uuid.NewString(), "name": "publish", "arguments": map[string]any{}})
		inv["operation"] = agentmcp.Propose
		if code := f.invokeAs(t, inv, &caller); code != 200 || registered != events || len(f.inbox.messages) != 1 {
			t.Fatal("subscription", code)
		}
		if strings.Contains(string(f.inbox.messages[0].Data), `"subscription":true`) != events {
			t.Fatal("wrong receipt type")
		}
		if !events {
			continue
		}
		if err := f.h.DeliverMCPNotifications(t.Context()); err != nil || send == nil {
			t.Fatal("worker", err)
		}
		notice := agentmcp.Notice{ID: "a", Status: "completed", Digest: "digest"}
		for range 2 {
			if err := send(t.Context(), thread, "ask", notice); err != nil {
				t.Fatal(err)
			}
		}
		if len(f.inbox.messages) != 2 || !strings.Contains(string(f.inbox.messages[1].Data), "completed") || !strings.Contains(string(f.inbox.messages[1].Data), `"tool_call_id":"ask"`) {
			t.Fatal("event", len(f.inbox.messages))
		}
		f.enabled[callbackAccount] = false
		if send(t.Context(), thread, "ask", notice) == nil {
			t.Fatal("delivered to disabled account")
		}
	}
}
