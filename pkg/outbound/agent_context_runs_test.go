package outbound

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	agentcontextstore "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

type fakeTurnRecorder struct {
	mu    sync.Mutex
	turns []agentcontext.Turn
}

func (f *fakeTurnRecorder) RecordTurn(_ context.Context, turn agentcontext.Turn) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.turns = append(f.turns, turn)
	return nil
}

func (f *fakeTurnRecorder) recorded() []agentcontext.Turn {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agentcontext.Turn(nil), f.turns...)
}

func TestContextRunFormat(t *testing.T) {
	cases := []struct {
		name     string
		endpoint aiEndpoint
		want     agentcontext.Format
		ok       bool
	}{
		{"openai chat", aiEndpoint{format: aiFormatOpenAI, generation: true}, agentcontext.FormatOpenAI, true},
		{"anthropic", aiEndpoint{format: aiFormatAnthropic, generation: true}, agentcontext.FormatAnthropic, true},
		{"bedrock invoke", aiEndpoint{format: aiFormatBedrockInvoke, generation: true}, agentcontext.FormatAnthropic, true},
		{"converse", aiEndpoint{format: aiFormatBedrockConverse, generation: true}, agentcontext.FormatConverse, true},
		{"gemini", aiEndpoint{format: aiFormatGemini, generation: true}, agentcontext.FormatGemini, true},
		{"embeddings", aiEndpoint{format: aiFormatOpenAI, embedding: true}, agentcontext.FormatUnknown, false},
		{"image", aiEndpoint{format: aiFormatOpenAI, generation: true, media: aiMediaImage}, agentcontext.FormatUnknown, false},
		{"batch", aiEndpoint{format: aiFormatOpenAI, generation: true, batch: true}, agentcontext.FormatUnknown, false},
		{"unknown format", aiEndpoint{generation: true}, agentcontext.FormatUnknown, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := contextRunFormat(&aiCallPlan{endpoint: tc.endpoint})
			if got != tc.want || ok != tc.ok {
				t.Fatalf("contextRunFormat = %v, %v; want %v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
	if _, ok := contextRunFormat(nil); ok {
		t.Fatal("a call with no plan is a context-run call")
	}
}

func TestContextRunForDecidesKey(t *testing.T) {
	plan := &aiCallPlan{endpoint: aiEndpoint{format: aiFormatOpenAI, generation: true}}
	customer := Integration{OwnerKind: IntegrationOwnerCustomer, AccountID: uuid.NewString(), AccountPlan: api.PlanPro}
	enabled := true
	h := &Handler{AgentContextTurns: &fakeTurnRecorder{}, AgentContextsEnabled: func(string, api.Plan) bool { return enabled }}
	cases := []struct {
		name        string
		header      string
		caller      contextRunCaller
		integration Integration
		off         bool
		wantKey     string
		wantSource  string
		wantStatus  int
	}{
		{name: "header", header: "task-142", integration: customer, wantKey: "task-142", wantSource: api.AgentContextRunSourceHeader},
		{name: "no header", integration: customer},
		{name: "bad header", header: "has space/slash", integration: customer, wantStatus: http.StatusBadRequest},
		{name: "agent run wins over header", header: "mine", caller: contextRunCaller{agentRunID: "ar-1"}, integration: customer,
			wantKey: "agent-run:ar-1", wantSource: api.AgentContextRunSourceAgentRun},
		{name: "disposable run", caller: contextRunCaller{executionID: "ex-1"}, integration: customer,
			wantKey: "run:ex-1", wantSource: api.AgentContextRunSourceExecution},
		{name: "capability off", header: "task-142", integration: customer, off: true},
		{name: "operator integration", header: "task-142", integration: Integration{OwnerKind: IntegrationOwnerOperator}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			enabled = !tc.off
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			if tc.header != "" {
				r.Header.Set(api.AgentContextRunHeader, tc.header)
			}
			w := httptest.NewRecorder()
			call, ok := h.contextRunFor(w, r, tc.integration, plan, &aiRequest{body: []byte(`{}`)}, tc.caller, nil)
			if tc.wantStatus != 0 {
				if ok || w.Code != tc.wantStatus || !strings.Contains(w.Body.String(), "agent_context_run_invalid") {
					t.Fatalf("got ok=%v %d %s; want refusal %d", ok, w.Code, w.Body.String(), tc.wantStatus)
				}
				return
			}
			if !ok {
				t.Fatalf("refused: %d %s", w.Code, w.Body.String())
			}
			if tc.wantKey == "" {
				if call != nil {
					t.Fatalf("call = %+v; want none", call)
				}
				return
			}
			if call == nil || call.key != tc.wantKey || call.source != tc.wantSource {
				t.Fatalf("call = %+v; want key %q source %q", call, tc.wantKey, tc.wantSource)
			}
		})
	}
}

func TestAIGatewayRecordsContextRunTurn(t *testing.T) {
	var forwarded []string
	var mu sync.Mutex
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		forwarded = append(forwarded, r.Header.Get(api.AgentContextRunHeader))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"gpt-4o","usage":{"prompt_tokens":40,"completion_tokens":10}}`))
	}))
	t.Cleanup(upstream.Close)
	integration, err := NewIntegration("integration-1", upstream.URL, "token", []string{"app-1"}, 100, 10, 10, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	integration.AIProvider = api.OutboundAIProviderOpenAI
	integration.ProviderAuthMode = ProviderAuthManaged
	integration.CredentialSource = CredentialSourceCustomerSealed
	integration.OwnerKind = IntegrationOwnerCustomer
	integration.AccountID = uuid.NewString()
	integration.AccountPlan = api.PlanPro
	integration.AllowedMethods = []string{http.MethodPost}
	integration.AllowedPathPrefixes = []string{"/v1"}
	integration.CustomerAppRoutes = map[string]RoutePolicy{
		"app-1": {AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}},
	}
	resolver, err := NewStaticResolver([]Integration{integration})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(resolver, NewMemoryBackend(), upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	signer, jwks := testWorkloadSigner(t, "https://identity.gregale.dev")
	if handler.IdentityVerifier, err = NewWorkloadIdentityVerifier(jwks, "https://identity.gregale.dev"); err != nil {
		t.Fatal(err)
	}
	handler.CredentialResolver = &changingCredential{value: "Bearer provider-secret"}
	handler.AIGatewayEnabled = true
	recorder := &fakeTurnRecorder{}
	handler.AgentContextTurns = recorder
	handler.AgentContextsEnabled = func(account string, _ api.Plan) bool { return account == integration.AccountID }

	call := func(runKey string) *httptest.ResponseRecorder {
		body := `{"model":"gpt-4o","max_tokens":5,"messages":[{"role":"system","content":"You are terse."},{"role":"user","content":"Hello"}]}`
		r := httptest.NewRequest(http.MethodPost, Prefix+integration.ID+"/v1/chat/completions", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(WorkloadIdentityHeader, testWorkloadToken(t, signer, time.Now(), "app-1", integration.ID))
		if runKey != "" {
			r.Header.Set(api.AgentContextRunHeader, runKey)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if got := call("task-142"); got.Code != http.StatusOK {
		t.Fatalf("call = %d %s", got.Code, got.Body.String())
	}
	if got := call(""); got.Code != http.StatusOK {
		t.Fatalf("call without a run = %d %s", got.Code, got.Body.String())
	}
	if got := call("bad key"); got.Code != http.StatusBadRequest {
		t.Fatalf("call with a malformed run key = %d %s", got.Code, got.Body.String())
	}
	turns := recorder.recorded()
	if len(turns) != 1 {
		t.Fatalf("recorded %d turns; want 1", len(turns))
	}
	turn := turns[0]
	if turn.RunKey != "task-142" || turn.Source != api.AgentContextRunSourceHeader || turn.AccountID != integration.AccountID ||
		turn.IntegrationID != integration.ID || !turn.UsageKnown || turn.InputTokens != 40 || turn.OutputTokens != 10 {
		t.Fatalf("turn = %+v", turn)
	}
	if len(turn.Segments) != 2 || turn.Segments[0].Kind != api.AgentContextSegmentSystem || turn.Segments[1].Role != "user" {
		t.Fatalf("segments = %+v", turn.Segments)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, v := range forwarded {
		if v != "" {
			t.Fatalf("the provider received X-Gregale-Context-Run %q", v)
		}
	}
	if len(forwarded) != 2 {
		t.Fatalf("provider calls = %d; want 2 (the malformed key is refused first)", len(forwarded))
	}
}

type fakePinner struct {
	calls int
	files []agentcontext.PinnedFile
	err   error
}

func (f *fakePinner) Pinned(_ context.Context, _, name string, version int) (api.AgentContextResolution, []agentcontext.PinnedFile, error) {
	f.calls++
	if f.err != nil {
		return api.AgentContextResolution{}, nil, f.err
	}
	if version == 0 {
		version = 3
	}
	return api.AgentContextResolution{ID: "res-1", Root: api.AgentContextPackageRef{Name: name, Version: version}}, f.files, nil
}

// rulePinner is a package with rules and, when near is set, search by meaning.
type rulePinner struct {
	fakePinner
	rules    []agentcontext.PinnedFile
	near     []string
	err      error
	searches []string
}

func (f *rulePinner) RuleFiles(context.Context, string, api.AgentContextResolution) ([]agentcontext.Rule, int, error) {
	return agentcontext.ParseRules(f.rules), 0, nil
}

func (f *rulePinner) NearestChunks(_ context.Context, _ string, _ api.AgentContextResolution, query string) (agentcontextstore.Semantic, error) {
	f.searches = append(f.searches, query)
	if f.err != nil {
		return agentcontextstore.Semantic{}, f.err
	}
	if f.near == nil {
		return agentcontextstore.Semantic{}, agentcontextstore.ErrNotFound
	}
	out := agentcontextstore.Semantic{Ran: true}
	for _, p := range f.near {
		out.Hits = append(out.Hits, agentcontext.SemanticHit{Path: p})
	}
	return out, nil
}

// adr: 20261218233807 amendment 16 — a call lists every rule for some tasks
// and gets the text of those that match, after the block that never changes.
func TestAIGatewayAddsMatchingRules(t *testing.T) {
	rule := func(path, header, text string) agentcontext.PinnedFile {
		return agentcontext.PinnedFile{Package: "frontend", Version: 3, Path: path, Text: []byte("---\n" + header + "\n---\n" + text + "\n")}
	}
	pinner := &rulePinner{
		fakePinner: fakePinner{files: []agentcontext.PinnedFile{{Package: "frontend", Version: 3, Path: "instructions/ui.md", Text: []byte("Use Dialog.\n")}}},
		rules: []agentcontext.PinnedFile{
			rule("rules/sql.md", "paths: ['*.sql']", "UPPER CASE"), rule("rules/tone.md", "description: Writing to customers", "BE KIND"),
			rule("rules/far.md", "description: Releases", "TAG IT"), rule("rules/plain.md", "title: x", "NEVER"),
		},
		near: []string{"rules/tone.md", "rules/sql.md", "knowledge/a.md", "rules/far.md"},
	}
	recorder := &fakeContextRecorder{}
	g := newContextGateway(t, nil)
	g.handler.AgentContextPins, g.handler.AgentContextTurns = pinner, recorder
	headers := map[string]string{api.AgentContextHeader: "frontend@live", api.AgentContextRunHeader: "task-1"}
	send := func(messages string) []string {
		t.Helper()
		if got := g.call("/v1/chat/completions", `{"model":"gpt-4o","max_tokens":5,"messages":[`+messages+`]}`, headers); got.Code != http.StatusOK {
			t.Fatalf("call = %d %s", got.Code, got.Body.String())
		}
		var sent struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal([]byte((*g.bodies)[len(*g.bodies)-1]), &sent); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range sent.Messages {
			out = append(out, m.Content)
		}
		return out
	}
	task := `{"role":"user","content":"Answer the customer"}`
	first := send(task)
	if len(first) != 3 || !strings.Contains(first[0], "rules/sql.md: files *.sql") || strings.Contains(first[0], "plain.md") ||
		!strings.Contains(first[1], "BE KIND") || strings.Contains(first[1], "UPPER CASE") || strings.Contains(first[1], "TAG IT") {
		t.Fatalf("first call = %q", first)
	}
	second := send(task + `,{"role":"assistant","content":"","tool_calls":[{"function":{"arguments":"{\"path\":\"db/a.sql\"}"}}]}`)
	if second[0] != first[0] || !strings.Contains(second[1], "UPPER CASE") || !strings.Contains(second[1], "BE KIND") {
		t.Fatalf("second call = %q", second)
	}
	if len(pinner.searches) != 1 || pinner.searches[0] != "Answer the customer" {
		t.Fatalf("searches = %q; a run's turns ask once", pinner.searches)
	}
	last := recorder.events[len(recorder.events)-1]
	if len(last.Rules) != 2 || last.Rules[0].Path != "rules/tone.md" {
		t.Fatalf("recorded rules = %+v", last.Rules)
	}
	turn := recorder.turns[len(recorder.turns)-1]
	if turn.Segments[0].Kind != api.AgentContextSegmentInjected || turn.Segments[1].Kind != api.AgentContextSegmentInjected {
		t.Fatalf("segments = %+v", turn.Segments)
	}

	// A refresh that fails keeps the rule, and is not made again at once.
	expire := func() {
		for _, e := range g.handler.nearestRules.entries {
			e.value.expires = time.Time{}
		}
	}
	expire()
	pinner.err = context.DeadlineExceeded
	for range 2 {
		if got := send(task); len(got) != 3 || !strings.Contains(got[1], "BE KIND") {
			t.Fatalf("after a failed lookup = %q", got)
		}
	}
	if len(pinner.searches) != 2 {
		t.Fatalf("searches = %q", pinner.searches)
	}
	pinner.err = nil
	send(`{"role":"user","content":"Mail ann@example.com about it"}`)
	if got := pinner.searches[2]; strings.Contains(got, "ann@example.com") || !strings.Contains(got, "about it") {
		t.Fatalf("the lookup got %q", got)
	}

	// A rule that only a later lookup finds comes after those already sent.
	pinner.err = context.DeadlineExceeded
	late := `{"role":"user","content":"Late, see b.sql"}`
	if got := send(late); len(got) != 3 || strings.Contains(got[1], "BE KIND") {
		t.Fatalf("without an answer = %q", got)
	}
	expire()
	pinner.err = nil
	late += `,{"role":"assistant","content":"ok"},{"role":"user","content":"go on"}`
	if got := send(late); strings.Index(got[1], "BE KIND") < strings.Index(got[1], "UPPER CASE") {
		t.Fatalf("a late rule = %q", got[1])
	}

	// Each run keeps its own places: this one finds the rule late, another with
	// the same task finds it first.
	pinner.err = context.DeadlineExceeded
	send(`{"role":"user","content":"Plan it"}`)
	expire()
	pinner.err = nil
	plan := `{"role":"user","content":"Plan it"},{"role":"assistant","content":"ok"},{"role":"user","content":"see b.sql"}`
	for run, toneFirst := range map[string]bool{"task-1": false, "task-2": true} {
		headers[api.AgentContextRunHeader] = run
		if got := send(plan); strings.Index(got[1], "BE KIND") < strings.Index(got[1], "UPPER CASE") != toneFirst {
			t.Fatalf("%s: the rule by meaning first = %v, want %v: %q", run, !toneFirst, toneFirst, got[1])
		}
	}

	pinner.near = nil // Search by meaning is off.
	if got := send(`{"role":"user","content":"Something else"}`); len(got) != 2 || !strings.Contains(got[0], "rules/tone.md") {
		t.Fatalf("a call no rule matches = %q", got)
	}
}

// adr: 20261218233807 amendment 16 — a call that continues a stored response
// does not hold the conversation, so it gets the rules its run got before.
func TestAIGatewayKeepsRulesOfStoredResponses(t *testing.T) {
	rule := func(path, header, text string) agentcontext.PinnedFile {
		return agentcontext.PinnedFile{Package: "frontend", Version: 3, Path: path, Text: []byte("---\n" + header + "\n---\n" + text + "\n")}
	}
	pinner := &rulePinner{near: []string{"rules/tone.md"}, rules: []agentcontext.PinnedFile{
		rule("rules/go.md", "paths: ['*.go']", "GOFMT"), rule("rules/sql.md", "paths: ['*.sql']", "UPPER CASE"), rule("rules/tone.md", "description: Tone", "BE KIND"),
	}}
	g := newContextGateway(t, nil)
	g.handler.AgentContextPins, g.handler.AgentContextTurns = pinner, &fakeContextRecorder{}
	send := func(run, rest string) string {
		t.Helper()
		headers := map[string]string{api.AgentContextHeader: "frontend@live", api.AgentContextRunHeader: run}
		if got := g.call("/v1/responses", `{"model":"gpt-4o","max_output_tokens":5,`+rest+`}`, headers); got.Code != http.StatusOK {
			t.Fatalf("call = %d %s", got.Code, got.Body.String())
		}
		return (*g.bodies)[len(*g.bodies)-1]
	}
	inOrder := func(body string, texts ...string) bool {
		at := 0
		for _, s := range texts {
			i := strings.Index(body[at:], s)
			if i < 0 {
				return false
			}
			at += i
		}
		return true
	}
	if got := send("r1", `"input":"fix db/a.sql"`); !inOrder(got, "BE KIND", "UPPER CASE") && !inOrder(got, "UPPER CASE", "BE KIND") {
		t.Fatalf("first call = %s", got)
	}
	got := send("r1", `"previous_response_id":"resp_1","input":[{"type":"function_call_output","call_id":"c","output":"x"}]`)
	if !inOrder(got, "UPPER CASE", "BE KIND") || strings.Contains(got, "GOFMT") {
		t.Fatalf("second call = %s", got)
	}
	got = send("r1", `"previous_response_id":"resp_2","input":"now main.go"`)
	if !inOrder(got, "UPPER CASE", "BE KIND", "GOFMT") {
		t.Fatalf("a rule that joins later = %s", got)
	}
	if len(pinner.searches) != 1 {
		t.Fatalf("searches = %q; a later message is not the task", pinner.searches)
	}
	if got := send("r2", `"previous_response_id":"resp_2","input":"go on"`); strings.Contains(got, "UPPER CASE") {
		t.Fatalf("another run = %s", got)
	}
}

func TestContextRendersAreBoundedInBytes(t *testing.T) {
	var c contextRenders
	big := renderedContext{text: agentcontext.Rendered{Stable: strings.Repeat("x", api.AgentContextInjectMaxBytes)}, expires: time.Now().Add(time.Hour)}
	for i := range api.AgentContextInjectCacheEntries {
		c.put(fmt.Sprint(i), big)
		sum := 0
		for _, e := range c.entries {
			sum += e.size()
		}
		if sum != c.bytes || sum > api.AgentContextInjectCacheBytes {
			t.Fatalf("after %d: %d bytes held, %d counted", i, sum, c.bytes)
		}
	}
	if _, ok := c.get(fmt.Sprint(api.AgentContextInjectCacheEntries-1), time.Now()); !ok {
		t.Fatal("the last render is not cached")
	}
	c.put("same", big)
	before := c.bytes
	if c.put("same", big); c.bytes != before {
		t.Fatalf("a replaced render counts twice: %d, %d", before, c.bytes)
	}
}

func TestRunMemoryDropsTheLongestUnused(t *testing.T) {
	var m runMemory[int]
	for i := range api.AgentContextRuleRunsMax {
		m.update(fmt.Sprint(i), func(int) int { return i })
	}
	for _, e := range m.entries {
		e.used = e.used.Add(-time.Hour)
	}
	m.entries["7"].used = time.Time{}
	m.update("new", func(int) int { return 1 })
	if _, ok := m.get("7"); ok || len(m.entries) != api.AgentContextRuleRunsMax {
		t.Fatalf("%d entries, 7 kept: %v", len(m.entries), ok)
	}
}

type fakeContextRecorder struct {
	fakeTurnRecorder
	events []agentcontextstore.ReadEvent
}

func (f *fakeContextRecorder) RecordRead(_ context.Context, _, _ string, ev agentcontextstore.ReadEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, ev)
	return nil
}

// contextGateway is a customer OpenAI integration behind a handler whose
// upstream keeps each request body.
type contextGateway struct {
	handler     *Handler
	integration Integration
	bodies      *[]string
	call        func(path, body string, headers map[string]string) *httptest.ResponseRecorder
}

func newContextGateway(t *testing.T, configure func(*Integration)) contextGateway {
	t.Helper()
	bodies := &[]string{}
	var mu sync.Mutex
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		*bodies = append(*bodies, string(raw))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"gpt-4o","usage":{"prompt_tokens":40,"completion_tokens":10}}`))
	}))
	t.Cleanup(upstream.Close)
	integration, err := NewIntegration("integration-1", upstream.URL, "token", []string{"app-1"}, 100, 10, 10, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	integration.AIProvider = api.OutboundAIProviderOpenAI
	integration.ProviderAuthMode = ProviderAuthManaged
	integration.CredentialSource = CredentialSourceCustomerSealed
	integration.OwnerKind = IntegrationOwnerCustomer
	integration.AccountID = uuid.NewString()
	integration.AccountPlan = api.PlanPro
	integration.AllowedMethods = []string{http.MethodPost}
	integration.AllowedPathPrefixes = []string{"/v1"}
	integration.CustomerAppRoutes = map[string]RoutePolicy{
		"app-1": {AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}},
	}
	if configure != nil {
		configure(&integration)
	}
	resolver, err := NewStaticResolver([]Integration{integration})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(resolver, NewMemoryBackend(), upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	signer, jwks := testWorkloadSigner(t, "https://identity.gregale.dev")
	if handler.IdentityVerifier, err = NewWorkloadIdentityVerifier(jwks, "https://identity.gregale.dev"); err != nil {
		t.Fatal(err)
	}
	handler.CredentialResolver = &changingCredential{value: "Bearer provider-secret"}
	handler.AIGatewayEnabled = true
	handler.AgentContextsEnabled = func(account string, _ api.Plan) bool { return account == integration.AccountID }
	call := func(path, body string, headers map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, Prefix+integration.ID+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(WorkloadIdentityHeader, testWorkloadToken(t, signer, time.Now(), "app-1", integration.ID))
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	return contextGateway{handler: handler, integration: integration, bodies: bodies, call: call}
}

func TestAIGatewayInjectsAgentContext(t *testing.T) {
	g := newContextGateway(t, nil)
	pinner := &fakePinner{files: []agentcontext.PinnedFile{{Package: "frontend", Version: 3, Path: "instructions/ui.md", Text: []byte("Use the Dialog component.\n")}}}
	recorder := &fakeContextRecorder{}
	g.handler.AgentContextPins, g.handler.AgentContextTurns = pinner, recorder
	chat := `{"model":"gpt-4o","max_tokens":5,"messages":[{"role":"system","content":"Be terse."},{"role":"user","content":"Hello"}]}`

	headers := map[string]string{api.AgentContextHeader: "frontend@live", api.AgentContextRunHeader: "task-9"}
	for i := 0; i < 2; i++ {
		got := g.call("/v1/chat/completions", chat, headers)
		if got.Code != http.StatusOK {
			t.Fatalf("call = %d %s", got.Code, got.Body.String())
		}
		if h := got.Header().Get(api.AgentContextHeader); h != "frontend@3;res=res-1" {
			t.Fatalf("response %s = %q", api.AgentContextHeader, h)
		}
	}
	if pinner.calls != 1 {
		t.Fatalf("resolved %d times; a conversation's turns reuse the render", pinner.calls)
	}
	var sent struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte((*g.bodies)[0]), &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent.Messages) != 3 || sent.Messages[0].Role != "system" ||
		sent.Messages[0].Content != "<!-- context: frontend@3/instructions/ui.md -->\nUse the Dialog component.\n" || sent.Messages[1].Content != "Be terse." {
		t.Fatalf("provider body = %s", (*g.bodies)[0])
	}
	turns := recorder.recorded()
	if len(turns) != 2 || turns[0].Segments[0].Kind != api.AgentContextSegmentInjected || turns[0].Segments[1].Kind != api.AgentContextSegmentSystem {
		t.Fatalf("turns = %+v", turns)
	}
	recorder.mu.Lock()
	events := append([]agentcontextstore.ReadEvent(nil), recorder.events...)
	recorder.mu.Unlock()
	if len(events) != 2 || events[0].Kind != api.AgentContextEventInject || events[0].Resolution.ID != "res-1" || events[0].Source != api.AgentContextRunSourceHeader {
		t.Fatalf("inject events = %+v", events)
	}

	before := len(*g.bodies)
	for _, tc := range []struct {
		name, path, value string
		pinErr            error
		off               bool
		code              int
		want              string
	}{
		{name: "malformed", path: "/v1/chat/completions", value: "Front End", code: http.StatusBadRequest, want: "agent_context_invalid"},
		{name: "embeddings", path: "/v1/embeddings", value: "frontend", code: http.StatusBadRequest, want: "agent_context_injection_unsupported"},
		{name: "unknown package", path: "/v1/chat/completions", value: "nope", pinErr: agentcontextstore.ErrNotFound, code: http.StatusNotFound, want: "agent_context_not_found"},
		{name: "too large", path: "/v1/chat/completions", value: "big@2", pinErr: agentcontextstore.ErrPinnedTooLarge, code: http.StatusUnprocessableEntity, want: "agent_context_pinned_too_large"},
		{name: "capability off", path: "/v1/chat/completions", value: "frontend@1", off: true, code: http.StatusForbidden, want: "agent_contexts_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g.handler.AgentContextPins = &fakePinner{err: tc.pinErr}
			g.handler.AgentContextsEnabled = func(string, api.Plan) bool { return !tc.off }
			got := g.call(tc.path, `{"model":"gpt-4o","input":"x","messages":[]}`, map[string]string{api.AgentContextHeader: tc.value})
			if got.Code != tc.code || !strings.Contains(got.Body.String(), tc.want) {
				t.Fatalf("= %d %s; want %d %s", got.Code, got.Body.String(), tc.code, tc.want)
			}
		})
	}
	if len(*g.bodies) != before {
		t.Fatal("a refused injection reached the provider")
	}
}

