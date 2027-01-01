package agenttraces_test

// adr: 20261228150000

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/onebox-faas/faas/pkg/agenttrace/intake"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agenttraces"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	jsonOne = `{"resourceSpans":[{"scopeSpans":[{"spans":[{"traceId":"` + traceID + `","spanId":"00f067aa0ba902b7","name":"chat","kind":3,"unknown":1,
		"startTimeUnixNano":"1798459200000000000","endTimeUnixNano":"1798459201000000000",
		"attributes":[{"key":"gen_ai.operation.name","value":{"stringValue":"chat"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":"12"}},
			{"key":"gen_ai.input.messages","value":{"stringValue":"hello"}}]}]}]}]}`
)

type fakeStore struct {
	account agentstore.ExternalTraceAccount
	added   []intake.Span
	limits  agentstore.ExternalTraceLimits
	result  agentstore.ExternalTraceResult
	filter  agentstore.ExternalTraceFilter
	traces  []agentstore.ExternalTrace
	err     error
	hold    chan struct{}
	scoreFakes
}

func (f *fakeStore) ExternalTraceAccount(context.Context, string) (agentstore.ExternalTraceAccount, error) {
	if f.hold != nil {
		<-f.hold
	}
	return f.account, f.err
}
func (f *fakeStore) SetExternalTraceContent(_ context.Context, _ string, on bool) error {
	f.account.RecordContent = on
	return f.err
}
func (f *fakeStore) AddExternalSpans(_ context.Context, _ string, spans []intake.Span, limits agentstore.ExternalTraceLimits) (agentstore.ExternalTraceResult, error) {
	f.added, f.limits = spans, limits
	return f.result, f.err
}
func (f *fakeStore) ExternalTraces(_ context.Context, _ string, q agentstore.ExternalTraceFilter) ([]agentstore.ExternalTrace, error) {
	f.filter = q
	return f.traces, f.err
}
func (f *fakeStore) ExternalTrace(context.Context, string, string) (agentstore.ExternalTrace, []agentstore.ExternalSpan, error) {
	return agentstore.ExternalTrace{ID: traceID, Spans: 1}, []agentstore.ExternalSpan{{Span: intake.Span{ID: "00f067aa0ba902b7", Kind: "tool"}, HasContent: true}}, f.err
}
func (f *fakeStore) ExternalSpanContent(context.Context, string, string, string) (agentstore.ExternalSpanContent, error) {
	return agentstore.ExternalSpanContent{Input: "in", RecordedAt: time.Now()}, f.err
}
func (f *fakeStore) DeleteExternalTrace(context.Context, string, string) error { return f.err }
func (f *fakeStore) ExternalDailyStats(context.Context, string, string, time.Time) ([]api.AgentDayStats, error) {
	return []api.AgentDayStats{{Day: "2026-12-27", Runs: 3}}, f.err
}
func (f *fakeStore) ExternalTraceStats(context.Context, string, string, time.Time) ([]api.AgentTraceStats, error) {
	return []api.AgentTraceStats{{Agent: "a"}}, f.err
}

func newHandler(s *fakeStore, on bool) *agenttraces.Handler {
	return &agenttraces.Handler{Store: s, Enabled: func(state.Account) bool { return on }, Audit: func(context.Context, string, string, map[string]any) {},
		Now:    func() time.Time { return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) },
		Failed: func(context.Context, string, error) *api.Problem { return api.ErrInternal("") }}
}

type route func(*agenttraces.Handler, http.ResponseWriter, *http.Request, state.Account)

func call(h *agenttraces.Handler, serve route, plan api.Plan, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	serve(h, rec, r, state.Account{ID: "a", Plan: plan})
	return rec
}

func export(contentType, encoding string, body []byte) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/v1/agent-traces/v1/traces", bytes.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	r.Header.Set("Content-Encoding", encoding)
	return r
}

func zipped(body []byte) []byte {
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	_, _ = zw.Write(body)
	_ = zw.Close()
	return out.Bytes()
}

