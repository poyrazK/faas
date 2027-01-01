package outbound

// adr: 20261215080439 §3 — the run worker asks the account's own Anthropic
// integration for the next turn with the computer toolset, stores a turn
// with tool calls, ends the run with its answer (checking a schema answer
// and asking once more), and settles the calls under
// "sandbox_desktop_run".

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

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktoprun"
)

type fakeRunStore struct {
	mu       sync.Mutex
	jobs     []SandboxDesktopRunJob
	turns    map[string]SandboxDesktopRunTurn
	outcomes map[string]SandboxDesktopRunOutcome
	// stops is where each repeat of a recipe ended.
	stops     map[string]desktoprun.ReplayStop
	claimLost bool
}

func (s *fakeRunStore) ClaimSandboxDesktopRun(context.Context) (SandboxDesktopRunJob, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.jobs) == 0 {
		return SandboxDesktopRunJob{}, false, nil
	}
	job := s.jobs[0]
	s.jobs = s.jobs[1:]
	return job, true, nil
}

func (s *fakeRunStore) RecordSandboxDesktopRunTurn(_ context.Context, job SandboxDesktopRunJob, t SandboxDesktopRunTurn) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turns[job.ID] = t
	return true, nil
}

func (s *fakeRunStore) FinishSandboxDesktopRun(_ context.Context, job SandboxDesktopRunJob, o SandboxDesktopRunOutcome) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outcomes[job.ID] = o
	return true, nil
}

func (s *fakeRunStore) SweepSandboxDesktopRuns(context.Context) error { return nil }

func messagesResponse(content string, stop string) string {
	return `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":` + content +
		`,"stop_reason":"` + stop + `","usage":{"input_tokens":1000,"output_tokens":20,"cache_read_input_tokens":800}}`
}

