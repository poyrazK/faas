package outbound

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/onebox-faas/faas/pkg/aimodels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func suppliedTestIntegration() Integration {
	origin, _ := url.Parse("https://supplier.test")
	return Integration{CredentialSource: CredentialSourceGregale, AIProvider: api.OutboundAIProviderOpenAI,
		SuppliedModels: map[string]SuppliedModel{
			"open-chat": {Name: "open-chat", SupplierID: "s", Origin: origin, SupplierModel: "vendor/chat", Kind: aimodels.KindChat,
				OutputField: "max_tokens", Price: AIPrice{Input: 100_000, Output: 200_000}, ContextTokens: 8000, MaxOutputTokens: 1000},
			"open-embed": {Name: "open-embed", SupplierID: "s", Origin: origin, SupplierModel: "vendor/embed", Kind: aimodels.KindEmbeddings,
				OutputField: "max_tokens", Price: AIPrice{Input: 1000}, ContextTokens: 8000},
		}}
}

// A shared supplier account must never receive a request that could reach
// stored data or a paid extra.
func TestSelectSuppliedModelAllowsOnlyReviewedRequests(t *testing.T) {
	const chat = `"model":"open-chat","messages":[{"role":"user","content":"hi"}]`
	for _, tc := range []struct {
		name, method, target, body string
		status                     int
	}{
		{"chat", "POST", "/v1/chat/completions", `{` + chat + `}`, 0},
		{"text parts and function tools", "POST", "/v1/chat/completions", `{"model":"open-chat","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"tools":[{"type":"function","function":{"name":"f"}}]}`, 0},
		{"embeddings", "POST", "/v1/embeddings", `{"model":"open-embed","input":"hi"}`, 0},
		{"store", "POST", "/v1/chat/completions", `{` + chat + `,"store":true}`, 400},
		{"service tier", "POST", "/v1/chat/completions", `{` + chat + `,"service_tier":"priority"}`, 400},
		{"web search", "POST", "/v1/chat/completions", `{` + chat + `,"web_search_options":{}}`, 400},
		{"repeated field", "POST", "/v1/chat/completions", `{` + chat + `,"model":"open-embed"}`, 400},
		{"trailing data", "POST", "/v1/chat/completions", `{` + chat + `}{}`, 400},
		{"image", "POST", "/v1/chat/completions", `{"model":"open-chat","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"x"}}]}]}`, 400},
		{"built-in tool", "POST", "/v1/chat/completions", `{` + chat + `,"tools":[{"type":"web_search"}]}`, 400},
		{"capital Type hides a built-in tool", "POST", "/v1/chat/completions", `{` + chat + `,"tools":[{"type":"web_search","Type":"function","function":{"name":"f"}}]}`, 400},
		{"repeated tool type", "POST", "/v1/chat/completions", `{` + chat + `,"tools":[{"type":"web_search","type":"function","function":{"name":"f"}}]}`, 400},
		{"extra tool field", "POST", "/v1/chat/completions", `{` + chat + `,"tools":[{"type":"function","function":{"name":"f"},"web_search":{}}]}`, 400},
		{"built-in tool choice", "POST", "/v1/chat/completions", `{` + chat + `,"tool_choice":{"type":"web_search"}}`, 400},
		{"capital Type hides an image", "POST", "/v1/chat/completions", `{"model":"open-chat","messages":[{"role":"user","content":[{"type":"image_url","Type":"text","image_url":{"url":"x"}}]}]}`, 400},
		{"capital Content hides an image", "POST", "/v1/chat/completions", `{"model":"open-chat","messages":[{"role":"user","content":[{"type":"image_url"}],"Content":"hi"}]}`, 400},
		{"content object", "POST", "/v1/chat/completions", `{"model":"open-chat","messages":[{"role":"user","content":{"type":"image_url"}}]}`, 400},
		{"repeated message field", "POST", "/v1/chat/completions", `{"model":"open-chat","messages":[{"role":"user","content":"a","content":"b"}]}`, 400},
		{"stored audio", "POST", "/v1/chat/completions", `{"model":"open-chat","messages":[{"role":"assistant","audio":{"id":"a"}}]}`, 400},
		{"unknown stream option", "POST", "/v1/chat/completions", `{` + chat + `,"stream_options":{"include_usage":true,"x":1}}`, 400},
		{"tool conversation", "POST", "/v1/chat/completions", `{"model":"open-chat","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":null,"audio":null,"annotations":[],"tool_calls":[{"id":"c","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c","content":"ok"}],"tool_choice":{"type":"function","function":{"name":"f"}},"response_format":{"type":"json_schema","json_schema":{"name":"s","schema":{"type":"object"}}}}`, 0},
		{"embedding tokens", "POST", "/v1/embeddings", `{"model":"open-embed","input":[[1,2],[3]]}`, 0},
		{"embedding object", "POST", "/v1/embeddings", `{"model":"open-embed","input":[{"image":"x"}]}`, 400},
		{"output above the model", "POST", "/v1/chat/completions", `{` + chat + `,"max_tokens":1001}`, 400},
		{"limits disagree", "POST", "/v1/chat/completions", `{` + chat + `,"max_tokens":10,"max_completion_tokens":20}`, 400},
		{"negative n", "POST", "/v1/chat/completions", `{` + chat + `,"n":-1}`, 400},
		{"unknown model", "POST", "/v1/chat/completions", `{"model":"vendor/chat","messages":[{"role":"user","content":"hi"}]}`, 404},
		{"wrong kind", "POST", "/v1/embeddings", `{"model":"open-chat","input":"hi"}`, 404},
		{"query", "POST", "/v1/chat/completions?project=x", `{` + chat + `}`, 400},
		{"files", "GET", "/v1/files", ``, 403},
		{"stored completions", "GET", "/v1/chat/completions", ``, 403},
		{"responses", "POST", "/v1/responses", `{"model":"open-chat","input":"hi"}`, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "http://x"+tc.target, nil)
			got, refused := selectSuppliedModel(r, suppliedTestIntegration(), r.URL.Path, &aiRequest{body: []byte(tc.body)})
			switch {
			case tc.status == 0 && (refused != nil || got.Supplied == nil || got.Origin.Host != "supplier.test"):
				t.Fatalf("refused = %+v, integration = %+v", refused, got.Supplied)
			case tc.status != 0 && (refused == nil || refused.status != tc.status):
				t.Fatalf("refused = %+v, want status %d", refused, tc.status)
			}
		})
	}
	r := httptest.NewRequest("POST", "http://x/v1/chat/completions", nil)
	if _, refused := selectSuppliedModel(r, suppliedTestIntegration(), r.URL.Path, nil); refused == nil || refused.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("unbuffered body = %+v", refused)
	}
}

