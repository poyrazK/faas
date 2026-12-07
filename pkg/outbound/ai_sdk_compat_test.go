package outbound

// Official SDK compatibility: the provider SDKs apps actually use (openai,
// @anthropic-ai/sdk, @google/genai, pinned in testdata/sdk_compat) call the
// gateway the way a deployed app does, through their base-URL setting, and
// the gateway calls a provider stand-in that answers with the documented
// responses in testdata/provider_usage. The test checks both ends: the SDK
// parses every answer (plain and streamed), the output cap header and the
// budget refusal; and the provider receives the stored key in its own
// scheme, never the app's key or a Gregale header, with the output ceiling
// in the provider's field. Prod had no call against a real provider before
// release and no provider key is available to CI, so this is the closest
// check of the SDK side (AI gateway assessment 2026-11-28).
//
// It needs Node and the pinned SDKs: run it with `make test-ai-sdk-compat`,
// which installs them and sets GREGALE_AI_SDK_COMPAT=1. A plain `go test`
// skips it.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// sdkCompatKeys are the stored provider keys, one per integration, so the
// stand-in can tell which integration a request came through.
var sdkCompatKeys = map[string]string{
	"openai":        "sk-stored-openai",
	"openai-capped": "sk-stored-openai-capped",
	"anthropic":     "sk-ant-stored",
	"gemini":        "gemini-stored-key",
}

type sdkCompatCredentials struct{}

func (sdkCompatCredentials) Authorization(_ context.Context, integrationID string) (string, error) {
	return "Bearer " + sdkCompatKeys[integrationID], nil
}

// providerRequest is what the provider stand-in received.
type providerRequest struct {
	path   string
	header http.Header
	body   map[string]any
}

type providerStandIn struct {
	mu       sync.Mutex
	requests []providerRequest
}

func (p *providerStandIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	p.mu.Lock()
	p.requests = append(p.requests, providerRequest{path: r.URL.Path, header: r.Header.Clone(), body: body})
	p.mu.Unlock()
	stream, _ := body["stream"].(bool)
	fixture := ""
	switch {
	case strings.HasSuffix(r.URL.Path, "/chat/completions") && stream:
		fixture = "openai_chat_stream.sse"
	case strings.HasSuffix(r.URL.Path, "/chat/completions"):
		fixture = "openai_chat.json"
	case strings.HasSuffix(r.URL.Path, "/responses"):
		fixture = "openai_responses.json"
	case strings.HasSuffix(r.URL.Path, "/messages") && stream:
		fixture = "anthropic_stream.sse"
	case strings.HasSuffix(r.URL.Path, "/messages"):
		fixture = "anthropic_message.json"
	case strings.Contains(r.URL.Path, ":streamGenerateContent"):
		fixture = "gemini_stream.sse"
	case strings.Contains(r.URL.Path, ":generateContent"):
		fixture = "gemini_generate.json"
	default:
		http.Error(w, "the provider stand-in has no answer for "+r.URL.Path, http.StatusNotFound)
		return
	}
	response, err := os.ReadFile(filepath.Join("testdata", "provider_usage", fixture))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if strings.HasSuffix(fixture, ".sse") {
		w.Header().Set("Content-Type", "text/event-stream")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	_, _ = w.Write(response)
}

// received returns the requests that came through one integration.
func (p *providerStandIn) received(integrationID string) []providerRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []providerRequest
	for _, r := range p.requests {
		if providerKeyOf(r.header) == sdkCompatKeys[integrationID] {
			out = append(out, r)
		}
	}
	return out
}

// providerKeyOf reads the key from whichever scheme the request carries.
func providerKeyOf(h http.Header) string {
	if key := h.Get("X-Api-Key"); key != "" {
		return key
	}
	if key := h.Get("X-Goog-Api-Key"); key != "" {
		return key
	}
	return strings.TrimPrefix(h.Get("Authorization"), "Bearer ")
}

// sdkResult is one scenario's line from sdk_compat.mjs.
type sdkResult struct {
	Name      string  `json:"name"`
	OK        bool    `json:"ok"`
	Error     string  `json:"error"`
	Text      string  `json:"text"`
	Input     *int64  `json:"input"`
	Output    *int64  `json:"output"`
	Capped    *string `json:"capped"`
	Refused   bool    `json:"refused"`
	Status    int     `json:"status"`
	Code      string  `json:"code"`
	Message   string  `json:"message"`
	ElapsedMS int64   `json:"elapsed_ms"`
}

