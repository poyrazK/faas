package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type functionMapCall struct {
	target  string
	key     string
	inputs  []string
	headers map[string]string
	caller  ServiceCaller
}

// functionMap posts a map to the platform host and answers it as the service
// proxy would, once it had authorized the caller for the callee's binding.
func (f functionResultsFixture) functionMap(t *testing.T, call functionMapCall) (*httptest.ResponseRecorder, api.FunctionMapResponse) {
	t.Helper()
	if call.target == "" {
		call.target = "users"
	}
	if call.caller.AppID == "" {
		call.caller.AppID, call.caller.AccountID = f.caller.ID, f.account.ID
	}
	admit := NewFunctionMapAdmitter(f.store)
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		service, path, alias, ok := parseServiceProxyRequest(r)
		if !ok || !alias || service != f.callee.Slug {
			t.Errorf("map was routed to %s%s (service %q, alias %t)", r.Host, r.URL.Path, service, alias)
		}
		if !admit(w, r, call.caller, ServiceTarget{AppID: f.callee.ID}, path) {
			t.Error("the map admitter did not take the map")
		}
	})
	handler := WithFunctionMapAPI(proxy, func(context.Context, string) (string, error) { return call.caller.AppID, nil }, f.store)
	body := `{"key":` + strconv.Quote(call.key) + `,"inputs":[` + strings.Join(call.inputs, ",") + `]}`
	r := httptest.NewRequest(http.MethodPost, "http://api.svc.gregale:10081/v1/function-maps/"+call.target, strings.NewReader(body))
	r.Header.Set(api.FunctionCallHeader, "1")
	for k, v := range call.headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	var out api.FunctionMapResponse
	if w.Code == http.StatusAccepted {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return w, out
}

func (f functionResultsFixture) results(t *testing.T, caller, query string, ids ...string) (*httptest.ResponseRecorder, api.FunctionResultsResponse) {
	t.Helper()
	body, _ := json.Marshal(api.FunctionResultsRequest{InvocationIDs: ids})
	w := httptest.NewRecorder()
	WithFunctionMapAPI(http.NotFoundHandler(), func(context.Context, string) (string, error) { return caller, nil }, f.store).
		ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://api.svc.gregale:10081/v1/invocations/results"+query, bytes.NewReader(body)))
	var out api.FunctionResultsResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return w, out
}

// adr: 20261225120000
// ADR-20261225120000: each input becomes its own send by the caller, one hop
// on, with none of the map request's own headers.
func TestFunctionMapEnqueuesOneSendPerInput(t *testing.T) {
	f := newFunctionResultsFixture(t)
	w, out := f.functionMap(t, functionMapCall{target: "users?path=%2Fthumb%3Fw%3D1", inputs: []string{`{"n":1}`, `null`, `[3]`}, headers: map[string]string{
		api.AsyncHopHeader: "2", api.ReleaseHeader: "rel", "X-Trace": "kept", "Authorization": "Bearer secret"}})
	if w.Code != http.StatusAccepted || len(out.InvocationIDs) != 3 || out.Refused != nil {
		t.Fatalf("map = %d %s", w.Code, w.Body)
	}
	for i, want := range []string{`{"n":1}`, `null`, `[3]`} {
		inv, err := f.store.InvocationByID(t.Context(), out.InvocationIDs[i])
		if err != nil {
			t.Fatal(err)
		}
		if inv.AppID != f.callee.ID || string(inv.Payload) != want || inv.Path != "/thumb?w=1" || inv.Method != http.MethodPost || inv.DeadlineAt == nil {
			t.Errorf("input %d = %+v", i, inv)
		}
		send, err := f.store.InvocationSend(t.Context(), inv.ID)
		if err != nil || send.SenderAppID != f.caller.ID {
			t.Errorf("input %d send = %+v, %v", i, send, err)
		}
		var headers map[string]string
		_ = json.Unmarshal(inv.Headers, &headers)
		if headers[api.AsyncHopHeader] != "3" || headers[api.FunctionCallHeader] != "1" || headers["X-Trace"] != "kept" {
			t.Errorf("input %d headers = %v", i, headers)
		}
		for _, dropped := range []string{api.FunctionInvokeHeader, api.ReleaseHeader, "Authorization"} {
			if _, kept := headers[dropped]; kept {
				t.Errorf("input %d stored %s", i, dropped)
			}
		}
	}
}