// A call that names no output limit gets one its input leaves room for.
func TestSuppliedOutputRoom(t *testing.T) {
	model := SuppliedModel{ContextTokens: 8000, MaxOutputTokens: 4000}
	for bytes, want := range map[int64]int64{40: 4000, 16_000: 3000, 200_000: suppliedMinOutputRoom} {
		if got := model.outputRoom(bytes); got != want {
			t.Errorf("%d bytes = %d, want %d", bytes, got, want)
		}
	}
	small := SuppliedModel{ContextTokens: 8000, MaxOutputTokens: 100}
	if got := small.outputRoom(200_000); got != 100 {
		t.Errorf("small model = %d", got)
	}
	long, _ := json.Marshal(strings.Repeat("a", 30_000))
	for body, want := range map[string]int64{
		`{"model":"open-chat","messages":[{"role":"user","content":` + string(long) + `}]}`:                  256,
		`{"model":"open-chat","messages":[{"role":"user","content":` + string(long) + `}],"max_tokens":900}`: 1000,
	} {
		r := httptest.NewRequest("POST", "http://x/v1/chat/completions", nil)
		got, refused := selectSuppliedModel(r, suppliedTestIntegration(), r.URL.Path, &aiRequest{body: []byte(body)})
		if refused != nil || got.Supplied.MaxOutputTokens != want {
			t.Fatalf("limit = %+v, %+v, want %d", got.Supplied, refused, want)
		}
	}
}