func TestAIGatewayInjectsBindingContext(t *testing.T) {
	g := newContextGateway(t, func(i *Integration) {
		i.BindingContexts = map[string]BindingContext{"app-1": {Package: "frontend", Version: 2}}
	})
	pinner := &fakePinner{files: []agentcontext.PinnedFile{{Package: "frontend", Version: 2, Path: "instructions/ui.md", Text: []byte("Use Dialog.\n")}}}
	g.handler.AgentContextPins = pinner
	chat := `{"model":"gpt-4o","max_tokens":5,"messages":[{"role":"user","content":"Hello"}]}`
	got := g.call("/v1/chat/completions", chat, nil)
	if got.Code != http.StatusOK || got.Header().Get(api.AgentContextHeader) != "frontend@2;res=res-1" {
		t.Fatalf("bound call = %d %q %s", got.Code, got.Header().Get(api.AgentContextHeader), got.Body.String())
	}
	if !strings.Contains((*g.bodies)[0], "<!-- context: frontend@2/instructions/ui.md -->") {
		t.Fatalf("binding context not injected: %s", (*g.bodies)[0])
	}
	got = g.call("/v1/chat/completions", chat, map[string]string{api.AgentContextHeader: "other@live"})
	if got.Code != http.StatusOK || got.Header().Get(api.AgentContextHeader) != "other@3;res=res-1" {
		t.Fatalf("the header must win over the binding: %d %q", got.Code, got.Header().Get(api.AgentContextHeader))
	}
	got = g.call("/v1/embeddings", `{"model":"text-embedding-3-small","input":"x"}`, nil)
	if got.Code != http.StatusOK || got.Header().Get(api.AgentContextHeader) != "" || strings.Contains((*g.bodies)[2], "context:") {
		t.Fatalf("a bound embeddings call = %d %q %s; want it served without injection", got.Code, got.Header().Get(api.AgentContextHeader), (*g.bodies)[2])
	}
}