func TestOfficialSDKsThroughTheGateway(t *testing.T) {
	if os.Getenv("GREGALE_AI_SDK_COMPAT") != "1" {
		t.Skip("needs Node and the pinned SDKs: run make test-ai-sdk-compat")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("GREGALE_AI_SDK_COMPAT=1 but node is not on PATH")
	}
	sdkDir := filepath.Join("testdata", "sdk_compat")
	if _, err := os.Stat(filepath.Join(sdkDir, "node_modules")); err != nil {
		t.Fatalf("the SDKs are not installed in %s: run make test-ai-sdk-compat (%v)", sdkDir, err)
	}

	standIn := &providerStandIn{}
	upstream := httptest.NewTLSServer(standIn)
	t.Cleanup(upstream.Close)
	cached, write, write1h := int64(settleCachedInput), int64(settleCacheWrite), int64(settleCacheWrite1h)
	prices := ResolveAIPrices([]api.OutboundAIPriceEntry{
		{ModelPrefix: "gpt-settle", InputMillicentsPerMTok: settleInput, CachedInputMillicentsPerMTok: &cached, OutputMillicentsPerMTok: settleOutput},
		{ModelPrefix: "claude-settle", InputMillicentsPerMTok: settleInput, CachedInputMillicentsPerMTok: &cached,
			CacheWriteMillicentsPerMTok: &write, CacheWrite1hMillicentsPerMTok: &write1h, OutputMillicentsPerMTok: settleOutput},
		{ModelPrefix: "gemini-settle", InputMillicentsPerMTok: settleInput, CachedInputMillicentsPerMTok: &cached, OutputMillicentsPerMTok: settleOutput},
	})
	var integrations []Integration
	for _, spec := range []struct {
		id, provider string
		prefixes     []string
		dailyCost    *int64
	}{
		{"openai", api.OutboundAIProviderOpenAI, []string{"/v1"}, nil},
		// USD 0.05 a day: an uncapped call's reservation cannot fit, a
		// capped one can, and a 30,000-token ceiling never can.
		{"openai-capped", api.OutboundAIProviderOpenAI, []string{"/v1"}, int64Ref(5_000)},
		{"anthropic", api.OutboundAIProviderAnthropic, []string{"/v1"}, nil},
		// The prefixes `gregale add ai` sets. @google/genai 3.6.1 with a
		// custom baseUrl calls /v1/models/... (seen here), so /v1beta alone
		// refuses it with outbound_route_not_allowed.
		{"gemini", api.OutboundAIProviderGemini, []string{"/v1beta", "/v1", "/upload"}, nil},
	} {
		i, err := NewIntegration(spec.id, upstream.URL, "unused", []string{"app-1"}, 100, 10, 10, 30*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		i.AccountID, i.OwnerKind, i.ProviderAuthMode, i.CredentialSource = "account-1", IntegrationOwnerCustomer, ProviderAuthManaged, CredentialSourceCustomerSealed
		i.AccountPlan = api.PlanPro
		i.AllowedMethods, i.AllowedPathPrefixes, i.AIProvider = []string{http.MethodPost}, spec.prefixes, spec.provider
		i.AIPrices, i.DailyAICostLimit = prices, spec.dailyCost
		integrations = append(integrations, i)
	}
	resolver, err := NewStaticResolver(integrations)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(resolver, NewMemoryBackend(), upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	handler.AIGatewayEnabled = true
	handler.CredentialResolver = sdkCompatCredentials{}

	// The relay in front of the gateway: it verifies the app's workload
	// identity in production; here every caller is app-1. It counts the
	// calls the SDK made, retries included.
	var attempts sync.Map
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := attempts.LoadOrStore(r.URL.Path, new(atomic.Int64))
		n.(*atomic.Int64).Add(1)
		r = r.WithContext(withRelayIdentity(r.Context(), WorkloadIdentity{AccountID: "account-1", AppID: "app-1", InstanceID: "i-1"}))
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(gateway.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "sdk_compat.mjs")
	cmd.Dir = sdkDir
	cmd.Env = append(os.Environ(),
		"SDK_COMPAT_OPENAI_BASE="+gateway.URL+"/i/openai/v1",
		"SDK_COMPAT_OPENAI_CAPPED_BASE="+gateway.URL+"/i/openai-capped/v1",
		"SDK_COMPAT_ANTHROPIC_BASE="+gateway.URL+"/i/anthropic",
		"SDK_COMPAT_GEMINI_BASE="+gateway.URL+"/i/gemini",
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("sdk_compat.mjs: %v\n%s", err, stderr.String())
	}
	results := map[string]sdkResult{}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		var r sdkResult
		if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
			t.Fatalf("sdk_compat.mjs printed %q: %v", scanner.Text(), err)
		}
		results[r.Name] = r
	}

	t.Cleanup(func() {
		if t.Failed() {
			attempts.Range(func(path, n any) bool {
				t.Logf("the gateway received %d request(s) for %s", n.(*atomic.Int64).Load(), path)
				return true
			})
		}
	})

	t.Run("sdks parse every answer", func(t *testing.T) {
		for _, name := range []string{"openai_chat", "openai_chat_stream", "openai_responses", "anthropic_message", "anthropic_stream", "gemini_generate", "gemini_stream"} {
			r, ok := results[name]
			switch {
			case !ok:
				t.Errorf("%s: no result", name)
			case !r.OK:
				t.Errorf("%s: the SDK failed: %s", name, r.Error)
			case r.Text == "" || r.Input == nil || *r.Input <= 0 || r.Output == nil || *r.Output <= 0:
				t.Errorf("%s: the SDK read text %q, input %v, output %v; want the answer and its usage", name, r.Text, r.Input, r.Output)
			}
		}
	})

	t.Run("provider gets the stored key and no app or Gregale headers", func(t *testing.T) {
		for _, id := range []string{"openai", "anthropic", "gemini"} {
			got := standIn.received(id)
			if len(got) == 0 {
				t.Errorf("%s: the provider received no request with the stored key", id)
				continue
			}
			for _, r := range got {
				for name, values := range r.header {
					if strings.HasPrefix(strings.ToLower(name), "x-gregale") {
						t.Errorf("%s %s: the provider received %s", id, r.path, name)
					}
					for _, v := range values {
						if strings.Contains(v, "sk-app-placeholder") {
							t.Errorf("%s %s: the provider received the app's own key in %s", id, r.path, name)
						}
					}
				}
				// Each provider's own scheme, and only that one.
				switch id {
				case "anthropic":
					if r.header.Get("Authorization") != "" || r.header.Get("X-Api-Key") != sdkCompatKeys[id] {
						t.Errorf("%s %s: want only X-Api-Key, got %v", id, r.path, r.header)
					}
				case "gemini":
					if r.header.Get("Authorization") != "" || r.header.Get("X-Goog-Api-Key") != sdkCompatKeys[id] {
						t.Errorf("%s %s: want only X-Goog-Api-Key, got %v", id, r.path, r.header)
					}
				default:
					if r.header.Get("Authorization") != "Bearer "+sdkCompatKeys[id] {
						t.Errorf("%s %s: want Authorization Bearer, got %v", id, r.path, r.header)
					}
				}
			}
		}
	})

	t.Run("openai stream asks the provider for usage", func(t *testing.T) {
		for _, r := range standIn.received("openai") {
			if stream, _ := r.body["stream"].(bool); stream {
				options, _ := r.body["stream_options"].(map[string]any)
				if include, _ := options["include_usage"].(bool); !include {
					t.Errorf("a streamed call reached the provider without stream_options.include_usage: %v", r.body)
				}
				return
			}
		}
		t.Error("no streamed OpenAI call reached the provider")
	})

	t.Run("output cap is read by the sdk and written in the provider's field", func(t *testing.T) {
		r := results["openai_output_capped"]
		if !r.OK || r.Capped == nil {
			t.Fatalf("a call naming no max_tokens under a USD 0.05 cap should be answered with X-Gregale-AI-Output-Capped: %+v", r)
		}
		capped, err := strconv.ParseInt(*r.Capped, 10, 64)
		if err != nil || capped < api.OutboundAIBudgetOutputCapMinTokens {
			t.Fatalf("X-Gregale-AI-Output-Capped = %q", *r.Capped)
		}
		var sent *providerRequest
		for _, req := range standIn.received("openai-capped") {
			if _, named := req.body["max_tokens"]; !named {
				sent = &req
			}
		}
		if sent == nil {
			t.Fatal("the capped call did not reach the provider")
		}
		if got, _ := sent.body["max_completion_tokens"].(float64); int64(got) != capped {
			t.Errorf("the provider saw max_completion_tokens %v, the SDK read %d", sent.body["max_completion_tokens"], capped)
		}
	})

	t.Run("over budget refusal reaches the sdk once", func(t *testing.T) {
		r := results["openai_over_budget"]
		if !r.OK || !r.Refused || r.Status != http.StatusTooManyRequests {
			t.Fatalf("a 30,000-token ceiling under a USD 0.05 cap should reach the SDK as a 429: %+v", r)
		}
		if !strings.Contains(r.Message, "outbound_ai_reservation_exceeds_budget") && r.Code != "outbound_ai_reservation_exceeds_budget" {
			t.Errorf("the SDK error does not name outbound_ai_reservation_exceeds_budget: %+v", r)
		}
		// The same call cannot fit until the cap resets, so an SDK retry
		// only adds latency.
		n, ok := attempts.Load("/i/openai-capped/v1/chat/completions")
		if !ok {
			t.Fatal("the gateway received no request for /i/openai-capped/v1/chat/completions")
		}
		total := n.(*atomic.Int64).Load()
		if total != 2 { // the capped call and one refused call, no retries
			t.Errorf("the SDK sent %d requests for the capped and the refused call (want 2: no retry of the refusal); it spent %d ms", total, r.ElapsedMS)
		}
	})
}