func protoExport(t *testing.T, n int) []byte {
	t.Helper()
	ss := &tracepb.ScopeSpans{}
	for i := range n {
		ss.Spans = append(ss.Spans, &tracepb.Span{TraceId: []byte("0123456789abcdef"), SpanId: []byte{1, 0, 0, 0, 0, 0, byte(i >> 8), byte(i)}, StartTimeUnixNano: 1})
	}
	raw, err := proto.Marshal(&coltracepb.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{ScopeSpans: []*tracepb.ScopeSpans{ss}}}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestIngest(t *testing.T) {
	const pb = "application/x-protobuf"
	for name, tc := range map[string]struct {
		request *http.Request
		plan    api.Plan
		result  agentstore.ExternalTraceResult
		status  int
		stored  int
		say     string
	}{
		"JSON":             {export("application/json; charset=utf-8", "", []byte(jsonOne)), api.PlanPro, agentstore.ExternalTraceResult{Stored: 1}, 200, 1, ""},
		"protobuf, gzip":   {export(pb, "gzip", zipped(protoExport(t, 2))), api.PlanHobby, agentstore.ExternalTraceResult{Stored: 2}, 200, 2, ""},
		"empty":            {export(pb, "", nil), api.PlanPro, agentstore.ExternalTraceResult{}, 200, 0, ""},
		"partly refused":   {export(pb, "", protoExport(t, 2)), api.PlanPro, agentstore.ExternalTraceResult{Stored: 1, OverQuota: 1, MonthSpans: 300_000}, 200, 2, "refused until 2027-01-01"},
		"text left out":    {export(pb, "", protoExport(t, 1)), api.PlanPro, agentstore.ExternalTraceResult{Stored: 1, ContentFull: true}, 200, 1, "without it"},
		"all refused":      {export(pb, "", protoExport(t, 2)), api.PlanPro, agentstore.ExternalTraceResult{OverQuota: 2, MonthSpans: 300_000}, 403, 2, "agent_trace_quota"},
		"Free":             {export(pb, "", protoExport(t, 1)), api.PlanFree, agentstore.ExternalTraceResult{}, 403, 0, "does not include"},
		"not protobuf":     {export(pb, "", []byte("hello")), api.PlanPro, agentstore.ExternalTraceResult{}, 400, 0, ""},
		"not JSON":         {export("application/json", "", []byte("{")), api.PlanPro, agentstore.ExternalTraceResult{}, 400, 0, ""},
		"not gzip":         {export(pb, "gzip", []byte("hello")), api.PlanPro, agentstore.ExternalTraceResult{}, 400, 0, ""},
		"other encoding":   {export(pb, "zstd", nil), api.PlanPro, agentstore.ExternalTraceResult{}, 415, 0, ""},
		"gRPC":             {export("application/grpc", "", nil), api.PlanPro, agentstore.ExternalTraceResult{}, 415, 0, ""},
		"too large":        {export(pb, "", make([]byte, api.AgentTraceExportMaxBytes+1)), api.PlanPro, agentstore.ExternalTraceResult{}, 413, 0, ""},
		"unzips too large": {export(pb, "gzip", zipped(make([]byte, api.AgentTraceExportMaxBytes+1))), api.PlanPro, agentstore.ExternalTraceResult{}, 413, 0, ""},
		"too many spans":   {export(pb, "", protoExport(t, api.AgentTraceExportSpansMax+1)), api.PlanPro, agentstore.ExternalTraceResult{}, 413, 0, ""},
	} {
		s := &fakeStore{result: tc.result}
		rec := call(newHandler(s, true), (*agenttraces.Handler).Ingest, tc.plan, tc.request)
		if rec.Code != tc.status || len(s.added) != tc.stored || !strings.Contains(rec.Body.String(), tc.say) {
			t.Errorf("%s: %d with %d spans: %s", name, rec.Code, len(s.added), rec.Body)
		}
	}
}

// Text is not even read unless the account records it.
func TestIngestReadsTextOnlyWhenAsked(t *testing.T) {
	for _, on := range []bool{false, true} {
		s := &fakeStore{account: agentstore.ExternalTraceAccount{RecordContent: on}}
		rec := call(newHandler(s, true), (*agenttraces.Handler).Ingest, api.PlanPro, export("application/json", "", []byte(jsonOne)))
		if rec.Code != 200 || len(s.added) != 1 {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if got := s.added[0]; got.TraceID != traceID || got.ID != "00f067aa0ba902b7" || got.InputTokens != 12 || (got.Input.Text == "hello") != on {
			t.Errorf("recording %v: %+v", on, got)
		}
		if s.limits.Spans != api.AgentTraceSpansPerMonth[api.PlanPro.PlanIndex()] {
			t.Errorf("limits %+v", s.limits)
		}
	}
}

func ingest(h *agenttraces.Handler, accountID string, body io.Reader) int {
	r := httptest.NewRequest(http.MethodPost, "/v1/agent-traces/v1/traces", body)
	r.Header.Set("Content-Type", "application/x-protobuf")
	rec := httptest.NewRecorder()
	h.Ingest(rec, r, state.Account{ID: accountID, Plan: api.PlanPro})
	return rec.Code
}

func TestIngestIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &fakeStore{hold: make(chan struct{})}
		h := newHandler(s, true)
		codes := make(chan int, api.AgentTraceExportsActive)
		for i := range api.AgentTraceExportsActive {
			go func() { codes <- ingest(h, fmt.Sprint("busy", i), http.NoBody) }()
		}
		synctest.Wait()
		if got := ingest(h, "late", http.NoBody); got != http.StatusServiceUnavailable {
			t.Errorf("one export too many answered %d", got)
		}
		close(s.hold)
		for range api.AgentTraceExportsActive {
			if got := <-codes; got != 200 {
				t.Errorf("an admitted export answered %d", got)
			}
		}
		if got := ingest(h, "late", http.NoBody); got != 200 {
			t.Errorf("sent again: %d", got)
		}
	})
}

