//go:build metal

// adr: 20261226090000, 20261226110000, 20261226130000 — browser recipes,
// batches, schedules and signed requests, end to end in real microVMs. A
// scripted one-call run is saved as a recipe; the real outboundd then repeats
// it with other inputs and no model, one by one, as a batch and on a
// schedule. When the page changes, the model takes over.
//
// The page is a mocked public address, so no model provider or site is
// called. outboundd dials public addresses only, so where a model has to
// answer, outboundd is stopped and the test plays its turn (replayOrTurn).
package agentchain_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

const (
	recipePageURL = "https://example.com/gregale-recipe"
	recipeName    = "price"
	// recipeModel has a price in the integration's list. No call to it
	// succeeds: the credential is a placeholder.
	recipeModel = "claude-e2e-placeholder"
)

// recipePage prices ?item=: a quantity, a button that says look, then a
// button named after the item, which for a "slow" item comes after 4 seconds,
// longer than a repeat's first wait. The total is 3 for each.
func recipePage(look string) string {
	return `<!doctype html><title>Prices</title><h1>Prices</h1><form id=f><input id=q aria-label="Quantity"></form>` +
		`<button id=b type=button>` + look + `</button><p id=o></p><script>` +
		`const item=new URLSearchParams(location.search).get('item');` +
		`b.onclick=()=>setTimeout(()=>{const a=document.createElement('button');a.textContent='Add '+item;` +
		`a.onclick=()=>{o.textContent='Total for '+item+': '+3*Number(q.value)};document.body.append(a)},item.startsWith('slow')?4000:0)</script>`
}

// recipeRun is a run's request on the page whose button says look. A recipe's
// goal, first page and view come from the recipe.
func recipeRun(look string) api.SandboxBrowserRunRequest {
	return api.SandboxBrowserRunRequest{
		SandboxDesktopRunRequest: api.SandboxDesktopRunRequest{Recipe: recipeName, SkipAnswer: true},
		RequestRules: []api.SandboxBrowserRequestRule{{ID: "page", URL: recipePageURL + "*", Action: "mock", Status: http.StatusOK,
			Headers: map[string]string{"Content-Type": "text/html"}, Body: recipePage(look)}},
	}
}

func recipeInputs(item, quantity string) map[string]string {
	return map[string]string{"item": item, "quantity": quantity}
}

type recipeTrial struct {
	t           *testing.T
	ctx         context.Context
	d           *desktopTool
	client      apiClient
	integration string
}

func scriptCall(name string, in map[string]any) []scriptedCall {
	input, _ := json.Marshal(in)
	return []scriptedCall{{Name: name, Input: input}}
}

func lastText(steps []agentstore.SandboxDesktopRunStep) string {
	if len(steps) == 0 || len(steps[len(steps)-1].Results) == 0 {
		return ""
	}
	return steps[len(steps)-1].Results[0].Text
}

// replayOrTurn is outboundd's turn: the recipe's next step while it fits the
// page, then turn's calls as the model's.
func (r recipeTrial) replayOrTurn(turn func(steps []agentstore.SandboxDesktopRunStep) []scriptedCall) func(agentstore.ClaimedSandboxDesktopRun) error {
	return func(c agentstore.ClaimedSandboxDesktopRun) error {
		if len(c.Replay) == 0 || c.ReplayStopStep > 0 {
			return scriptedBrowserRunTurn(r.ctx, r.d.agents, c, turn)
		}
		var recipe []desktoprun.RecipeStep
		if err := json.Unmarshal(c.Replay, &recipe); err != nil {
			return err
		}
		stored, err := r.d.agents.SandboxDesktopRunSteps(r.ctx, c.ID)
		if err != nil {
			return err
		}
		var history []desktoprun.Step
		for _, st := range stored {
			step := desktoprun.Step{Content: st.Content}
			for _, res := range st.Results {
				step.Results = append(step.Results, desktoprun.Result{ToolUseID: res.ToolUseID, Toolset: res.Toolset, IsError: res.IsError, Text: res.Text})
			}
			history = append(history, step)
		}
		use, stop := desktoprun.NextReplay(recipe, history)
		if use == nil {
			if ok, err := r.d.agents.StopSandboxDesktopRunReplay(r.ctx, c, stop.Step, stop.Reason); err != nil || !ok {
				return fmt.Errorf("stop the repeat: %t %w", ok, err)
			}
			c.ReplayStopStep, c.ReplayStopReason = stop.Step, stop.Reason
			return scriptedBrowserRunTurn(r.ctx, r.d.agents, c, turn)
		}
		content, err := desktoprun.TurnContent(api.OutboundAIProviderAnthropic, *use)
		if err != nil {
			return err
		}
		c.Steps = len(stored)
		if ok, err := r.d.agents.RecordSandboxDesktopRunTurn(r.ctx, c, agentstore.SandboxDesktopRunTurn{Content: content}); err != nil || !ok {
			return fmt.Errorf("record the recipe's turn: %t %w", ok, err)
		}
		return nil
	}
}

