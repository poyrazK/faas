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

	"github.com/google/uuid"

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

func (*suppliedCredential) SupplierAuthorization(context.Context, string) (string, error) {
	return "Bearer supplier-secret", nil
}

type suppliedFixture struct {
	*aiPreviewFixture
	models  *aimodels.Store
	handler *Handler
	mu      sync.Mutex
	// bodies are what the supplier received; status is what it answers.
	bodies []map[string]any
	status int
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
		status := f.status
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("OpenAI-Organization", "gregale-account")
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

func (f *suppliedFixture) flag(on bool) {
	f.handler.AIGatewayFlags = platformflags.NewSet(platformflags.NewSnapshot(platformflags.Groups{}, map[string]platformflags.Definition{
		platformflags.AIGateway: {Enabled: true, Default: true}, platformflags.GregaleModels: {Enabled: on, Default: on}}))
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
	f.must(f.models.Grant(ctx, f.account.ID, "g1", 1000, "test"))
	f.must(f.models.Grant(ctx, f.account.ID, "g1", 1000, "test")) // a retry counts once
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
	f.must(f.models.Grant(ctx, f.account.ID, "g1", 500, "test"))
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.call(ctx, f.handler, `{"model":"open-chat","messages":[{"role":"user","content":"hi"}],"max_tokens":500}`)
		}()
	}
	wg.Wait()
	served := int64(len(f.bodies))
	if b := f.balance(); b.CreditMillicents != 500-200*served || b.CreditMillicents < -200 || served == 0 {
		t.Fatalf("credit = %d after %d calls", b.CreditMillicents, served)
	}
}

func TestSuppliedModelRefusals(t *testing.T) {
	f := newSuppliedFixture(t)
	ctx := context.Background()
	f.must(f.models.Grant(ctx, f.account.ID, "g1", 100_000, "test"))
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