func TestSuppliedOutputRoomIgnoresHTMLEscapes(t *testing.T) {
	integration := suppliedTestIntegration()
	model := integration.SuppliedModels["open-chat"]
	model.ContextTokens, model.MaxOutputTokens = 10_000, 4000
	integration.SuppliedModels["open-chat"] = model
	r := httptest.NewRequest("POST", "http://x/v1/chat/completions", nil)
	ai := &aiRequest{body: []byte(`{"model":"open-chat","messages":[{"role":"user","content":"` + strings.Repeat("<p>&</p>", 1000) + `"}]}`)}
	got, refused := selectSuppliedModel(r, integration, r.URL.Path, ai)
	if refused != nil || got.Supplied.MaxOutputTokens != 4000 || !strings.Contains(string(ai.body), "<p>&</p>") {
		t.Fatalf("limit = %+v, %+v", got.Supplied, refused)
	}
}

// An app's ceiling bounds the whole call; the model's bounds one answer.
func TestSuppliedCeilingCountsAnswersOnce(t *testing.T) {
	ceiling := int64(3000)
	integration := suppliedTestIntegration() // 1000 tokens an answer
	model := integration.SuppliedModels["open-chat"]
	integration.Supplied = &model
	integration.BindingAIGuardrails = map[string]AIGuardrails{"app-1": {MaxOutputTokens: &ceiling}}
	if _, rejection := planForTest(t, integration, "app-1", "/v1/chat/completions", `{"model":"open-chat","max_tokens":900,"n":3}`); rejection != nil {
		t.Fatalf("3 x 900 under 3000 refused: %+v", rejection)
	}
	for body, want := range map[string]int64{`{"model":"open-chat","n":2}`: 1000, `{"model":"open-chat","n":6}`: 500} {
		plan, rejection := planForTest(t, integration, "app-1", "/v1/chat/completions", body)
		if rejection != nil || plan.facts.outputCeiling != want {
			t.Fatalf("%s: %+v %+v, want %d an answer", body, plan, rejection, want)
		}
	}
}

func TestRouteFallsBackWhenGregaleCannotServe(t *testing.T) {
	for _, tc := range []struct {
		status    int
		rejection string
		falls     bool
	}{
		{402, ReasonSuppliedCredit, true},
		{404, codeSuppliedNotFound, true},
		{403, codeSuppliedUnavailable, true},
		{429, ReasonSuppliedCredit + ReasonHeldSuffix, true},
		{400, "gregale_model_request_unsupported", false},
		{404, "", false},
		{403, "", false},
	} {
		w := newRouteAttemptWriter(httptest.NewRecorder(), "t", true)
		w.Header().Set("X-Gregale-Outbound-Rejection", tc.rejection)
		w.WriteHeader(tc.status)
		if w.discarded != tc.falls {
			t.Errorf("%d %s: fell back = %t", tc.status, tc.rejection, w.discarded)
		}
	}
}

func TestHeldSuppliedCreditIsRetryable(t *testing.T) {
	credit := int64(100)
	limits := aiBudgetLimits{suppliedCredit: &credit}
	reason, retry, _ := aiBudgetExhausted(time.Now().UTC(), aiBudgetState{inflightCost: 60}, limits, aiReservation{cost: 60})
	w := httptest.NewRecorder()
	writeAdmissionRefusal(w, reason, retryAfterSeconds(retry))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || w.Header().Get(ShouldRetryHeader) == "false" || !strings.Contains(w.Body.String(), codeSuppliedCreditHeld) {
		t.Fatalf("held credit = %d %v %s", w.Code, w.Header(), w.Body)
	}
}