func (r recipeTrial) start(body api.SandboxBrowserRunRequest) api.SandboxDesktopRun {
	r.t.Helper()
	var run api.SandboxDesktopRun
	r.client.do(http.MethodPost, "/v1/browser-runs", body, &run)
	return run
}

func (r recipeTrial) read(run api.SandboxDesktopRun) api.SandboxDesktopRun {
	r.t.Helper()
	var out api.SandboxDesktopRun
	r.client.do(http.MethodGet, "/v1/sandboxes/"+run.SandboxID+"/runs/"+run.ID, nil, &out)
	return out
}

// steps are a run's steps, logged when it did not go as wanted.
func (r recipeTrial) steps(id string) []agentstore.SandboxDesktopRunStep {
	r.t.Helper()
	steps, err := r.d.agents.SandboxDesktopRunSteps(r.ctx, id)
	if err != nil {
		r.t.Fatalf("read run %s's steps: %v", id, err)
	}
	return steps
}

// ended waits for the run outboundd works on to end.
func (r recipeTrial) ended(run api.SandboxDesktopRun) api.SandboxDesktopRun {
	r.t.Helper()
	for began := time.Now(); time.Since(began) < 6*time.Minute; time.Sleep(500 * time.Millisecond) {
		if run = r.read(run); api.SandboxDesktopRunEnded(run.State) {
			return run
		}
	}
	logBrowserSteps(r.t, r.steps(run.ID))
	r.t.Fatalf("run %s is still %s after 6 minutes", run.ID, run.State)
	return run
}

// checkRepeated is a run that ran every step of the recipe with no model.
func (r recipeTrial) checkRepeated(run api.SandboxDesktopRun, revision int, total string) {
	r.t.Helper()
	steps := r.steps(run.ID)
	if run.State != api.SandboxDesktopRunSucceeded || run.Recipe == nil || run.Recipe.State != api.SandboxBrowserRecipeCompleted ||
		run.Recipe.Revision != revision || run.Usage.Calls != 0 || run.Answer == nil || *run.Answer != api.SandboxBrowserRecipeSkippedAnswer ||
		!strings.Contains(lastText(steps), total) {
		logBrowserSteps(r.t, steps)
		r.t.Errorf("run %s, want %q: state=%s error=%+v recipe=%+v usage=%+v", run.ID, total, run.State, run.Error, run.Recipe, run.Usage)
	}
	if run.FinishedAt != nil {
		r.t.Logf("%s: %d turns, %.1f s with the session's start", total, len(steps), run.FinishedAt.Sub(run.CreatedAt).Seconds())
	}
}

