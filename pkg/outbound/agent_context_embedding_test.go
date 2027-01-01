package outbound

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

type fakeEmbeddingStore struct {
	jobs []AgentContextEmbeddingJob
	busy []string
	done []AgentContextEmbedding
	// failed and released are texts' digests.
	failed, released string
	code             string
	final            bool
}

func (f *fakeEmbeddingStore) ClaimAgentContextEmbeddings(_ context.Context, kind string, busy []string) (AgentContextEmbeddingJob, bool, error) {
	f.busy = busy
	if len(f.jobs) == 0 || f.jobs[0].Kind != kind {
		return AgentContextEmbeddingJob{}, false, nil
	}
	job := f.jobs[0]
	f.jobs = f.jobs[1:]
	return job, true, nil
}

func (f *fakeEmbeddingStore) FinishAgentContextEmbeddings(_ context.Context, _ AgentContextEmbeddingJob, done []AgentContextEmbedding) error {
	f.done = done
	return nil
}

func (f *fakeEmbeddingStore) FailAgentContextEmbeddings(_ context.Context, job AgentContextEmbeddingJob, code string, final bool) error {
	f.code, f.final, f.failed = code, final, strings.Join(embeddingDigests(job), "")
	return nil
}

func (f *fakeEmbeddingStore) ReleaseAgentContextEmbeddings(_ context.Context, job AgentContextEmbeddingJob) error {
	f.released = strings.Join(embeddingDigests(job), "")
	return nil
}