// adr: 20261218233807 §3 — a binding never stops an app's AI calls: when
// its context cannot be served the call goes out unchanged, while a call
// that asked by header is still refused.
func TestAIGatewayForwardsBoundCallsItCannotInject(t *testing.T) {
	chat := `{"model":"gpt-4o","max_tokens":5,"messages":[{"role":"user","content":"Hello"}]}`
	for _, tc := range []struct {
		name       string
		setup      func(*Handler)
		headerCode int
	}{
		{"package gone", func(h *Handler) { h.AgentContextPins = &fakePinner{err: agentcontextstore.ErrNotFound} }, http.StatusNotFound},
		{"capability off", func(h *Handler) {
			h.AgentContextPins = &fakePinner{}
			h.AgentContextsEnabled = func(string, api.Plan) bool { return false }
		}, http.StatusForbidden},
		{"no pins on this gateway", func(h *Handler) { h.AgentContextPins = nil }, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newContextGateway(t, func(i *Integration) {
				i.BindingContexts = map[string]BindingContext{"app-1": {Package: "frontend", Version: 2}}
			})
			tc.setup(g.handler)
			got := g.call("/v1/chat/completions", chat, nil)
			if got.Code != http.StatusOK || got.Header().Get(api.AgentContextHeader) != "" || strings.Contains((*g.bodies)[0], "context:") {
				t.Fatalf("bound call = %d %q %s; want it forwarded unchanged", got.Code, got.Header().Get(api.AgentContextHeader), got.Body.String())
			}
			got = g.call("/v1/chat/completions", chat, map[string]string{api.AgentContextHeader: "frontend@2"})
			if got.Code != tc.headerCode {
				t.Fatalf("header call = %d %s; want %d", got.Code, got.Body.String(), tc.headerCode)
			}
		})
	}
}