// saveRecipe runs the errand once with a scripted model and saves it.
func (r recipeTrial) saveRecipe() {
	r.t.Helper()
	body := recipeRun("Show price")
	body.Recipe, body.SkipAnswer = "", false
	body.Goal, body.StartURL, body.View = "Find what 12 of tea cost", recipePageURL+"?item=tea", api.SandboxBrowserRunViewText
	body.IntegrationID, body.Model = r.integration, recipeModel
	run := r.start(body)
	res, err := driveDesktopRun(r.ctx, r.d, desktopRunEvalRequest{SessionID: run.SandboxID, runID: run.ID, TimeoutS: 420,
		think: r.replayOrTurn(func(steps []agentstore.SandboxDesktopRunStep) []scriptedCall {
			switch len(steps) {
			case 0:
				return scriptCall("navigate", map[string]any{"url": recipePageURL + "?item=tea"})
			case 1:
				return scriptCall("type", map[string]any{"ref": refOf(lastText(steps), "Quantity"), "text": "12"})
			case 2:
				return scriptCall("click", map[string]any{"ref": refOf(lastText(steps), "Show price")})
			case 3:
				return scriptCall("snapshot", nil) // Reads only: not a step of the recipe.
			case 4:
				return scriptCall("click", map[string]any{"ref": refOf(lastText(steps), "Add tea")})
			case 5:
				return scriptCall("wait_for_text", map[string]any{"text": "Total for tea"})
			}
			return nil
		})})
	steps := r.steps(run.ID)
	if err != nil || res.State != api.SandboxDesktopRunSucceeded || !strings.Contains(lastText(steps), "Total for tea: 36") {
		logBrowserSteps(r.t, steps)
		r.t.Fatalf("the run to save: %v %+v", err, res)
	}
	var recipe api.SandboxBrowserRecipe
	r.client.do(http.MethodPost, "/v1/browser-recipes", api.SandboxBrowserRecipeRequest{Name: recipeName, SandboxID: run.SandboxID, RunID: run.ID,
		Inputs: recipeInputs("tea", "12")}, &recipe)
	if recipe.Revision != 1 || recipe.StepCount != 5 || recipe.StartURL != recipePageURL+"?item={{item:query}}" ||
		recipe.Goal != "Find what {{quantity}} of {{item}} cost" || strings.Contains(string(recipe.Steps), "tea") {
		r.t.Fatalf("saved recipe: %+v %s", recipe, recipe.Steps)
	}
}

// takeOver repeats the recipe on a page whose button has another name: the
// model gets the page at that step, finishes, and its run replaces the recipe.
func (r recipeTrial) takeOver() {
	r.t.Helper()
	body := recipeRun("Get price")
	body.Inputs, body.SkipAnswer = recipeInputs("milk", "4"), false
	run := r.start(body)
	turns := 0
	res, err := driveDesktopRun(r.ctx, r.d, desktopRunEvalRequest{SessionID: run.SandboxID, runID: run.ID, TimeoutS: 420,
		think: r.replayOrTurn(func(steps []agentstore.SandboxDesktopRunStep) []scriptedCall {
			turns++
			switch turns {
			case 1:
				return scriptCall("click", map[string]any{"ref": refOf(lastText(steps), "Get price")})
			case 2:
				return scriptCall("snapshot", nil)
			case 3:
				return scriptCall("click", map[string]any{"ref": refOf(lastText(steps), "Add milk")})
			case 4:
				return scriptCall("wait_for_text", map[string]any{"text": "Total for milk"})
			}
			return nil
		})})
	run = r.read(run)
	steps := r.steps(run.ID)
	if err != nil || res.State != api.SandboxDesktopRunSucceeded || !strings.Contains(lastText(steps), "Total for milk: 12") ||
		run.Recipe == nil || run.Recipe.State != api.SandboxBrowserRecipeTakenOver || run.Recipe.StoppedAtStep != 3 ||
		!strings.Contains(run.Recipe.Reason, `"Show price"`) {
		logBrowserSteps(r.t, steps)
		r.t.Fatalf("the model's take-over: %v %+v %+v", err, res, run.Recipe)
	}
	var recipe api.SandboxBrowserRecipe
	r.client.do(http.MethodPost, "/v1/browser-recipes", api.SandboxBrowserRecipeRequest{Name: recipeName, SandboxID: run.SandboxID, RunID: run.ID,
		Inputs: recipeInputs("milk", "4"), Replace: true}, &recipe)
	if recipe.Revision != 2 || recipe.StepCount != 5 || !strings.Contains(string(recipe.Steps), "Get price") || strings.Contains(string(recipe.Steps), "Show price") {
		r.t.Fatalf("recipe saved over: %+v %s", recipe, recipe.Steps)
	}
}

