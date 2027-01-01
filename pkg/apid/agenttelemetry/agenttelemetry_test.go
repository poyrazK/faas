package agenttelemetry_test

// adr: 20261222121500 — amendment 4: finished runs reach the owner's own
// endpoint with the secret read for each delivery, content only when asked
// for, and an endpoint that is down loses nothing.

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agenttelemetry"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	account = "11111111-1111-1111-1111-111111111111"
	run1    = "7f9c2ba4-0000-4000-8000-000000000001"
	run2    = "7f9c2ba4-0000-4000-8000-000000000002"
	gone    = "7f9c2ba4-0000-4000-8000-000000000003"
)

type fakeStore struct {
	claim    agentstore.TraceClaim
	runs     []string
	settled  []agentstore.TraceSettle
	created  []agentstore.NewTraceDestination
	updated  []agentstore.TraceDestinationUpdate
	existing []agentstore.TraceDestination
	contents int
}

func (f *fakeStore) ExpireTraceExports(context.Context, time.Time) error { return nil }

func (f *fakeStore) ClaimTraceDestinations(context.Context, time.Duration, int) ([]agentstore.TraceClaim, error) {
	return []agentstore.TraceClaim{f.claim}, nil
}

func (f *fakeStore) TraceExports(context.Context, string, int) ([]string, error) { return f.runs, nil }

func (f *fakeStore) SettleTraceDestination(_ context.Context, _ agentstore.TraceClaim, in agentstore.TraceSettle) (bool, error) {
	f.settled = append(f.settled, in)
	return true, nil
}

func (f *fakeStore) RunEvents(_ context.Context, _, _ string, after int64, _ int) (agentstore.RunEvents, error) {
	if after > 0 {
		return agentstore.RunEvents{Finished: true}, nil
	}
	return agentstore.RunEvents{Finished: true, Items: []agentstore.RunEvent{
		{Seq: 1, Type: api.AgentRunEventModelCall, At: time.Unix(100, 0), Data: json.RawMessage(`{"model":"claude","outcome":"known","input_tokens":10}`)}}}, nil
}

func (f *fakeStore) RunContents(context.Context, string, string, int64) (map[int64]agentstore.RunEventContent, error) {
	f.contents++
	text := "the customer's prompt"
	return map[int64]agentstore.RunEventContent{1: {Input: &text}}, nil
}

func (f *fakeStore) CreateTraceDestination(_ context.Context, d agentstore.NewTraceDestination) (agentstore.TraceDestination, error) {
	f.created = append(f.created, d)
	return agentstore.TraceDestination{TraceTarget: d.TraceTarget, ID: d.ID, Name: d.Name, Preset: d.Preset, Enabled: true}, nil
}

func (f *fakeStore) TraceDestinations(context.Context, string) ([]agentstore.TraceDestination, error) {
	return f.existing, nil
}

func (f *fakeStore) UpdateTraceDestination(_ context.Context, _, name string, u agentstore.TraceDestinationUpdate) (agentstore.TraceDestination, error) {
	f.updated = append(f.updated, u)
	return agentstore.TraceDestination{Name: name}, nil
}

func (f *fakeStore) DeleteTraceDestination(context.Context, string, string) error {
	return agentstore.ErrNotFound
}

func openSecret(_ context.Context, _, group, key, _ string) ([]byte, error) {
	if group+"/"+key != "obs/KEY" {
		return nil, &agenttelemetry.SecretRefused{Reason: "the account has no such secret group value"}
	}
	return []byte("s3cret"), nil
}

type received struct {
	path string
	head http.Header
	body *coltracepb.ExportTraceServiceRequest
}

