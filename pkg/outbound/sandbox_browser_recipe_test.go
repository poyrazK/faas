// adr: 20261226090000 §3, §4 — the run worker plays a recipe's steps without
// the model, ends a run that wants no answer, and hands the run to the model
// at the step that no longer fits.
package outbound

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktoprun"
)

func (s *fakeRunStore) StopSandboxDesktopRunReplay(_ context.Context, job SandboxDesktopRunJob, stop desktoprun.ReplayStop) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stops == nil {
		s.stops = map[string]desktoprun.ReplayStop{}
	}
	s.stops[job.ID] = stop
	return !s.claimLost, nil
}

func TestRunWorkerPlaysARecipe(t *testing.T) {
	var bodies []string
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(messagesResponse(`[{"type":"text","text":"Ordered."}]`, "end_turn")))
	}))
	defer upstream.Close()
	account := uuid.NewString()
	var integrations []Integration
	for id, provider := range map[string]string{"claude": api.OutboundAIProviderAnthropic, "gpt": api.OutboundAIProviderOpenAI} {
		i, err := NewIntegration(id, upstream.URL, "unused", nil, 100, 10, 10, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		i.AccountID, i.OwnerKind, i.ProviderAuthMode, i.CredentialSource = account, IntegrationOwnerCustomer, ProviderAuthManaged, CredentialSourceCustomerSealed
		i.AccountPlan, i.AllowedMethods, i.AllowedPathPrefixes, i.AIProvider = api.PlanPro, []string{http.MethodPost}, []string{"/v1"}, provider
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
	handler.CredentialResolver = &changingCredential{value: "provider-secret"}

	const shop = "https://shop.test/"
	recipe := []desktoprun.RecipeStep{{Tool: "navigate", Input: map[string]any{"url": shop}},
		{Tool: "click", Input: map[string]any{"dialog": "none", "dialog_text": ""},
			Target: &desktoprun.RecipeTarget{Host: "shop.test", Role: "button", Name: "Order", N: 1, Count: 1}}}
	page := "URL: " + shop + "\nTitle: Shop\nControls:\n  {\"ref\":7,\"role\":\"button\",\"name\":\"Order\"}\nText:\nShop"
	// step is a recipe's turn that ran.
	step := func(id, tool, text string) desktoprun.Step {
		content, err := desktoprun.TurnContent(api.OutboundAIProviderAnthropic, desktoprun.ToolUse{ID: id, Name: tool, Input: []byte(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		return desktoprun.Step{Content: content, Results: []desktoprun.Result{{ToolUseID: id, Text: text}}}
	}
	opened, clicked := step("recipe_1_run", "navigate", page), step("recipe_2_run", "click", page)
	gone := step("recipe_2_wait2", "wait", "URL: "+shop+"\nTitle: Shop\nText:\nSold out")
	job := func(id, integration string, steps ...desktoprun.Step) SandboxDesktopRunJob {
		return SandboxDesktopRunJob{ID: id, SessionID: uuid.NewString(), AccountID: account, Goal: "Order a mug", IntegrationID: integration,
			Model: "claude-sonnet-5-6", MaxSteps: 10, View: api.SandboxBrowserRunViewText, Confirm: api.SandboxBrowserRunConfirmNever,
			StartURL: shop, Replay: recipe, Steps: steps}
	}
	quiet, after := job("quiet", "claude", opened, clicked), job("after", "claude", opened, gone)
	quiet.SkipAnswer = true
	after.ReplayStop = &desktoprun.ReplayStop{Step: 2, Reason: "gone"}
	store := &fakeRunStore{turns: map[string]SandboxDesktopRunTurn{}, outcomes: map[string]SandboxDesktopRunOutcome{}}
	worker := &SandboxDesktopRunWorker{Store: store, Handler: handler}
	run := func(j SandboxDesktopRunJob) error {
		t.Helper()
		store.jobs = append(store.jobs, j)
		_, err := worker.ProcessOne(context.Background())
		return err
	}
	for _, j := range []SandboxDesktopRunJob{job("start", "claude"), job("openai", "gpt"), job("next", "claude", opened), quiet} {
		if err := run(j); err != nil {
			t.Fatalf("%s: %v", j.ID, err)
		}
	}
	if len(bodies) != 0 {
		t.Fatalf("a repeat called the model: %v", bodies)
	}
	if turn := store.turns["start"]; !strings.Contains(string(turn.Content), `"id":"recipe_1_run"`) || turn.Usage.Calls != 0 {
		t.Errorf("first turn = %s, %+v", turn.Content, turn.Usage)
	}
	if turn := store.turns["openai"]; !strings.Contains(string(turn.Content), `"call_id":"recipe_1_run"`) {
		t.Errorf("an OpenAI run's turn = %s", turn.Content)
	}
	if turn := store.turns["next"]; !strings.Contains(string(turn.Content), `"ref":7`) {
		t.Errorf("second turn = %s", turn.Content)
	}
	if o := store.outcomes["quiet"]; o.Answer == nil || *o.Answer != api.SandboxBrowserRecipeSkippedAnswer || o.ErrorCode != "" || !store.stops["quiet"].Done {
		t.Errorf("skip_answer = %+v, stop %+v", o, store.stops["quiet"])
	}

	for _, j := range []SandboxDesktopRunJob{job("done", "claude", opened, clicked), job("gone", "claude", opened, gone), after} {
		if err := run(j); err != nil {
			t.Fatalf("%s: %v", j.ID, err)
		}
		if o := store.outcomes[j.ID]; o.Answer == nil || *o.Answer != "Ordered." {
			t.Errorf("%s = %+v", j.ID, o)
		}
	}
	if stop := store.stops["done"]; !stop.Done || !strings.Contains(bodies[0], "All of them ran") {
		t.Errorf("after the last step: stop %+v, request %s", stop, bodies[0])
	}
	if stop := store.stops["gone"]; stop.Done || stop.Step != 2 || stop.Reason == "" || !strings.Contains(bodies[1], "stopped at saved step 2") {
		t.Errorf("a control gone: stop %+v, request %s", stop, bodies[1])
	}
	if _, again := store.stops["after"]; again || bodies[2] != bodies[1] {
		t.Errorf("a later call is not the same history: %s", bodies[2])
	}

	store.claimLost = true
	if err := run(job("lost", "claude", opened, clicked)); err == nil || len(bodies) != 3 {
		t.Errorf("a lost claim = %v after %d model calls", err, len(bodies))
	}
}