func (r recipeTrial) batch(id string, done func(api.SandboxBrowserRunBatch) bool) api.SandboxBrowserRunBatch {
	r.t.Helper()
	var b api.SandboxBrowserRunBatch
	for began := time.Now(); time.Since(began) < 8*time.Minute; time.Sleep(500 * time.Millisecond) {
		b = api.SandboxBrowserRunBatch{}
		r.client.do(http.MethodGet, "/v1/browser-run-batches/"+id, nil, &b)
		if done(b) {
			return b
		}
	}
	r.t.Fatalf("batch %s after 8 minutes: %+v", id, b)
	return b
}

func batchFinished(b api.SandboxBrowserRunBatch) bool {
	return b.State == api.SandboxBrowserRunBatchFinished
}

// runBatch starts three runs on a plan with two at once.
func (r recipeTrial) runBatch() {
	r.t.Helper()
	body := api.SandboxBrowserRunBatchRequest{Run: recipeRun("Get price"),
		Inputs: []map[string]string{recipeInputs("rice", "2"), recipeInputs("salt & pepper", "5"), recipeInputs("slow oats", "7")}}
	var b api.SandboxBrowserRunBatch
	r.client.do(http.MethodPost, "/v1/browser-run-batches", body, &b)
	most, waited := 0, false
	b = r.batch(b.ID, func(b api.SandboxBrowserRunBatch) bool {
		most = max(most, b.Runs.Active)
		waited = waited || b.Runs.Active == 2 && b.Runs.Waiting == 1
		return batchFinished(b)
	})
	if most != 2 || !waited || b.Runs.Succeeded != 3 || len(b.Items) != 3 {
		r.t.Fatalf("batch: at most %d at once, third waited=%t: %+v", most, waited, b)
	}
	for i, total := range []string{"Total for rice: 6", "Total for salt & pepper: 15", "Total for slow oats: 21"} {
		r.checkRepeated(r.read(api.SandboxDesktopRun{ID: b.Items[i].RunID, SandboxID: b.Items[i].SandboxID}), 2, total)
	}
}

// cancelBatch cancels a batch with two runs going and one waiting.
func (r recipeTrial) cancelBatch() {
	r.t.Helper()
	body := api.SandboxBrowserRunBatchRequest{Run: recipeRun("Get price"),
		Inputs: []map[string]string{recipeInputs("slow a", "1"), recipeInputs("slow b", "1"), recipeInputs("slow c", "1")}}
	var b api.SandboxBrowserRunBatch
	r.client.do(http.MethodPost, "/v1/browser-run-batches", body, &b)
	r.batch(b.ID, func(b api.SandboxBrowserRunBatch) bool { return b.Runs.Active == 2 })
	r.client.do(http.MethodPost, "/v1/browser-run-batches/"+b.ID+"/cancel", nil, nil)
	if b = r.batch(b.ID, batchFinished); b.Runs.Cancelled != 3 || b.CancelledAt == nil {
		r.t.Fatalf("cancelled batch: %+v", b)
	}
	for _, item := range b.Items {
		if item.SandboxID != "" {
			waitSandboxClosed(r.t, r.ctx, r.d, item.SandboxID)
		}
	}
}

