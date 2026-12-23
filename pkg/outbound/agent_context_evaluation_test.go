package outbound

import (
	"context"
	"encoding/json"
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
)

type fakeContextEvalStore struct {
	mu       sync.Mutex
	jobs     []AgentContextEvaluationJob
	items    map[string][]AgentContextEvaluationItem
	skipped  map[string]int
	codes    map[string]string
	finished int
}

func (f *fakeContextEvalStore) ClaimAgentContextEvaluation(context.Context) (AgentContextEvaluationJob, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.jobs) == 0 {
		return AgentContextEvaluationJob{}, false, nil
	}
	job := f.jobs[0]
	f.jobs = f.jobs[1:]
	return job, true, nil
}

func (f *fakeContextEvalStore) FinishAgentContextEvaluation(_ context.Context, job AgentContextEvaluationJob,
	items []AgentContextEvaluationItem, skipped int, code string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[job.ID], f.skipped[job.ID], f.codes[job.ID] = items, skipped, code
	f.finished++
	return nil
}

// fakeVersionPins serves pinned files by version.
type fakeVersionPins map[int][]agentcontext.PinnedFile

func (f fakeVersionPins) Pinned(_ context.Context, _, name string, version int) (api.AgentContextResolution, []agentcontext.PinnedFile, error) {
	files, ok := f[version]
	if !ok {
		return api.AgentContextResolution{}, nil, errFakeGone
	}
	return api.AgentContextResolution{Root: api.AgentContextPackageRef{Name: name, Version: version}}, files, nil
}

var errFakeGone = io.ErrUnexpectedEOF

func TestAgentContextEvaluationWorker(t *testing.T) {
	pins := fakeVersionPins{
		1: {{Package: "support", Version: 1, Path: "instructions/tone.md", Text: []byte("Be formal & <brief>.\n")}},
		2: {{Package: "support", Version: 2, Path: "instructions/tone.md", Text: []byte("Be friendly.\n")}},
	}
	var mu sync.Mutex
	var candidateBodies []string
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		content := "Hi there, happy to help!"
		if strings.Contains(string(raw), "You compare two answers") {
			content = `{"winner": "A"}`
		} else {
			mu.Lock()
			candidateBodies = append(candidateBodies, string(raw))
			mu.Unlock()
		}
		out, _ := json.Marshal(map[string]any{"model": "gpt-4o", "choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": content}}},
			"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 10}})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(out)
	}))
	t.Cleanup(upstream.Close)
	integration, err := NewIntegration(uuid.NewString(), upstream.URL, "token", nil, 100, 10, 10, 5*time.Second)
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
	resolver, err := NewStaticResolver([]Integration{integration})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(resolver, NewMemoryBackend(), upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	handler.CredentialResolver = &changingCredential{value: "Bearer provider-secret"}
	handler.AIGatewayEnabled = true
	handler.AgentContextPins = pins

	plain := []byte(`{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"Where is my order?"}]}`)
	injected, err := agentcontext.Inject(agentcontext.FormatOpenAI, plain, agentcontext.RenderPinned(pins[1]))
	if err != nil {
		t.Fatal(err)
	}
	sample := func(run string, body []byte) AgentContextEvaluationSample {
		return AgentContextEvaluationSample{RunKey: run, Turn: 1, IntegrationID: integration.ID, Model: "gpt-4o", RequestPath: "/v1/chat/completions",
			RequestBody: body, ResponseBody: []byte(`{"choices":[{"message":{"role":"assistant","content":"Your order ships today."}}]}`),
			ResponseContentType: "application/json", CostMillicents: 7}
	}
	job := AgentContextEvaluationJob{ID: "e-1", AccountID: integration.AccountID, Package: "support", BaseVersion: 1, CandidateVersion: 2,
		JudgeIntegrationID: integration.ID, JudgeModel: "gpt-4o-mini", SampleSize: 2, MaxLossRate: 20,
		Samples: []AgentContextEvaluationSample{sample("run-a", injected), sample("run-b", plain), sample("run-c", injected), sample("run-d", injected)}}
	store := &fakeContextEvalStore{items: map[string][]AgentContextEvaluationItem{}, skipped: map[string]int{}, codes: map[string]string{}}
	store.jobs = []AgentContextEvaluationJob{
		job,
		{ID: "e-gone", AccountID: integration.AccountID, Package: "support", BaseVersion: 1, CandidateVersion: 9, JudgeIntegrationID: integration.ID},
		{ID: "e-none", AccountID: integration.AccountID, Package: "support", BaseVersion: 1, CandidateVersion: 2, JudgeIntegrationID: integration.ID,
			JudgeModel: "m", SampleSize: 5, Samples: []AgentContextEvaluationSample{sample("run-b", plain)}},
		{ID: "e-judge", AccountID: uuid.NewString(), Package: "support", BaseVersion: 1, CandidateVersion: 2, JudgeIntegrationID: integration.ID},
	}
	worker := &AgentContextEvaluationWorker{Store: store, Handler: handler, CandidateFirst: func() bool { return true }}
	for range 4 {
		if ok, err := worker.ProcessOne(context.Background()); !ok || err != nil {
			t.Fatalf("processed=%t err=%v", ok, err)
		}
	}
	if ok, _ := worker.ProcessOne(context.Background()); ok {
		t.Fatal("claimed from an empty queue")
	}
	items := store.items["e-1"]
	if store.codes["e-1"] != "" || store.skipped["e-1"] != 1 || len(items) != 2 {
		t.Fatalf("e-1: code %q skipped %d items %+v", store.codes["e-1"], store.skipped["e-1"], items)
	}
	for i, run := range []string{"run-a", "run-c"} {
		if items[i].RunKey != run || items[i].Verdict != api.OutboundAIEvaluationItemWin || items[i].CandidateStatus != 200 || items[i].BaseCostMillicents != 7 {
			t.Errorf("item %d = %+v", i, items[i])
		}
	}
	for id, code := range map[string]string{"e-gone": contextEvalErrVersionGone, "e-none": contextEvalErrNoTurns, "e-judge": contextEvalErrJudge} {
		if store.codes[id] != code {
			t.Errorf("%s finished with %q; want %s", id, store.codes[id], code)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(candidateBodies) != 2 {
		t.Fatalf("candidate calls = %d; want 2", len(candidateBodies))
	}
	var body struct {
		Stream   *bool `json:"stream"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(candidateBodies[0]), &body); err != nil || len(body.Messages) != 2 ||
		body.Messages[0].Content != agentcontext.RenderPinned(pins[2]) || body.Messages[1].Content != "Where is my order?" ||
		(body.Stream != nil && *body.Stream) {
		t.Fatalf("candidate request = %s (%v)", candidateBodies[0], err)
	}
}