func TestSandboxDesktopRunWorker(t *testing.T) {
	answers := []string{
		messagesResponse(`[{"type":"thinking","thinking":"","signature":"s1"},{"type":"tool_use","id":"t1","name":"screenshot","toolset_name":"computer","input":{}}]`, "tool_use"),
		messagesResponse(`[{"type":"text","text":"GOAL: not reached - 3 leads have no email\nExported 42 rows to leads.csv."}]`, "end_turn"),
		messagesResponse(`[{"type":"text","text":"GOAL: reached\n42 rows"}]`, "end_turn"),
		messagesResponse(`[{"type":"text","text":"{\"rows\": 42}"}]`, "end_turn"),
		messagesResponse(`[]`, "refusal"),
		`{"id":"resp_1","object":"response","status":"completed","output":[{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"e1"},` +
			`{"type":"computer_call","id":"cu_1","call_id":"call_1","actions":[{"type":"click","button":"left","x":10,"y":20}],"pending_safety_checks":[],"status":"completed"}],` +
			`"usage":{"input_tokens":900,"output_tokens":30,"input_tokens_details":{"cached_tokens":100}}}`,
		messagesResponse(`[{"type":"text","text":"GOAL: not reached"}]`, "end_turn"),
	}
	var mu sync.Mutex
	var bodies []string
	var paths []string
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		paths = append(paths, r.URL.Path)
		answer := answers[0]
		answers = answers[1:]
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer))
	}))
	defer upstream.Close()
	account := uuid.NewString()
	integration := func(id, accountID, provider string) Integration {
		i, err := NewIntegration(id, upstream.URL, "unused", nil, 100, 10, 10, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		i.AccountID, i.OwnerKind, i.ProviderAuthMode, i.CredentialSource = accountID, IntegrationOwnerCustomer, ProviderAuthManaged, CredentialSourceCustomerSealed
		i.AccountPlan = api.PlanPro
		i.AllowedMethods, i.AllowedPathPrefixes, i.AIProvider = []string{http.MethodPost}, []string{"/v1"}, provider
		return i
	}
	resolver, err := NewStaticResolver([]Integration{integration("claude", account, api.OutboundAIProviderAnthropic),
		integration("gpt", account, api.OutboundAIProviderOpenAI), integration("foreign", uuid.NewString(), api.OutboundAIProviderAnthropic)})
	if err != nil {
		t.Fatal(err)
	}
	backend := NewMemoryBackend()
	handler, err := NewHandler(resolver, backend, upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	handler.AIGatewayEnabled = true
	handler.CredentialResolver = &changingCredential{value: "provider-secret"}
	job := func(id, integrationID string, schema json.RawMessage, steps int) SandboxDesktopRunJob {
		j := SandboxDesktopRunJob{ID: id, SessionID: uuid.NewString(), AccountID: account, Goal: "Export last month's leads",
			IntegrationID: integrationID, Model: "claude-sonnet-5-5", Schema: schema, MaxSteps: 3}
		for range steps {
			j.Steps = append(j.Steps, desktoprun.Step{
				Content: json.RawMessage(`[{"type":"tool_use","id":"t0","name":"screenshot","toolset_name":"computer","input":{}}]`),
				Results: []desktoprun.Result{{ToolUseID: "t0", Toolset: "computer", Image: "AAAA"}}})
		}
		return j
	}
	schema := json.RawMessage(`{"type":"object","properties":{"rows":{"type":"integer"}},"required":["rows"]}`)
	store := &fakeRunStore{turns: map[string]SandboxDesktopRunTurn{}, outcomes: map[string]SandboxDesktopRunOutcome{},
		jobs: []SandboxDesktopRunJob{
			job("acts", "claude", nil, 0),
			job("answers", "claude", nil, 1),
			job("schema", "claude", schema, 1),
			job("refused", "claude", nil, 1),
			job("limit", "claude", nil, 3),
			job("openai", "gpt", nil, 0),
			job("foreign", "foreign", nil, 0),
			job("no reason", "claude", nil, 1),
		}}
	// ADR-20261215080439 amendment 8: only a run that keeps files is told so.
	store.jobs[0].FilesMode = api.SandboxDesktopRunFilesDownloads
	store.jobs[1].InputFiles = []string{"orders.csv"} // amendment 9
	worker := &SandboxDesktopRunWorker{Store: store, Handler: handler}
	for range 8 {
		if processed, err := worker.ProcessOne(context.Background()); !processed || err != nil {
			t.Fatalf("ProcessOne = %v, %v", processed, err)
		}
	}

	turn, ok := store.turns["acts"]
	if !ok || !strings.Contains(string(turn.Content), `"signature":"s1"`) || turn.Usage.Calls != 1 || turn.Usage.CacheReadTokens != 800 ||
		turn.AIRequestID == "" {
		t.Fatalf("acts turn = %+v, %v", turn, ok)
	}
	if len(bodies) != 7 {
		t.Fatalf("provider calls = %d", len(bodies))
	}
	for i, b := range bodies {
		if named := strings.Contains(b, "/workspace/orders.csv"); named != (i == 1) {
			t.Errorf("call %d names the input file: %t", i, named)
		}
	}
	for i, p := range paths {
		want := "/v1/messages"
		if i == 5 {
			want = "/v1/responses"
		}
		if p != want {
			t.Fatalf("provider path %d = %s, want %s", i, p, want)
		}
	}
	if b := bodies[5]; !strings.Contains(b, `"type":"computer"`) || !strings.Contains(b, `"store":false`) ||
		!strings.Contains(b, `"name":"request_help"`) || !strings.Contains(b, `"type":"function"`) || !strings.Contains(b, `"instructions"`) {
		t.Fatalf("openai request = %s", b)
	}
	first := bodies[0]
	if !strings.Contains(first, `"type":"computer_toolset_20260801"`) || !strings.Contains(first, `"name":"request_help"`) ||
		!strings.Contains(first, "Export last month") || strings.Contains(first, `"stream":true`) {
		t.Fatalf("first request = %s", first)
	}
	if !strings.Contains(first, "/workspace/outputs") || strings.Contains(bodies[1], "/workspace/outputs") {
		t.Fatalf("the output folder is in the wrong requests: %s\n%s", first, bodies[1])
	}
	if o := store.outcomes["answers"]; o.Answer == nil || *o.Answer != "Exported 42 rows to leads.csv." || o.ErrorCode != "" ||
		o.GoalReached == nil || *o.GoalReached || o.GoalProblem != "3 leads have no email" {
		t.Fatalf("answers = %+v", o)
	}
	if !strings.Contains(bodies[1], `"toolset_name":"computer"`) || !strings.Contains(bodies[1], `"data":"AAAA"`) {
		t.Fatalf("the step's screenshot did not go back: %s", bodies[1])
	}
	if o := store.outcomes["schema"]; string(o.Data) != `{"rows":42}` || o.Usage.Calls != 2 || o.Answer != nil ||
		o.GoalReached == nil || !*o.GoalReached { // The second answer has no line: the first one's stays.
		t.Fatalf("schema = %+v", o)
	}
	if !strings.Contains(bodies[3], "does not match the schema") {
		t.Fatalf("retry request = %s", bodies[3])
	}
	if o := store.outcomes["no reason"]; o.Answer == nil || *o.Answer == "" || o.ErrorCode != "" || o.GoalReached == nil || *o.GoalReached {
		t.Fatalf("a missed goal without a reason = %+v", o)
	}
	if o := store.outcomes["refused"]; o.ErrorCode != api.CodeSandboxDesktopRunRefused {
		t.Fatalf("refused = %+v", o)
	}
	if o := store.outcomes["limit"]; o.ErrorCode != api.CodeSandboxDesktopRunStepLimit || o.Usage.Calls != 0 {
		t.Fatalf("limit = %+v", o)
	}
	if turn, ok := store.turns["openai"]; !ok || !strings.Contains(string(turn.Content), `"call_id":"call_1"`) ||
		!strings.Contains(string(turn.Content), `"encrypted_content":"e1"`) || turn.Usage.CacheReadTokens != 100 || turn.Usage.InputTokens != 800 {
		t.Fatalf("openai turn = %+v, %v", turn, ok)
	}
	if o := store.outcomes["foreign"]; o.ErrorCode != api.CodeSandboxDesktopRunIntegration || o.Usage.Calls != 0 {
		t.Fatalf("foreign = %+v", o)
	}
	if row, ok := backend.AIUsageRollup("claude", AIUsageCallerSandboxDesktopRun, "claude-sonnet-5-5"); !ok || row.Requests != 6 {
		t.Fatalf("sandbox_desktop_run rollup = %+v, %v", row, ok)
	}
}