// runSchedule makes a daily schedule due now.
func (r recipeTrial) runSchedule() {
	r.t.Helper()
	run := recipeRun("Get price")
	run.Inputs = recipeInputs("jam", "9")
	var sc api.SandboxBrowserRunSchedule
	r.client.do(http.MethodPut, "/v1/browser-run-schedules/daily", api.SandboxBrowserRunScheduleRequest{Cron: "0 9 * * *", Timezone: "Europe/Istanbul", Run: run}, &sc)
	if sc.NextRunAt == nil || !sc.NextRunAt.After(time.Now()) {
		r.t.Fatalf("schedule: %+v", sc)
	}
	if _, err := r.d.h.Pool.Exec(r.ctx, `UPDATE sandbox_browser_run_schedules SET next_at = now(), try_at = now() WHERE account_id = $1`, r.d.account); err != nil {
		r.t.Fatalf("make the schedule due: %v", err)
	}
	var list api.SandboxBrowserRunBatchList
	for began := time.Now(); len(list.Batches) == 0; time.Sleep(500 * time.Millisecond) {
		if time.Since(began) > time.Minute {
			r.client.do(http.MethodGet, "/v1/browser-run-schedules/daily", nil, &sc)
			r.t.Fatalf("the due schedule started nothing in a minute: %+v", sc)
		}
		r.client.do(http.MethodGet, "/v1/browser-run-batches?schedule=daily", nil, &list)
	}
	b := r.batch(list.Batches[0].ID, batchFinished)
	if b.Schedule != "daily" || b.Runs.Succeeded != 1 || len(b.Items) != 1 {
		r.t.Fatalf("scheduled batch: %+v", b)
	}
	r.checkRepeated(r.read(api.SandboxDesktopRun{ID: b.Items[0].RunID, SandboxID: b.Items[0].SandboxID}), 2, "Total for jam: 27")
	sc = api.SandboxBrowserRunSchedule{}
	r.client.do(http.MethodGet, "/v1/browser-run-schedules/daily", nil, &sc)
	if sc.NextRunAt == nil || !sc.NextRunAt.After(time.Now()) || sc.LastError != "" {
		r.t.Errorf("schedule after its run: %+v", sc)
	}
}

// openSession opens a browser session and waits until it is ready.
func (r recipeTrial) openSession(body map[string]any) string {
	r.t.Helper()
	var sb struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	r.client.do(http.MethodPost, "/v1/sandboxes", body, &sb)
	for began := time.Now(); sb.State != "ready"; time.Sleep(500 * time.Millisecond) {
		if sb.State == "failed" || sb.State == "closed" || time.Since(began) > 4*time.Minute {
			r.t.Fatalf("session %s is %s after %s", sb.ID, sb.State, time.Since(began).Round(time.Second))
		}
		r.client.do(http.MethodGet, "/v1/sandboxes/"+sb.ID, nil, &sb)
	}
	return sb.ID
}

// checkSigning asks the host for a signature inside a session that signs its
// requests, checks it with the public key, and is refused in one that does not.
func (r recipeTrial) checkSigning(key ed25519.PublicKey, agent string) {
	r.t.Helper()
	sign := []string{"/run/faas/cli-bin/gregale", "--json", "sign-request", "--authority", "example.com"}
	for _, signed := range []bool{true, false} {
		id := r.openSession(map[string]any{"preset": "codex", "browser": true, "signed_requests": signed})
		got, err := r.d.exec(r.ctx, id, sign, false, false, 20*time.Second)
		if err != nil {
			r.t.Fatalf("ask for a signature: %v", err)
		}
		if signed {
			if err := verifySignature(got.Stdout, key, agent); got.ExitCode != 0 || err != nil {
				r.t.Errorf("signature: %v %+v", err, got)
			}
		} else if got.ExitCode == 0 || !strings.Contains(got.Stderr, "signed_requests") {
			r.t.Errorf("a session that does not sign got %+v", got)
		}
		r.client.do(http.MethodDelete, "/v1/sandboxes/"+id, nil, nil)
	}
}