// canaryPinner adds a canary to fakePinner: live is v3, the candidate v4.
type canaryPinner struct {
	fakePinner
	canary agentcontext.Canary
}

func (c *canaryPinner) LiveCanary(context.Context, string, string) (agentcontext.Canary, bool, error) {
	return c.canary, c.canary.ID != "", nil
}

// brokenCandidate fails to render the canary's candidate version.
type brokenCandidate struct{ canaryPinner }

func (b *brokenCandidate) Pinned(ctx context.Context, account, name string, version int) (api.AgentContextResolution, []agentcontext.PinnedFile, error) {
	if version == b.canary.Version {
		return api.AgentContextResolution{}, nil, agentcontextstore.ErrPinnedTooLarge
	}
	return b.canaryPinner.Pinned(ctx, account, name, version)
}

// adr: 20261218233807 amendment 9 — a canary candidate that cannot be
// rendered leaves its runs on live instead of failing their calls.
func TestAIGatewayCanaryFallsBackToLive(t *testing.T) {
	g := newContextGateway(t, nil)
	pinner := &brokenCandidate{canaryPinner{fakePinner: fakePinner{files: []agentcontext.PinnedFile{{Package: "frontend", Version: 3, Path: "a.md", Text: []byte("x\n")}}},
		canary: agentcontext.Canary{ID: "canary-1", Version: 4, Percent: 100}}}
	g.handler.AgentContextPins = pinner
	chat := `{"model":"gpt-4o","max_tokens":5,"messages":[{"role":"user","content":"Hello"}]}`
	got := g.call("/v1/chat/completions", chat, map[string]string{api.AgentContextHeader: "frontend@live", api.AgentContextRunHeader: "run-1"})
	if got.Code != http.StatusOK || got.Header().Get(api.AgentContextHeader) != "frontend@3;res=res-1" {
		t.Fatalf("canary run with a broken candidate = %d %q %s", got.Code, got.Header().Get(api.AgentContextHeader), got.Body.String())
	}
}