// An account's slow uploads, or its exports in progress, hold up no other's.
func TestIngestIsFair(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &fakeStore{}
		h := newHandler(s, true)
		codes := make(chan int, api.AgentTraceExportsPerAccount)
		var uploads []*io.PipeWriter
		for range api.AgentTraceExportsPerAccount {
			body, upload := io.Pipe()
			uploads = append(uploads, upload)
			go func() { codes <- ingest(h, "slow", body) }()
		}
		synctest.Wait()
		if got := ingest(h, "slow", http.NoBody); got != http.StatusServiceUnavailable {
			t.Errorf("the slow account's next export answered %d", got)
		}
		if got := ingest(h, "other", http.NoBody); got != 200 {
			t.Errorf("another account's export answered %d", got)
		}
		s.hold = make(chan struct{})
		for _, upload := range uploads {
			_ = upload.Close()
		}
		synctest.Wait() // one is being stored, the others wait for their turn
		go func() { codes <- ingest(h, "other", http.NoBody) }()
		synctest.Wait()
		close(s.hold)
		for range api.AgentTraceExportsPerAccount + 1 {
			if got := <-codes; got != 200 {
				t.Errorf("an export answered %d", got)
			}
		}
		if got := ingest(h, "slow", http.NoBody); got != 200 {
			t.Errorf("after the uploads: %d", got)
		}
	})
}