// verifySignature checks the CLI's answer as a site does (RFC 9421 §3.2).
func verifySignature(answer string, key ed25519.PublicKey, agent string) error {
	var reply struct {
		Signed struct {
			Agent     string `json:"signature_agent"`
			Input     string `json:"signature_input"`
			Signature string `json:"signature"`
		} `json:"signed_request"`
	}
	if err := json.Unmarshal([]byte(answer), &reply); err != nil {
		return err
	}
	s := reply.Signed
	if s.Agent != `"`+agent+`"` {
		return fmt.Errorf("the agent is %s, not %s", s.Agent, agent)
	}
	m := regexp.MustCompile(`^sig1=:([A-Za-z0-9+/=]+):$`).FindStringSubmatch(s.Signature)
	params, ok := strings.CutPrefix(s.Input, "sig1=")
	if m == nil || !ok || !strings.HasPrefix(params, `("@authority" "signature-agent");`) {
		return fmt.Errorf("unexpected signature %+v", s)
	}
	sig, err := base64.StdEncoding.DecodeString(m[1])
	if err != nil {
		return err
	}
	base := "\"@authority\": example.com\n\"signature-agent\": " + s.Agent + "\n\"@signature-params\": " + params
	if !ed25519.Verify(key, []byte(base), sig) {
		return errors.New("the signature does not verify")
	}
	return nil
}

// signingKey writes a new signing key for vmmd and apid.
func signingKey(t *testing.T) (ed25519.PublicKey, string) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "browser-signing.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return public, path
}

func startRecipeTrial(t *testing.T, ctx context.Context, base string, extra ...string) recipeTrial {
	t.Helper()
	root := stageSandboxDrives(t, storagekey.AgentRunBaseRuntime, base)
	session := make([]byte, 32)
	_, _ = rand.Read(session)
	env := append(ageKeyEnv(t), "FAAS_STORAGE_BACKEND=local", "FAAS_STORAGE_ROOT="+root, "FAAS_SESSION_KEY="+hex.EncodeToString(session),
		"FAAS_SCHEDD_AGENT_RUNS=1", "FAAS_SCHEDD_AGENT_RUN_NODES=recipes.faas", "FAAS_VMMD_AGENT_RUNS=1",
		"FAAS_SCHEDD_SANDBOXES=1", "FAAS_AGENTD_SANDBOXES=1", "FAAS_SANDBOX_WEB_NETWORK=1", "FAAS_SANDBOX_WEB_NODE_EGRESS=1",
		"FAAS_SANDBOX_BROWSER=1", "FAAS_SANDBOX_BROWSER_ACTIONS_API=1", "FAAS_SANDBOX_BROWSER_REQUEST_RULES=1",
		"FAAS_SANDBOX_BROWSER_RUNS=1", "FAAS_AGENTD_SANDBOX_BROWSER_RUNS=1", "FAAS_OUTBOUNDD_SANDBOX_DESKTOP_RUNS=1", "FAAS_AI_GATEWAY_ENABLED=1",
		"FAAS_SANDBOX_BROWSER_RECIPES=1", "FAAS_SANDBOX_BROWSER_BATCHES=1", "FAAS_SANDBOX_BROWSER_SIGNING=1")
	env = append(env, extra...)
	// Only a registered node answers the gregale command inside a session,
	// which signs requests.
	e2etest.OverrideVMMDConfig(t, "[compute_node]\nname = \"recipes\"\n")
	pool := pgtest.OpenMigrated(t)
	h := e2etest.Start(t, pool, e2etest.APID|e2etest.Schedd|e2etest.VMMD|e2etest.GatewaySynthStub|e2etest.Agentd|e2etest.Outboundd, env...)
	t.Cleanup(func() {
		if t.Failed() {
			h.DumpLogs(t)
		}
	})
	if _, err := state.NewPgStore(h.Pool).UpsertRuntimeConfig(ctx, state.RuntimeConfigUpdate{Key: runtimeconfig.KeySandboxNodeMinFreeDiskGB,
		Scope: state.RuntimeConfigScopeGlobal, DesiredValue: json.RawMessage("0"), ApplyMode: state.RuntimeConfigApplyHot,
		Reason: "browser recipe metal test on a small test host"}); err != nil {
		t.Fatalf("turn the sandbox disk floor off: %v", err)
	}
	d := newDesktopTool(t, ctx, h)
	client := apiClient{t: t, base: h.APIDURL, token: d.token}
	var integration api.OutboundIntegrationOffer
	client.do(http.MethodPost, "/v1/outbound/integrations", api.CreateOutboundIntegrationRequest{Name: "anthropic", Origin: "https://api.anthropic.com",
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}, AIProvider: "anthropic"}, &integration)
	client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/credential", api.PutOutboundCredentialRequest{Authorization: "sk-ant-e2e-placeholder"}, nil)
	client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/ai-prices", api.PutOutboundAIPricesRequest{Entries: []api.OutboundAIPriceEntry{
		{ModelPrefix: "claude-", InputMillicentsPerMTok: 300_000, OutputMillicentsPerMTok: 1_500_000}}}, nil)
	return recipeTrial{t: t, ctx: ctx, d: d, client: client, integration: integration.ID}
}