func TestAIGatewayCanaryAssignsRunsSticky(t *testing.T) {
	g := newContextGateway(t, nil)
	pinner := &canaryPinner{fakePinner: fakePinner{files: []agentcontext.PinnedFile{{Package: "frontend", Version: 3, Path: "a.md", Text: []byte("x\n")}}},
		canary: agentcontext.Canary{ID: "canary-1", Version: 4, Percent: 50}}
	g.handler.AgentContextPins = pinner
	chat := `{"model":"gpt-4o","max_tokens":5,"messages":[{"role":"user","content":"Hello"}]}`
	var inArm, outArm string
	for i := 0; inArm == "" || outArm == ""; i++ {
		key := fmt.Sprintf("run-%d", i)
		if agentcontext.CanaryArm(pinner.canary, key) {
			inArm = key
		} else {
			outArm = key
		}
	}
	for _, tc := range []struct {
		headers map[string]string
		want    string
	}{
		{map[string]string{api.AgentContextHeader: "frontend@live", api.AgentContextRunHeader: inArm}, "frontend@4;res=res-1"},
		{map[string]string{api.AgentContextHeader: "frontend@live", api.AgentContextRunHeader: inArm}, "frontend@4;res=res-1"},
		{map[string]string{api.AgentContextHeader: "frontend@live", api.AgentContextRunHeader: outArm}, "frontend@3;res=res-1"},
		{map[string]string{api.AgentContextHeader: "frontend@live"}, "frontend@3;res=res-1"},
		{map[string]string{api.AgentContextHeader: "frontend@2", api.AgentContextRunHeader: inArm}, "frontend@2;res=res-1"},
	} {
		got := g.call("/v1/chat/completions", chat, tc.headers)
		if got.Code != http.StatusOK || got.Header().Get(api.AgentContextHeader) != tc.want {
			t.Errorf("%v: %d %q; want %q", tc.headers, got.Code, got.Header().Get(api.AgentContextHeader), tc.want)
		}
	}
}