func TestSuppliedPriceIgnoresTheReportedModel(t *testing.T) {
	integration := suppliedTestIntegration()
	if _, ok := aiPriceFor(integration, "gpt-5"); ok {
		t.Fatal("a catalog price applied to a supplied integration")
	}
	model := integration.SuppliedModels["open-chat"]
	integration.Supplied = &model
	if price, ok := aiPriceFor(integration, "gpt-5"); !ok || price != model.Price {
		t.Fatalf("price = %+v, %t", price, ok)
	}
}

func TestHideSupplier(t *testing.T) {
	for status, want := range map[int]int{200: 200, 302: 502, 400: 400, 401: 502, 402: 502, 404: 502, 422: 422, 429: 429, 500: 500} {
		resp := &http.Response{StatusCode: status, Header: http.Header{"Openai-Organization": {"gregale"}, "Content-Type": {"application/json"}, "Set-Cookie": {"a"}},
			Body: io.NopCloser(strings.NewReader("supplier account detail"))}
		hideSupplier(resp)
		body, _ := io.ReadAll(resp.Body)
		kept := status == 200 || status == 400 || status == 422
		if resp.StatusCode != want || len(resp.Header) != 1 || strings.Contains(string(body), "supplier account detail") != kept {
			t.Errorf("%d: got %d %v %s", status, resp.StatusCode, resp.Header, body)
		}
	}
}

type suppliedCredential struct{ changingCredential }

func (*suppliedCredential) SupplierAuthorization(context.Context, string, *url.URL) (string, error) {
	return "Bearer supplier-secret", nil
}

type suppliedFixture struct {
	*aiPreviewFixture
	models  *aimodels.Store
	handler *Handler
	mu      sync.Mutex
	// bodies are what the supplier received; status is what it answers.
	bodies     []map[string]any
	status     int
	retryAfter string
}

// newSuppliedFixture connects a Pro account to one supplied model at USD 1
// per million input tokens and USD 2 per million output tokens. The supplier
// reports 1000 input and 500 output tokens: 200 millicents a call.
func newSuppliedFixture(t *testing.T) *suppliedFixture {
	t.Helper()
	f := &suppliedFixture{status: http.StatusOK}
	f.aiPreviewFixture = newAIPreviewFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer supplier-secret" || r.Header.Get("OpenAI-Project") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("supplier headers = %v", r.Header)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.bodies = append(f.bodies, body)
		status, retryAfter := f.status, f.retryAfter
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("OpenAI-Organization", "gregale-account")
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, `{"id":"1","object":"chat.completion","model":"vendor/chat","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}}`)
	}, state.OutboundAIPolicy{})
	ctx := context.Background()
	f.models = aimodels.New(f.pool)
	supplier := "s-" + uuid.NewString()[:8]
	f.must(f.models.PutSupplier(ctx, aimodels.SupplierUpdate{Name: supplier, Origin: f.upstream.URL, ResaleApproval: "contract 1",
		DailyCostLimitMillicents: 1_000_000, Enabled: true, SealedKey: []byte("sealed")}))
	f.must(f.models.PutModel(ctx, aimodels.Model{Name: "open-chat", Supplier: supplier, SupplierModel: "vendor/chat", Kind: aimodels.KindChat,
		OutputLimitField: "max_tokens", InputMillicentsPerMTok: 100_000, CachedInputMillicentsPerMTok: 100_000, OutputMillicentsPerMTok: 200_000,
		ContextTokens: 8000, MaxOutputTokens: 1000, Enabled: true}))
	id, err := f.models.Connect(ctx, f.account.ID, state.MaxCustomerOutboundIntegrations)
	f.must(err)
	again, err := f.models.Connect(ctx, f.account.ID, state.MaxCustomerOutboundIntegrations)
	if f.must(err); again != id {
		t.Fatalf("second connect = %s, want %s", again, id)
	}
	if _, err := f.store.BindOutboundIntegration(ctx, f.account.ID, f.app.ID, id); err != nil {
		t.Fatal(err)
	}
	f.offer.ID = id
	f.handler = f.aiPreviewFixture.handler(AIGatewayRollout{}, nil)
	f.handler.CredentialResolver = &suppliedCredential{}
	f.flag(true)
	return f
}