func TestReading(t *testing.T) {
	get := func(target string, path ...string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		for i := 0; i+1 < len(path); i += 2 {
			r.SetPathValue(path[i], path[i+1])
		}
		return r
	}
	missing := agentstore.ErrNotFound
	for name, tc := range map[string]struct {
		serve   route
		request *http.Request
		off     bool
		err     error
		status  int
		say     string
	}{
		"list":            {(*agenttraces.Handler).List, get("/?agent=a&failed=true&limit=2&before=" + traceID), false, nil, 200, `"next_before":"b"`},
		"bad limit":       {(*agenttraces.Handler).List, get("/?limit=101"), false, nil, 400, ""},
		"bad failed":      {(*agenttraces.Handler).List, get("/?failed=maybe"), false, nil, 400, ""},
		"bad before":      {(*agenttraces.Handler).List, get("/?before=x"), false, nil, 400, ""},
		"get":             {(*agenttraces.Handler).Get, get("/", "trace", traceID), false, nil, 200, `"has_content":true`},
		"get, bad ID":     {(*agenttraces.Handler).Get, get("/", "trace", "x"), false, nil, 400, ""},
		"get, missing":    {(*agenttraces.Handler).Get, get("/", "trace", traceID), false, missing, 404, ""},
		"content":         {(*agenttraces.Handler).GetContent, get("/", "trace", traceID, "span", "00f067aa0ba902b7"), false, nil, 200, `"input":"in"`},
		"content, bad ID": {(*agenttraces.Handler).GetContent, get("/", "trace", traceID, "span", "x"), false, nil, 400, ""},
		"delete":          {(*agenttraces.Handler).Delete, get("/", "trace", traceID), false, nil, 204, ""},
		"delete, missing": {(*agenttraces.Handler).Delete, get("/", "trace", traceID), false, missing, 404, ""},
		"stats":           {(*agenttraces.Handler).Stats, get("/?days=30"), false, nil, 200, `"since":"2026-11-28`},
		"stats, agent":    {(*agenttraces.Handler).Stats, get("/?agent=a"), false, nil, 200, `"daily":[{"day":"2026-12-27"`},
		"bad search":      {(*agenttraces.Handler).List, get("/?q=ab"), false, nil, 400, "3 to 200"},
		"slow search":     {(*agenttraces.Handler).List, get("/?q=abc"), false, agentstore.ErrSearchTooSlow, 422, "since and until"},
		"bad days":        {(*agenttraces.Handler).Stats, get("/?days=91"), false, nil, 400, ""},
		"settings":        {(*agenttraces.Handler).GetSettings, get("/"), false, nil, 200, `"resets_at":"2027-01-01`},
		"off: list":       {(*agenttraces.Handler).List, get("/"), true, nil, 404, ""},
		"off: get":        {(*agenttraces.Handler).Get, get("/", "trace", traceID), true, nil, 404, ""},
		"off: content":    {(*agenttraces.Handler).GetContent, get("/"), true, nil, 404, ""},
		"off: delete":     {(*agenttraces.Handler).Delete, get("/"), true, nil, 404, ""},
		"off: stats":      {(*agenttraces.Handler).Stats, get("/"), true, nil, 404, ""},
		"off: settings":   {(*agenttraces.Handler).GetSettings, get("/"), true, nil, 404, ""},
		"off: change":     {(*agenttraces.Handler).UpdateSettings, get("/"), true, nil, 404, ""},
		"off: ingest":     {(*agenttraces.Handler).Ingest, export("application/json", "", []byte(jsonOne)), true, nil, 404, ""},
	} {
		s := &fakeStore{err: tc.err, traces: []agentstore.ExternalTrace{{ID: "a"}, {ID: "b"}, {ID: "c"}}}
		rec := call(newHandler(s, !tc.off), tc.serve, api.PlanPro, tc.request)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.say) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestUpdateSettings(t *testing.T) {
	s := &fakeStore{}
	r := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"record_content":true}`))
	rec := call(newHandler(s, true), (*agenttraces.Handler).UpdateSettings, api.PlanHobby, r)
	var out api.AgentTraceSettings
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 || !out.RecordContent || out.SpansLimit != api.AgentTraceSpansPerMonth[1] {
		t.Errorf("%d %s, %v", rec.Code, rec.Body, err)
	}
	r = httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{}`))
	if rec := call(newHandler(s, true), (*agenttraces.Handler).UpdateSettings, api.PlanHobby, r); rec.Code != 400 {
		t.Errorf("an empty change answered %d", rec.Code)
	}
}