func TestFunctionMapRefusals(t *testing.T) {
	f := newFunctionResultsFixture(t)
	many := make([]string, api.FunctionMapBatchMaxInputs+1)
	for i := range many {
		many[i] = "1"
	}
	for name, tc := range map[string]struct {
		call functionMapCall
		want int
	}{
		"uncallable name": {functionMapCall{target: "elsewhere", inputs: []string{"1"}}, http.StatusBadRequest},
		"bad path":        {functionMapCall{target: "users?path=http://x/", inputs: []string{"1"}}, http.StatusBadRequest},
		"no inputs":       {functionMapCall{}, http.StatusBadRequest},
		"not JSON":        {functionMapCall{inputs: []string{"{"}}, http.StatusBadRequest},
		"too many inputs": {functionMapCall{inputs: many}, http.StatusBadRequest},
		"rehearsal": {functionMapCall{inputs: []string{"1"},
			caller: ServiceCaller{AppID: f.caller.ID, RehearsalRunID: "run"}}, http.StatusForbidden},
	} {
		if w, _ := f.functionMap(t, tc.call); w.Code != tc.want {
			t.Errorf("%s = %d %s, want %d", name, w.Code, w.Body, tc.want)
		}
	}
	free, err := f.store.CreateAccount(t.Context(), "map-free-"+uuid.NewString()+"@example.test", api.PlanFree)
	if err != nil {
		t.Fatal(err)
	}
	app, err := f.store.CreateApp(t.Context(), state.App{AccountID: free.ID, Slug: "free-callee", Type: state.AppTypeFunction, Status: state.AppActive, RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "http://free-callee.internal/", strings.NewReader(`{"inputs":[1]}`))
	r.Header.Set(api.FunctionInvokeHeader, api.FunctionInvokeMap)
	if NewFunctionMapAdmitter(f.store)(w, r, ServiceCaller{AppID: app.ID, AccountID: free.ID}, ServiceTarget{AppID: app.ID}, "/"); w.Code != http.StatusPaymentRequired {
		t.Errorf("free plan = %d %s, want 402", w.Code, w.Body)
	}
}

// An input over the plan's payload size stops the batch there: the ones
// before it run, and the refusal names the first one not admitted.
func TestFunctionMapStopsAtAnOversizedInput(t *testing.T) {
	f := newFunctionResultsFixture(t)
	big := `"` + strings.Repeat("x", api.MustLimitsFor(api.PlanPro).MaxSourceBytesPerInvocation) + `"`
	w, out := f.functionMap(t, functionMapCall{inputs: []string{"1", "2", big, "4"}})
	if w.Code != http.StatusAccepted || len(out.InvocationIDs) != 2 || out.Refused == nil || out.Refused.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("map = %d %s", w.Code, w.Body)
	}
	if w, out = f.functionMap(t, functionMapCall{inputs: []string{big}}); w.Code != http.StatusAccepted || len(out.InvocationIDs) != 0 || out.Refused == nil {
		t.Fatalf("first input oversized = %d %s", w.Code, w.Body)
	}
}