func (f *suppliedFixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *suppliedFixture) grant(ref string, amount int64) {
	f.t.Helper()
	_, err := f.models.Grant(context.Background(), f.account.ID, ref, amount, "test")
	f.must(err)
}

func (f *suppliedFixture) exec(sql string, args ...any) {
	f.t.Helper()
	_, err := f.pool.Exec(context.Background(), sql, args...)
	f.must(err)
}

func (f *suppliedFixture) flag(on bool) {
	f.handler.AIGatewayFlags = platformflags.NewSet(map[string]platformflags.Definition{
		platformflags.AIGateway: {Enabled: true, Default: true}, platformflags.GregaleModels: {Enabled: on, Default: on}})
}

func (f *suppliedFixture) balance() aimodels.Balance {
	f.t.Helper()
	b, err := f.models.Balance(context.Background(), f.account.ID)
	f.must(err)
	return b
}

const suppliedCall = `{"model":"open-chat","messages":[{"role":"user","content":"hi"}]}`

func TestSuppliedModelSpendsAllowanceThenCredit(t *testing.T) {
	f := newSuppliedFixture(t)
	ctx := context.Background()
	// No allowance and no credit: refused before the supplier sees it.
	refused := f.call(ctx, f.handler, suppliedCall)
	if refused.Code != http.StatusPaymentRequired || !strings.Contains(refused.Body.String(), codeSuppliedCredit) || refused.Header().Get(ShouldRetryHeader) != "false" || len(f.bodies) != 0 {
		t.Fatalf("no money = %d %s", refused.Code, refused.Body)
	}
	f.must(f.models.SetAllowances(ctx, aimodels.Allowances{ProMillicents: 300}))
	f.grant("g1", 1000)
	f.grant("g1", 1000) // a retry counts once
	for call, want := range []struct{ used, credit int64 }{{200, 1000}, {300, 900}, {300, 700}} {
		got := f.call(ctx, f.handler, suppliedCall)
		if got.Code != http.StatusOK || got.Header().Get("OpenAI-Organization") != "" {
			t.Fatalf("call %d = %d %v %s", call, got.Code, got.Header(), got.Body)
		}
		if b := f.balance(); b.AllowanceUsedMillicents != want.used || b.CreditMillicents != want.credit {
			t.Fatalf("after call %d: %+v, want %+v", call, b, want)
		}
	}
	if sent := f.bodies[0]; sent["model"] != "vendor/chat" || sent["max_tokens"] != float64(1000) {
		t.Fatalf("supplier received %v", sent)
	}
	usage, err := f.store.GetOutboundAIUsage(ctx, f.account.ID, f.offer.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if raw := fmt.Sprintf("%+v", usage); !strings.Contains(raw, "open-chat") || strings.Contains(raw, "vendor/chat") {
		t.Fatalf("usage = %s", raw)
	}
	suppliers, err := f.models.Suppliers(ctx)
	if err != nil || len(suppliers) != 1 || suppliers[0].SpentTodayMillicents != 600 {
		t.Fatalf("suppliers = %+v, %v", suppliers, err)
	}
}

// Concurrent calls must not spend the same credit: each reserves its worst
// case, so only as many run as the credit covers.
func TestSuppliedModelConcurrentCallsNeverOverspend(t *testing.T) {
	f := newSuppliedFixture(t)
	ctx := context.Background()
	f.grant("g1", 500)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.call(ctx, f.handler, `{"model":"open-chat","messages":[{"role":"user","content":"`+strings.Repeat("word ", 1600)+`"}],"max_tokens":500}`)
		}()
	}
	wg.Wait()
	served := int64(len(f.bodies))
	if b := f.balance(); b.CreditMillicents != 500-200*served || b.CreditMillicents < 0 || served == 0 {
		t.Fatalf("credit = %d after %d calls", b.CreditMillicents, served)
	}
}