// adr: 20261218233807 amendment 10 — a hosted agent's binding injects its
// package into its runs' model calls and pins the run's resolution, and
// never stops them.
func TestAgentRunCallsGetTheAgentsContext(t *testing.T) {
	handler, _, authorizer, _ := agentRunHandler(t, true)
	pinner := &fakePinner{files: []agentcontext.PinnedFile{{Package: "reviews", Version: 3, Path: "a.md", Text: []byte("Be kind.\n")}}}
	recorder := &fakeContextRecorder{}
	handler.AgentContextPins, handler.AgentContextTurns = pinner, recorder
	handler.AgentContextsEnabled = func(string, api.Plan) bool { return true }
	call := func() *httptest.ResponseRecorder {
		run := AgentRunIdentity{AccountID: "account-1", RunID: "7c1e6a52-0000-4000-8000-000000000001", LeaseToken: "lease-1", AgentID: "agent-1", AgentVersion: 1}
		req := httptest.NewRequest(http.MethodPost, Prefix+"granted/v1/chat/completions",
			strings.NewReader(`{"model":"m","max_tokens":5,"messages":[{"role":"user","content":"Hello"}]}`)).
			WithContext(withRelayPrincipal(context.Background(), relayPrincipal{agentRun: &run}))
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp
	}
	if resp := call(); resp.Code != http.StatusOK || resp.Header().Get(api.AgentContextHeader) != "" {
		t.Fatalf("an unbound agent's call = %d %q", resp.Code, resp.Header().Get(api.AgentContextHeader))
	}
	authorizer.grant.Context = &BindingContext{Package: "reviews"}
	if resp := call(); resp.Code != http.StatusOK || resp.Header().Get(api.AgentContextHeader) != "reviews@3;res=res-1" {
		t.Fatalf("a bound agent's call = %d %q %s", resp.Code, resp.Header().Get(api.AgentContextHeader), resp.Body.String())
	}
	if len(recorder.events) != 1 || recorder.events[0].Package != "reviews" || recorder.events[0].Source != api.AgentContextRunSourceAgentRun {
		t.Fatalf("inject events = %+v", recorder.events)
	}
	handler.AgentContextPins = &fakePinner{err: agentcontextstore.ErrNotFound}
	handler.contextRenders = contextRenders{}
	if resp := call(); resp.Code != http.StatusOK || resp.Header().Get(api.AgentContextHeader) != "" {
		t.Fatalf("a call whose package is gone = %d %s; want it forwarded unchanged", resp.Code, resp.Body.String())
	}
	// A test run fails without the package it tests, and is no use of it.
	authorizer.grant.Context.Test = true
	if resp := call(); resp.Code == http.StatusOK {
		t.Fatal("a test run's call went out without its package")
	}
	handler.AgentContextPins, handler.contextRenders = pinner, contextRenders{}
	events := len(recorder.events)
	if resp := call(); resp.Code != http.StatusOK || resp.Header().Get(api.AgentContextHeader) != "reviews@3;res=res-1" || len(recorder.events) != events {
		t.Fatalf("a test run's call = %d %q, %d inject events", resp.Code, resp.Header().Get(api.AgentContextHeader), len(recorder.events)-events)
	}
}