// deliver runs one pass against an endpoint that answers with the statuses in
// turn, the last one for the rest.
func deliver(t *testing.T, f *fakeStore, answers ...int) []received {
	t.Helper()
	var got []received
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			t.Errorf("body is not gzip: %v", err)
			return
		}
		raw, _ := io.ReadAll(zr)
		msg := &coltracepb.ExportTraceServiceRequest{}
		if err := proto.Unmarshal(raw, msg); err != nil {
			t.Errorf("not an OTLP request: %v", err)
		}
		got = append(got, received{r.URL.Path, r.Header, msg})
		status := answers[min(len(got), len(answers))-1]
		if status == http.StatusTemporaryRedirect {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	f.claim.ID, f.claim.AccountID, f.claim.Endpoint = "d1", account, srv.URL+"/otlp"
	if f.claim.Plan == "" {
		f.claim.Plan = "pro"
	}
	r := &agenttelemetry.Runner{Store: f, OpenSecret: openSecret, HTTPClient: srv.Client(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Run: func(_ context.Context, _, id string) (api.AgentRun, error) {
			if id == gone {
				return api.AgentRun{}, agentstore.ErrNotFound
			}
			return api.AgentRun{ID: id, Agent: "triage", State: "succeeded", QueuedAt: time.Unix(90, 0)}, nil
		}}
	r.Pass(context.Background())
	if len(f.settled) != 1 {
		t.Fatalf("settled %d times", len(f.settled))
	}
	return got
}

func bearer() agentstore.TraceClaim {
	return agentstore.TraceClaim{TraceTarget: agentstore.TraceTarget{Auth: api.AgentTelemetryAuthBearer, SecretGroup: "obs", SecretKey: "KEY",
		Headers: map[string]string{"X-Project": "p1"}}}
}

func TestDeliver(t *testing.T) {
	f := &fakeStore{claim: bearer(), runs: []string{run1, gone, run2}}
	got := deliver(t, f, http.StatusOK)
	if len(got) != 2 || got[0].path != "/otlp/v1/traces" || got[0].head.Get("Authorization") != "Bearer s3cret" || got[0].head.Get("X-Project") != "p1" {
		t.Fatalf("received %+v", got)
	}
	res := got[0].body.ResourceSpans[0]
	if spans := res.ScopeSpans[0].Spans; len(spans) != 2 || spans[0].Name != "invoke_agent triage" || len(spans[0].TraceId) != 16 || len(spans[1].ParentSpanId) != 8 {
		t.Errorf("spans %v", spans)
	}
	if strings.Contains(got[0].body.String(), "customer's prompt") || f.contents != 0 {
		t.Error("content was sent without being asked for")
	}
	if s := f.settled[0]; s.Sent != 2 || s.Dropped != 0 || s.LastError != "" || s.RetryAfter != 0 || !reflect.DeepEqual(s.Done, []string{run1, gone, run2}) {
		t.Errorf("settled %+v", s)
	}
}

func TestDeliverContent(t *testing.T) {
	f := &fakeStore{claim: bearer(), runs: []string{run1}}
	f.claim.IncludeContent = true
	if got := deliver(t, f, http.StatusOK); !strings.Contains(got[0].body.String(), "customer's prompt") {
		t.Error("content was not sent")
	}
}

func TestDeliverFailures(t *testing.T) {
	long := time.Now().Add(-time.Hour)
	noSecret := bearer()
	noSecret.SecretKey = "GONE"
	free := bearer()
	free.Plan = "free"
	failing := bearer()
	failing.FailingSince = &long
	four := []string{run1, run2, run1, run2}
	for name, tc := range map[string]struct {
		claim    agentstore.TraceClaim
		runs     []string
		answers  []int
		requests int
		want     agentstore.TraceSettle
	}{
		"down: stops after three": {bearer(), four, []int{503}, 3, agentstore.TraceSettle{Later: four[:3], LastError: "the endpoint answered 503", RetryAfter: time.Minute}},
		"down for long":           {failing, four[:1], []int{503}, 1, agentstore.TraceSettle{Later: four[:1], LastError: "the endpoint answered 503", RetryAfter: 5 * time.Minute}},
		"one run refused": {bearer(), four[:2], []int{400, 200}, 2, agentstore.TraceSettle{Done: four[:2], Sent: 1, Dropped: 1,
			LastError: "the endpoint answered 400; the run was dropped"}},
		"bad credential":  {bearer(), four[:1], []int{401}, 1, agentstore.TraceSettle{Later: four[:1], LastError: "the endpoint answered 401; check the secret", RetryAfter: time.Minute}},
		"redirect":        {bearer(), four[:1], []int{307}, 1, agentstore.TraceSettle{Later: four[:1], LastError: "the endpoint answered 307", RetryAfter: time.Minute}},
		"secret is gone":  {noSecret, four[:1], []int{200}, 0, agentstore.TraceSettle{LastError: "the secret obs/GONE cannot be used: the account has no such secret group value", RetryAfter: time.Minute}},
		"plan without it": {free, four[:2], []int{200}, 0, agentstore.TraceSettle{Done: four[:2], Dropped: 2, LastError: "the account's plan does not include agent telemetry export"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeStore{claim: tc.claim, runs: tc.runs}
			if got := deliver(t, f, tc.answers...); len(got) != tc.requests {
				t.Errorf("%d requests, want %d", len(got), tc.requests)
			}
			if !reflect.DeepEqual(f.settled[0], tc.want) {
				t.Errorf("settled %+v, want %+v", f.settled[0], tc.want)
			}
		})
	}
}

func call(h *agenttelemetry.Handler, plan api.Plan, method, name, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/v1/agent-telemetry", strings.NewReader(body))
	req.SetPathValue("name", name)
	rec := httptest.NewRecorder()
	acct := state.Account{ID: account, Plan: plan}
	switch method {
	case http.MethodPost:
		h.Create(rec, req, acct)
	case http.MethodPatch:
		h.Update(rec, req, acct)
	case http.MethodDelete:
		h.Delete(rec, req, acct)
	default:
		h.List(rec, req, acct)
	}
	return rec
}

func TestCreate(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want agentstore.TraceTarget
	}{
		"honeycomb": {`{"name":"a","preset":"honeycomb","region":"eu","secret":"obs/KEY"}`, agentstore.TraceTarget{Endpoint: "https://api.eu1.honeycomb.io", Auth: "header",
			AuthHeader: "X-Honeycomb-Team", SecretGroup: "obs", SecretKey: "KEY", Headers: map[string]string{}}},
		"langfuse": {`{"name":"a","preset":"langfuse","project":"p","secret":"obs/KEY","include_content":true}`, agentstore.TraceTarget{Endpoint: "https://cloud.langfuse.com/api/public/otel",
			Auth: "bearer", SecretGroup: "obs", SecretKey: "KEY", IncludeContent: true, Headers: map[string]string{"Langfuse-Project-Id": "p", "X-Langfuse-Ingestion-Version": "4"}}},
		"braintrust": {`{"name":"a","preset":"braintrust","project":"web","secret":"obs/KEY"}`, agentstore.TraceTarget{Endpoint: "https://api.braintrust.dev/otel", Auth: "bearer",
			SecretGroup: "obs", SecretKey: "KEY", Headers: map[string]string{"X-Bt-Parent": "project_name:web"}}},
		"grafana": {`{"name":"a","preset":"grafana","region":"prod-us-east-0","secret":"obs/KEY"}`, agentstore.TraceTarget{Endpoint: "https://otlp-gateway-prod-us-east-0.grafana.net/otlp",
			Auth: "basic", SecretGroup: "obs", SecretKey: "KEY", Headers: map[string]string{}}},
		"any endpoint": {`{"name":"a","endpoint":"https://otel.example.com","secret":"obs/KEY","auth_header":"dd-api-key","headers":{"dd-otlp-source":"llmobs"}}`,
			agentstore.TraceTarget{Endpoint: "https://otel.example.com", Auth: "header", AuthHeader: "Dd-Api-Key", SecretGroup: "obs", SecretKey: "KEY",
				Headers: map[string]string{"Dd-Otlp-Source": "llmobs"}}},
		"no secret": {`{"name":"a","endpoint":"https://otel.example.com"}`, agentstore.TraceTarget{Endpoint: "https://otel.example.com", Auth: "none", Headers: map[string]string{}}},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeStore{}
			rec := call(&agenttelemetry.Handler{Store: f, Enabled: true, OpenSecret: openSecret}, api.PlanHobby, http.MethodPost, "", tc.body)
			if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), "s3cret") {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			if d := f.created[0]; !reflect.DeepEqual(d.TraceTarget, tc.want) || d.Max != 1 || d.AccountID != account {
				t.Errorf("created %+v, want %+v", d, tc.want)
			}
		})
	}
}

func TestCreateRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		code int
		says string
	}{
		"http":                 {`{"name":"a","endpoint":"http://otel.example.com"}`, 0, "https"},
		"credential in URL":    {`{"name":"a","endpoint":"https://u:p@otel.example.com"}`, 0, "no user"},
		"private address":      {`{"name":"a","endpoint":"https://10.0.0.1"}`, http.StatusForbidden, "private"},
		"signal path":          {`{"name":"a","endpoint":"https://otel.example.com/v1/traces"}`, 0, "base URL"},
		"credential header":    {`{"name":"a","endpoint":"https://otel.example.com","headers":{"dd-api-key":"x"}}`, 0, "looks like a credential"},
		"own header":           {`{"name":"a","endpoint":"https://otel.example.com","headers":{"host":"x"}}`, 0, "itself"},
		"unknown preset":       {`{"name":"a","preset":"acme","secret":"obs/KEY"}`, 0, "honeycomb"},
		"no project":           {`{"name":"a","preset":"langfuse","secret":"obs/KEY"}`, 0, "needs a project"},
		"region is a host":     {`{"name":"a","preset":"grafana","region":"evil.example/","secret":"obs/KEY"}`, 0, "region"},
		"preset and endpoint":  {`{"name":"a","preset":"honeycomb","endpoint":"https://evil.example","secret":"obs/KEY"}`, 0, "leave endpoint"},
		"plain secret":         {`{"name":"a","endpoint":"https://otel.example.com","secret":"hunter2"}`, 0, "GROUP/KEY"},
		"secret not there":     {`{"name":"a","endpoint":"https://otel.example.com","secret":"obs/NOPE"}`, http.StatusUnprocessableEntity, "no such secret"},
		"project with newline": {`{"name":"a","preset":"langfuse","project":"a\r\nX: y","secret":"obs/KEY"}`, 0, "printable"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeStore{}
			h := &agenttelemetry.Handler{Store: f, Enabled: true, OpenSecret: openSecret, CheckEgress: func(_ context.Context, u string) *api.Problem {
				if strings.Contains(u, "10.0.0.1") {
					return api.NewProblem(http.StatusForbidden, "egress_denied", "Denied", "private address")
				}
				return nil
			}}
			rec := call(h, api.PlanPro, http.MethodPost, "", tc.body)
			if rec.Code < 400 || rec.Code >= 500 || tc.code != 0 && rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.says) || len(f.created) != 0 {
				t.Errorf("%d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestGates(t *testing.T) {
	body := `{"name":"a","endpoint":"https://otel.example.com"}`
	if rec := call(&agenttelemetry.Handler{Store: &fakeStore{}, OpenSecret: openSecret}, api.PlanPro, http.MethodGet, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("switch off: %d", rec.Code)
	}
	h := &agenttelemetry.Handler{Store: &fakeStore{}, Enabled: true, OpenSecret: openSecret}
	if rec := call(h, api.PlanFree, http.MethodPost, "", body); rec.Code < 400 {
		t.Errorf("free plan: %d", rec.Code)
	}
	if rec := call(h, api.PlanFree, http.MethodGet, "", ""); rec.Code != http.StatusOK {
		t.Errorf("free plan list: %d", rec.Code)
	}
	if rec := call(h, api.PlanPro, http.MethodDelete, "x", ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), api.CodeAgentTelemetryNotFound) {
		t.Errorf("delete a missing one: %d %s", rec.Code, rec.Body)
	}
}

func TestUpdateSecret(t *testing.T) {
	f := &fakeStore{existing: []agentstore.TraceDestination{{Name: "a", ID: "d1", TraceTarget: agentstore.TraceTarget{Auth: "bearer"}}, {Name: "open", TraceTarget: agentstore.TraceTarget{Auth: "none"}}}}
	h := &agenttelemetry.Handler{Store: f, Enabled: true, OpenSecret: openSecret}
	for name, want := range map[string]int{"a": http.StatusOK, "missing": http.StatusNotFound} {
		if rec := call(h, api.PlanPro, http.MethodPatch, name, `{"secret":"obs/KEY"}`); rec.Code != want {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := call(h, api.PlanPro, http.MethodPatch, "open", `{"secret":"obs/KEY"}`); rec.Code < 400 {
		t.Errorf("a destination without a secret took one: %d", rec.Code)
	}
	if len(f.updated) != 1 || *f.updated[0].SecretKey != "KEY" {
		t.Errorf("updated %+v", f.updated)
	}
}