func TestSuppliedModelRefusals(t *testing.T) {
	f := newSuppliedFixture(t)
	ctx := context.Background()
	f.grant("g1", 100_000)
	f.mu.Lock()
	f.status = http.StatusUnauthorized
	f.mu.Unlock()
	if got := f.call(ctx, f.handler, suppliedCall); got.Code != http.StatusBadGateway || strings.Contains(got.Body.String(), "vendor") {
		t.Fatalf("supplier 401 = %d %s", got.Code, got.Body)
	}
	f.mu.Lock()
	f.status = http.StatusOK
	f.mu.Unlock()
	if _, err := f.pool.Exec(ctx, `UPDATE ai_model_suppliers SET daily_cost_limit_millicents = 200`); err != nil {
		t.Fatal(err)
	}
	if got := f.call(ctx, f.handler, suppliedCall); got.Code != http.StatusOK {
		t.Fatalf("under the supplier limit = %d %s", got.Code, got.Body)
	}
	if got := f.call(ctx, f.handler, suppliedCall); got.Code != http.StatusServiceUnavailable || !strings.Contains(got.Body.String(), codeSupplierPaused) {
		t.Fatalf("at the supplier limit = %d %s", got.Code, got.Body)
	}
	f.flag(false)
	if got := f.call(ctx, f.handler, suppliedCall); got.Code != http.StatusForbidden || !strings.Contains(got.Body.String(), codeSuppliedUnavailable) {
		t.Fatalf("flag off = %d %s", got.Code, got.Body)
	}
	if err := f.store.DeleteOutboundIntegration(ctx, f.account.ID, f.offer.ID); err == nil {
		t.Fatal("the Gregale integration was deleted; calls in flight would go uncharged")
	}
}

func TestSuppliedModelCacheHidesTheSupplier(t *testing.T) {
	f := newSuppliedFixture(t)
	f.grant("g1", 100_000)
	f.exec(`UPDATE outbound_integrations SET response_cache_ttl_seconds = 60 WHERE id = $1`, f.offer.ID)
	for range 2 {
		got := f.call(context.Background(), f.handler, `{"model":"open-chat","temperature":0,"messages":[{"role":"user","content":"hi"}]}`)
		if got.Code != http.StatusOK || got.Header().Get("OpenAI-Organization") != "" {
			t.Fatalf("call = %d %v", got.Code, got.Header())
		}
	}
	if len(f.bodies) != 1 {
		t.Fatalf("supplier calls = %d, want the second answered from the cache", len(f.bodies))
	}
	// The caller's own Cache-Control counts, though the supplier never sees it.
	fresh := httptest.NewRequestWithContext(withRelayPrincipal(context.Background(), relayPrincipal{app: WorkloadIdentity{AccountID: f.account.ID, AppID: f.app.ID}}),
		http.MethodPost, "http://outboundd"+Prefix+f.offer.ID+"/v1/chat/completions", strings.NewReader(`{"model":"open-chat","temperature":0,"messages":[{"role":"user","content":"hi"}]}`))
	fresh.Header.Set("Content-Type", "application/json")
	fresh.Header.Set("Cache-Control", "no-cache")
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, fresh)
	if recorder.Code != http.StatusOK || len(f.bodies) != 2 {
		t.Fatalf("no-cache call = %d, supplier calls = %d", recorder.Code, len(f.bodies))
	}
	resp := &http.Response{StatusCode: 200, Header: http.Header{"Cache-Control": {"no-store"}}}
	if ttl := suppliedCacheTTL(resp, 60, time.Now()); ttl != 0 {
		t.Fatalf("no-store answer cached for %d s", ttl)
	}
}