func TestMetalBrowserRecipes(t *testing.T) {
	base := os.Getenv("FAAS_E2E_AGENT_RUN_BASE")
	if base == "" || os.Getenv("FAAS_TEST_KERNEL") == "" {
		t.Skip("set FAAS_E2E_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init and gregale-browser) and FAAS_TEST_KERNEL")
	}
	// The daemons inherit this process's environment, and no part of this
	// test calls a real model.
	_ = os.Unsetenv("FAAS_E2E_ANTHROPIC_API_KEY")
	const agent = "https://api.e2e.example"
	ctx := context.Background()
	public, keyPath := signingKey(t)
	r := startRecipeTrial(t, ctx, base, "FAAS_BROWSER_SIGNING_KEY_PATH="+keyPath, "FAAS_BROWSER_SIGNING_AGENT="+agent)
	serveOneCallDNS(t)
	step := func(name string, f func(recipeTrial)) {
		if !t.Run(name, func(t *testing.T) {
			r := r
			r.t, r.client.t = t, t
			f(r)
		}) {
			t.FailNow()
		}
	}

	step("signed requests", func(r recipeTrial) { r.checkSigning(public, agent) })
	if err := r.d.h.StopOutboundd(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	step("save a run as a recipe", recipeTrial.saveRecipe)
	if err := r.d.h.StartOutboundd(); err != nil {
		t.Fatal(err)
	}
	step("repeat with other inputs", func(r recipeTrial) {
		body := recipeRun("Show price")
		body.Inputs = recipeInputs("coffee", "7")
		r.checkRepeated(r.ended(r.start(body)), 1, "Total for coffee: 21")
	})
	step("wait for a slow page", func(r recipeTrial) {
		body := recipeRun("Show price")
		body.Inputs = recipeInputs("slow bread", "2")
		r.checkRepeated(r.ended(r.start(body)), 1, "Total for slow bread: 6")
	})
	step("ask the model when the page changed", func(r recipeTrial) {
		// outboundd hands the run to the model. The provider refuses the
		// placeholder credential, or a host without internet cannot reach it.
		body := recipeRun("Get price")
		body.Inputs = recipeInputs("milk", "4")
		run := r.ended(r.start(body))
		if run.State != api.SandboxDesktopRunFailed || run.Error == nil || run.Recipe == nil ||
			run.Recipe.State != api.SandboxBrowserRecipeTakenOver || run.Recipe.StoppedAtStep != 3 {
			logBrowserSteps(r.t, r.steps(run.ID))
			r.t.Fatalf("run on the changed page: state=%s error=%+v recipe=%+v", run.State, run.Error, run.Recipe)
		}
		r.t.Logf("the model's call ended with %+v", *run.Error)
	})
	if err := r.d.h.StopOutboundd(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	step("the model takes over and the recipe is saved again", recipeTrial.takeOver)
	if err := r.d.h.StartOutboundd(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.d.h.Pool.Exec(ctx, `UPDATE accounts SET plan = 'hobby' WHERE id = $1`, r.d.account); err != nil {
		t.Fatal(err)
	}
	step("a batch keeps to the plan's active runs", recipeTrial.runBatch)
	step("cancel a batch", recipeTrial.cancelBatch)
	step("a schedule", recipeTrial.runSchedule)
}