func TestAgentContextEmbeddingWorker(t *testing.T) {
	const dimensions = 1536 // a batch of these is far over a captured response's bound
	status, calls, failFrom := http.StatusOK, 0, 0
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path != "/v1/embeddings" || req.Model != "embedder" || len(req.Input) > api.AgentContextEmbedBatchChunks {
			t.Errorf("request to %s: %s with %d inputs", r.URL.Path, req.Model, len(req.Input))
		}
		data := make([]map[string]any, 0, len(req.Input))
		for i := range req.Input { // last first: the index decides
			i = len(req.Input) - 1 - i
			v := make([]float32, dimensions)
			for d := range v {
				v[d] = 0.123456789
			}
			if strings.Contains(req.Input[i], "query") {
				v[0] = -0.123456789
			}
			data = append(data, map[string]any{"index": i, "embedding": v})
		}
		w.Header().Set("Content-Type", "application/json")
		if failFrom > 0 && calls >= failFrom {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data, "usage": map[string]any{"prompt_tokens": 4, "total_tokens": 4}})
	}))
	t.Cleanup(upstream.Close)
	integration, err := NewIntegration(uuid.NewString(), upstream.URL, "token", nil, 100, 100, 10, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	integration.AIProvider, integration.ProviderAuthMode = api.OutboundAIProviderOpenAI, ProviderAuthManaged
	integration.CredentialSource, integration.OwnerKind = CredentialSourceCustomerSealed, IntegrationOwnerCustomer
	integration.AccountID, integration.AccountPlan = uuid.NewString(), api.PlanPro
	integration.AllowedMethods, integration.AllowedPathPrefixes = []string{http.MethodPost}, []string{"/v1"}
	resolver, err := NewStaticResolver([]Integration{integration})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(resolver, NewMemoryBackend(), upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	handler.CredentialResolver, handler.AIGatewayEnabled = &changingCredential{value: "Bearer provider-secret"}, true

	run := func(kind, account string, texts ...string) *fakeEmbeddingStore {
		t.Helper()
		job := AgentContextEmbeddingJob{Kind: kind, AccountID: account, IntegrationID: integration.ID, Model: "embedder"}
		for i, s := range texts {
			job.Texts = append(job.Texts, AgentContextEmbeddingText{SHA256: string(rune('a' + i)), Text: s})
		}
		s := &fakeEmbeddingStore{jobs: []AgentContextEmbeddingJob{job}}
		if ok, err := (&AgentContextEmbeddingWorker{Store: s, Handler: handler, Kind: kind, Busy: &EmbeddingAccounts{}}).ProcessOne(t.Context()); !ok || err != nil {
			t.Fatalf("process: %v %v", ok, err)
		}
		return s
	}
	big := strings.Repeat(strings.Repeat("x", 99)+"\n", 300) // about 21 chunks: two calls
	s := run(AgentContextEmbedFile, integration.AccountID, big, "small\n", "")
	if len(s.done) != 3 || calls != 2 || s.done[0].Dimensions != dimensions || len(s.done[0].Vectors) != len(s.done[0].Lines)/2*dimensions ||
		len(s.done[0].Lines) < 2*api.AgentContextEmbedBatchChunks || len(s.done[1].Lines) != 2 || len(s.done[1].Vectors) != dimensions || len(s.done[2].Vectors) != 0 {
		t.Fatalf("files: code %s, %d calls, %d texts", s.code, calls, len(s.done))
	}
	s = run(AgentContextEmbedQuery, integration.AccountID, "a query")
	if len(s.done) != 1 || len(s.done[0].Vectors) != dimensions || int8(s.done[0].Vectors[0]) != -127 || int8(s.done[0].Vectors[1]) != 127 {
		t.Fatalf("query: %s %+v", s.code, len(s.done))
	}
	// The second call fails: a, wholly in the first, and the blank c are kept,
	// b and d were in it, and e was not sent.
	calls, failFrom = 0, 2
	many := strings.Repeat(strings.Repeat("x", 1400)+"\n", api.AgentContextEmbedBatchChunks)
	s = run(AgentContextEmbedFile, integration.AccountID, "small\n", many, "", many, many)
	if len(s.done) != 2 || s.done[0].SHA256 != "a" || s.done[1].SHA256 != "c" || s.failed != "bd" || s.released != "e" || s.code != embedErrCallFailed || s.final {
		t.Fatalf("a call in the middle: %d done, failed %q, released %q, %s", len(s.done), s.failed, s.released, s.code)
	}
	calls, failFrom = 0, 0
	if s = run(AgentContextEmbedQuery, uuid.NewString(), "a query"); s.code != embedErrUnavailable || !s.final || calls != 0 {
		t.Fatalf("another account's integration: %s, %d calls", s.code, calls)
	}
	status = http.StatusBadRequest
	if s = run(AgentContextEmbedQuery, integration.AccountID, "a query"); s.code != embedErrCallFailed || s.final {
		t.Fatalf("a refused call: %s final %v", s.code, s.final)
	}
}

func TestEmbeddingVectorsRefusesGaps(t *testing.T) {
	for _, body := range []string{`{`, `{"data":[]}`, `{"data":[{"index":1,"embedding":[1]}]}`, `{"data":[{"index":0,"embedding":[]}]}`} {
		if v, err := embeddingVectors([]byte(body), 1); err == nil {
			t.Errorf("%s gave %v", body, v)
		}
	}
}

// An account has one worker at a time, so a slow provider holds up no other
// account.
func TestEmbeddingAccountsAreClaimedOnce(t *testing.T) {
	s := &fakeEmbeddingStore{jobs: []AgentContextEmbeddingJob{{Kind: AgentContextEmbedQuery, AccountID: "a"}, {Kind: AgentContextEmbedQuery, AccountID: "b"}}}
	accounts := &EmbeddingAccounts{}
	for _, want := range []string{"", "a"} {
		if _, ok, err := accounts.claim(t.Context(), s, AgentContextEmbedQuery); !ok || err != nil || strings.Join(s.busy, ",") != want {
			t.Fatalf("claim without %v, want %q (%v %v)", s.busy, want, ok, err)
		}
	}
	accounts.done("a")
	if _, ok, err := accounts.claim(t.Context(), s, AgentContextEmbedQuery); ok || err != nil || strings.Join(s.busy, ",") != "b" {
		t.Fatalf("claim without %v (%v %v)", s.busy, ok, err)
	}
}