func TestFunctionMapStopsAtAFullBacklog(t *testing.T) {
	f := newFunctionResultsFixture(t)
	route := AsyncRouteRequest{AppID: f.callee.ID, AccountID: f.account.ID, Method: http.MethodPost, Path: "/", SentByAppID: f.caller.ID, MaxPending: 2}
	inputs := []json.RawMessage{json.RawMessage("1"), json.RawMessage("2"), json.RawMessage("3")}
	ids, refused := enqueueFunctionMap(t.Context(), f.store, functionMapEnqueue{route: route, payloadLimit: 100}, inputs)
	if len(ids) != 2 || refused == nil || refused.Code != api.CodePlanAsyncBacklog || refused.Status != http.StatusTooManyRequests {
		t.Fatalf("ids %v, refused %+v; want two admitted and a backlog refusal", ids, refused)
	}
	// Repeating a keyed batch answers with what it stored, full backlog or not.
	keyed := functionMapEnqueue{key: "k", route: route, payloadLimit: 100}
	keyed.route.MaxPending = 4
	first, _ := enqueueFunctionMap(t.Context(), f.store, keyed, inputs)
	again, refused := enqueueFunctionMap(t.Context(), f.store, keyed, inputs)
	if len(first) != 2 || !slices.Equal(first, again) || refused == nil || refused.Code != api.CodePlanAsyncBacklog {
		t.Fatalf("keyed batch = %v, repeated %v, refused %+v", first, again, refused)
	}
	if all, refused := enqueueFunctionMap(t.Context(), f.store, keyed, inputs[:2]); refused != nil || !slices.Equal(first, all) {
		t.Fatalf("wholly stored batch = %v, refused %+v", all, refused)
	}
}

func TestFunctionResultsReturnOnlyFinishedOwnSends(t *testing.T) {
	f := newFunctionResultsFixture(t)
	_, out := f.functionMap(t, functionMapCall{inputs: []string{"0", "1", "2"}})
	ids := out.InvocationIDs
	if w, got := f.results(t, f.caller.ID, "", ids...); w.Code != http.StatusOK || len(got.Results) != 0 || len(got.Missing) != 0 {
		t.Fatalf("running map = %d %s", w.Code, w.Body)
	}
	if _, got := f.results(t, f.other.ID, "?wait=5", ids...); len(got.Missing) != 3 || len(got.Results) != 0 {
		t.Fatalf("another function read the map: %+v", got)
	}
	functionInvocationPoll = 10 * time.Millisecond
	t.Cleanup(func() { functionInvocationPoll = 250 * time.Millisecond })
	go func() {
		time.Sleep(30 * time.Millisecond)
		if _, err := f.store.ClaimInvocation(context.Background(), ids[1], "i-1", 30); err == nil {
			_ = f.store.CompleteInvocation(context.Background(), ids[1], json.RawMessage(`{"ok":1}`))
		}
	}()
	gone := uuid.NewString()
	_, got := f.results(t, f.caller.ID, "?wait=5", ids...)
	if len(got.Results) != 1 || got.Results[0].ID != ids[1] || string(got.Results[0].Result) != `{"ok":1}` {
		t.Fatalf("waited results = %+v", got)
	}
	if _, got = f.results(t, f.caller.ID, "", ids[0], gone); len(got.Missing) != 1 || got.Missing[0] != gone {
		t.Fatalf("missing = %+v", got)
	}
	for name, asked := range map[string][]string{"no ids": nil, "too many ids": make([]string, api.FunctionMapResultsMaxIDs+1)} {
		if w, _ := f.results(t, f.caller.ID, "", asked...); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", name, w.Code)
		}
	}
}

// Inputs that finish close together share one answer, so a map over many short
// calls does not cost a request per result.
// adr: 20261225120000
func TestFunctionResultsGatherNearbyFinishes(t *testing.T) {
	f := newFunctionResultsFixture(t)
	_, out := f.functionMap(t, functionMapCall{inputs: []string{"0", "1", "2"}})
	functionInvocationPoll = 300 * time.Millisecond
	t.Cleanup(func() { functionInvocationPoll = 250 * time.Millisecond })
	finish := func(id string) {
		if _, err := f.store.ClaimInvocation(context.Background(), id, "i-1", 30); err == nil {
			_ = f.store.CompleteInvocation(context.Background(), id, json.RawMessage(`1`))
		}
	}
	finish(out.InvocationIDs[0])
	if _, got := f.results(t, f.caller.ID, "", out.InvocationIDs...); len(got.Results) != 1 {
		t.Fatalf("a read without wait = %+v, want the finished one at once", got)
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		finish(out.InvocationIDs[1])
	}()
	if _, got := f.results(t, f.caller.ID, "?wait=5", out.InvocationIDs...); len(got.Results) != 2 {
		t.Fatalf("waited results = %+v, want both in one answer", got)
	}
	for count, want := range map[int]time.Duration{1: 1, 499: 1, 500: 2, 1000: 4} {
		if got := functionResultsPoll(count); got != want*functionInvocationPoll {
			t.Errorf("poll for %d ids = %s", count, got)
		}
	}
}