// Each model can have another supplier, so one supplier's cooldown or
// failures must not stop the integration.
func TestSuppliedModelFailureStaysWithItsCall(t *testing.T) {
	f := newSuppliedFixture(t)
	ctx := context.Background()
	metrics, err := NewMetrics(prometheus.NewRegistry())
	f.must(err)
	f.handler.Metrics = metrics
	f.grant("g1", 1_000_000)
	f.exec(`UPDATE outbound_integrations SET max_retries = 0, circuit_breaker_failure_threshold = 1, circuit_breaker_open_seconds = 60 WHERE id = $1`, f.offer.ID)
	for _, failure := range []struct {
		status     int
		retryAfter string
	}{{http.StatusTooManyRequests, "60"}, {http.StatusInternalServerError, ""}} {
		f.mu.Lock()
		f.status, f.retryAfter = failure.status, failure.retryAfter
		f.mu.Unlock()
		if got := f.call(ctx, f.handler, suppliedCall); got.Code != failure.status {
			t.Fatalf("failing supplier = %d %s", got.Code, got.Body)
		}
		f.mu.Lock()
		f.status, f.retryAfter = http.StatusOK, ""
		f.mu.Unlock()
		if got := f.call(ctx, f.handler, suppliedCall); got.Code != http.StatusOK {
			t.Fatalf("after %d = %d %s", failure.status, got.Code, got.Body)
		}
	}
	var supplier string
	f.must(f.pool.QueryRow(ctx, `SELECT supplier.name FROM ai_model_suppliers supplier JOIN ai_supplied_models model ON model.supplier_id = supplier.id
		WHERE model.name = 'open-chat' AND supplier.origin = $1`, f.upstream.URL).Scan(&supplier))
	for outcome, want := range map[string]float64{supplierOK: 2, supplierBusy: 1, supplierFailed: 1, supplierRefused: 0} {
		if got := testutil.ToFloat64(metrics.supplierCalls.WithLabelValues(supplier, outcome)); got != want {
			t.Errorf("%s calls = %v, want %v", outcome, got, want)
		}
	}
}

type brokenBody struct{ io.Reader }

func (brokenBody) Close() error { return nil }

// An answer counts by how it ends, and a prompt the supplier's moderation
// flags is not a refusal of Gregale's account.
func TestObserveSupplierCall(t *testing.T) {
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	broken := io.MultiReader(strings.NewReader("data: x"), iotest.ErrReader(io.ErrUnexpectedEOF))
	for name, tc := range map[string]struct {
		ctx    context.Context
		status int
		body   io.Reader
		read   bool
		want   string
	}{
		"complete":            {context.Background(), 200, strings.NewReader("data: x"), true, supplierOK},
		"broken off":          {context.Background(), 200, broken, true, supplierFailed},
		"caller left":         {gone, 200, iotest.ErrReader(context.Canceled), true, ""},
		"closed early":        {context.Background(), 200, strings.NewReader("data: x"), false, supplierOK},
		"flagged prompt":      {context.Background(), 403, strings.NewReader(`{"error":{"code":"content_policy_violation"}}`), false, supplierRequest},
		"account not allowed": {context.Background(), 403, strings.NewReader(`{"error":{"message":"Your account is flagged"}}`), false, supplierRefused},
	} {
		metrics, err := NewMetrics(prometheus.NewRegistry())
		if err != nil {
			t.Fatal(err)
		}
		resp := &http.Response{StatusCode: tc.status, Body: brokenBody{tc.body}}
		(&Handler{Metrics: metrics}).observeSupplierCall(tc.ctx, "s", resp, nil)
		if tc.read {
			_, _ = io.Copy(io.Discard, resp.Body)
		}
		_ = resp.Body.Close()
		for _, outcome := range []string{supplierOK, supplierRequest, supplierBusy, supplierRefused, supplierFailed} {
			want := 0.0
			if outcome == tc.want {
				want = 1
			}
			if got := testutil.ToFloat64(metrics.supplierCalls.WithLabelValues("s", outcome)); got != want {
				t.Errorf("%s: %s = %v, want %v", name, outcome, got, want)
			}
		}
	}
}