// One answer carries at most FunctionMapResultsMaxBytes, but always a result.
func TestSettledInvocationsCutsLargeAnswers(t *testing.T) {
	var states []state.SentInvocationState
	var ids []string
	for i := range 5 {
		id := fmt.Sprint(i)
		ids = append(ids, id)
		states = append(states, state.SentInvocationState{ID: id, State: state.InvocationCompleted, ResultBytes: api.FunctionMapResultsMaxBytes/2 + 1})
	}
	states[0].State = state.InvocationPending
	if done, missing := settledInvocations(states, ids); len(done) != 1 || done[0] != "1" || len(missing) != 0 {
		t.Fatalf("done %v missing %v, want one result per answer", done, missing)
	}
	if !invocationTerminal(state.InvocationExpired) {
		t.Fatal("an expired invocation is never done, so wait() would never end")
	}
}

// adr: 20261225120000
// A caller whose connection broke repeats the batch under its key and gets the
// first request's invocations, even with the backlog now full.
func TestFunctionMapRepeatsAKeyedBatch(t *testing.T) {
	f := newFunctionResultsFixture(t)
	call := functionMapCall{key: "batch-1", inputs: []string{`1`, `1`, `"\u00e9"`}}
	_, first := f.functionMap(t, call)
	_, again := f.functionMap(t, call)
	if len(first.InvocationIDs) != 3 || first.InvocationIDs[0] == first.InvocationIDs[1] || !slices.Equal(first.InvocationIDs, again.InvocationIDs) {
		t.Fatalf("repeated batch = %v, then %v", first.InvocationIDs, again.InvocationIDs)
	}
	longer := call
	longer.inputs = append(slices.Clone(call.inputs), `4`)
	if _, out := f.functionMap(t, longer); len(out.InvocationIDs) != 4 || !slices.Equal(out.InvocationIDs[:3], first.InvocationIDs) {
		t.Fatalf("batch with stored inputs first = %v, want %v and one more", out.InvocationIDs, first.InvocationIDs)
	}
	for name, other := range map[string]functionMapCall{
		"another key":   {key: "batch-2", inputs: call.inputs},
		"another input": {key: "batch-1", inputs: []string{`2`}},
		"another path":  {key: "batch-1", target: "users?path=%2Fother", inputs: call.inputs},
		"no key":        {inputs: call.inputs},
	} {
		if _, out := f.functionMap(t, other); len(out.InvocationIDs) != len(other.inputs) || slices.Contains(first.InvocationIDs, out.InvocationIDs[0]) {
			t.Errorf("%s = %v, want new invocations", name, out.InvocationIDs)
		}
	}
	if w, _ := f.functionMap(t, functionMapCall{key: strings.Repeat("k", api.FunctionMapKeyMaxBytes+1), inputs: call.inputs}); w.Code != http.StatusBadRequest {
		t.Errorf("long key = %d", w.Code)
	}
}

func TestFunctionMapRefusesOnlyTheInputPostgresCannotStore(t *testing.T) {
	f := newFunctionResultsFixture(t)
	w, out := f.functionMap(t, functionMapCall{inputs: []string{`"ok"`, `{"a":"\u0000"}`, `"later"`}})
	if w.Code != http.StatusAccepted || len(out.InvocationIDs) != 1 || out.Refused == nil || out.Refused.Status != http.StatusUnprocessableEntity || !strings.Contains(out.Refused.Detail, "NUL") {
		t.Fatalf("map = %d %s", w.Code, w.Body)
	}
}