func TestSupplierOutcome(t *testing.T) {
	live := context.Background()
	gone, cancel := context.WithCancel(live)
	cancel()
	for _, tc := range []struct {
		ctx    context.Context
		status int
		err    error
		want   string
	}{
		{live, 200, nil, supplierOK}, {live, 400, nil, supplierRequest}, {live, 413, nil, supplierRequest}, {live, 422, nil, supplierRequest},
		{live, 429, nil, supplierBusy}, {live, 302, nil, supplierRefused}, {live, 401, nil, supplierRefused}, {live, 402, nil, supplierRefused},
		{live, 404, nil, supplierRefused}, {live, 408, nil, supplierFailed}, {live, 503, nil, supplierFailed},
		{live, 0, context.DeadlineExceeded, supplierFailed}, {live, 0, &http.MaxBytesError{}, ""}, {gone, 0, context.Canceled, ""},
	} {
		if got := supplierOutcome(tc.ctx, &http.Response{StatusCode: tc.status}, tc.err); got != tc.want {
			t.Errorf("%d %v = %q, want %q", tc.status, tc.err, got, tc.want)
		}
	}
}

// Debt is paid from the allowance once, not in every later month.
func TestSuppliedModelDebtIsRepaidOnce(t *testing.T) {
	f := newSuppliedFixture(t)
	ctx := context.Background()
	f.must(f.models.SetAllowances(ctx, aimodels.Allowances{ProMillicents: 1000}))
	nextMonth := func() {
		f.exec(`UPDATE ai_model_wallets SET allowance_month = allowance_month - interval '1 month' WHERE account_id = $1`, f.account.ID)
	}
	f.exec(`UPDATE ai_model_wallets SET credit_millicents = -1500 WHERE account_id = $1`, f.account.ID)
	// The debt is larger than one allowance: refused, but it shrinks.
	if got := f.call(ctx, f.handler, suppliedCall); got.Code != http.StatusPaymentRequired {
		t.Fatalf("in debt = %d %s", got.Code, got.Body)
	}
	if b := f.balance(); b.CreditMillicents != -500 || b.AllowanceUsedMillicents != 1000 || b.AvailableMillicents != 0 {
		t.Fatalf("first month = %+v", b)
	}
	nextMonth()
	if got := f.call(ctx, f.handler, suppliedCall); got.Code != http.StatusOK {
		t.Fatalf("second month = %d %s", got.Code, got.Body)
	}
	if b := f.balance(); b.CreditMillicents != 0 || b.AllowanceUsedMillicents != 700 || b.AvailableMillicents != 300 {
		t.Fatalf("second month = %+v", b)
	}
	nextMonth()
	if b := f.balance(); b.AvailableMillicents != 1000 {
		t.Fatalf("third month = %+v", b)
	}
}

// The key must never go to a host other than the one it is stored for.
func TestSupplierKeyStaysWithItsOrigin(t *testing.T) {
	f := newSuppliedFixture(t)
	var id string
	f.must(f.pool.QueryRow(context.Background(), `SELECT id::text FROM ai_model_suppliers`).Scan(&id))
	old, _ := url.Parse(f.upstream.URL)
	f.exec(`UPDATE ai_model_suppliers SET origin = 'https://moved.test'`)
	resolver := &PostgresSealedCredentialResolver{pool: f.pool}
	if _, err := resolver.SupplierAuthorization(context.Background(), id, old); err == nil || !strings.Contains(err.Error(), "origin changed") {
		t.Fatalf("moved supplier = %v", err)
	}
	moved, _ := url.Parse("https://moved.test")
	if _, err := resolver.SupplierAuthorization(context.Background(), id, moved); err == nil || strings.Contains(err.Error(), "origin changed") {
		t.Fatalf("current origin = %v, want it to reach the unsealing", err)
	}
}
