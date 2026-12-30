//go:build metal

// adr: 20261215080439 amendment 1 — the hosted run eval. The desktop bridge
// (serveDesktopBridge) also opens API desktop sessions and drives hosted
// computer-use runs on them: the run row is the store's, agentd acts on it
// as in production (FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS from the test's
// environment), and the bridge stands in for outboundd's model call: the
// request desktoprun.Request builds, sent to Anthropic's Messages API with
// FAAS_E2E_ANTHROPIC_API_KEY instead of through the AI gateway.
// scripts/agent-eval/desktop_eval.py --variants run uses it.
package agentchain_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/sandboxrunfiles"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

// addDesktopRunRoutes adds the run eval's routes to the bridge.
func addDesktopRunRoutes(t *testing.T, mux *http.ServeMux, d *desktopTool, writeJSON func(http.ResponseWriter, any, error)) {
	mux.HandleFunc("POST /session", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Resolution string `json:"resolution"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, nil, err)
			return
		}
		began := time.Now()
		id, err := openAPIDesktop(r.Context(), d, req.Resolution)
		writeJSON(w, map[string]any{"session_id": id, "open_s": time.Since(began).Seconds()}, err)
	})
	mux.HandleFunc("POST /session/close", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SessionID string `json:"session_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, nil, err)
			return
		}
		_, err := d.http(r.Context(), http.MethodDelete, "/v1/sandboxes/"+req.SessionID, nil, http.StatusOK)
		writeJSON(w, map[string]bool{"closed": err == nil}, err)
	})
	mux.HandleFunc("POST /run", func(w http.ResponseWriter, r *http.Request) {
		var req desktopRunEvalRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, nil, err)
			return
		}
		res, err := driveDesktopRun(r.Context(), d, req)
		t.Logf("bridge run %s: %s in %.0f s, %d steps, %d actions, err=%v", req.SessionID, res.State, res.AgentS, res.Steps, res.Actions, err)
		writeJSON(w, res, err)
	})
}

// openAPIDesktop opens a desktop session through the sandboxes API and
// waits for it to be ready: runs refuse agent-thread sessions.
func openAPIDesktop(ctx context.Context, d *desktopTool, resolution string) (string, error) {
	body := map[string]any{"preset": "desktop"}
	if resolution != "" {
		body["resolution"] = resolution
	}
	raw, err := d.http(ctx, http.MethodPost, "/v1/sandboxes", body, http.StatusCreated)
	if err != nil {
		return "", err
	}
	var sb struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(raw, &sb); err != nil || sb.ID == "" {
		return "", fmt.Errorf("create desktop session: %s", raw)
	}
	deadline := time.Now().Add(8 * time.Minute)
	for sb.State != "ready" {
		if sb.State == "failed" || sb.State == "closed" || time.Now().After(deadline) {
			return "", fmt.Errorf("desktop session %s is %s", sb.ID, sb.State)
		}
		time.Sleep(time.Second)
		if raw, err = d.http(ctx, http.MethodGet, "/v1/sandboxes/"+sb.ID, nil, http.StatusOK); err != nil {
			return "", err
		}
		if err := json.Unmarshal(raw, &sb); err != nil {
			return "", err
		}
	}
	// A session is ready before its screen is: wait for a screenshot.
	for n := 0; ; n++ {
		res, err := desktopStoreAction(ctx, d, sb.ID, fmt.Sprintf("wait-%d", n), "desktop_screenshot", agentstore.SandboxActionArgs{Screenshot: true})
		if err == nil && res.Screenshot.Key != "" {
			return sb.ID, nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("desktop session %s never showed a screen: %v", sb.ID, err)
		}
		time.Sleep(time.Second)
	}
}

type desktopRunEvalRequest struct {
	SessionID string `json:"session_id"`
	Goal      string `json:"goal"`
	Model     string `json:"model"`
	MaxSteps  int    `json:"max_steps"`
	TimeoutS  int    `json:"timeout_s"`
	// Script, when set, stands in for the model: each entry is one turn's
	// tool calls (computer toolset members), then the run answers.
	Script [][]scriptedCall `json:"script,omitempty"`
	// OpenAIScript stands in for an OpenAI model (amendment 3): each entry
	// is one turn's Responses output items, stored unchanged.
	OpenAIScript []json.RawMessage `json:"openai_script,omitempty"`
	// The rest is a browser run's (TestMetalBrowserRun): its view and
	// confirm rule, turn as a script that reads the steps so far (nil calls
	// answer the run), what a person does once the run waits for one, and
	// the model key when the environment does not hold it.
	view, confirm, key string
	turn               func(steps []agentstore.SandboxDesktopRunStep) []scriptedCall
	waiting            func(reason string) error
	// runID is a run that already exists, such as a one-call run.
	runID string
	// think stands in for the whole of outboundd's turn (TestMetalBrowserRecipes).
	think func(c agentstore.ClaimedSandboxDesktopRun) error
}

type scriptedCall struct {
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input,omitempty"`
	// Toolset is a computer member's in a browser run, whose other calls
	// are Gregale's own tools.
	Toolset string `json:"toolset,omitempty"`
}

type desktopRunEvalResult struct {
	RunID       string                     `json:"run_id"`
	State       string                     `json:"state"`
	Answer      string                     `json:"answer"`
	ErrorCode   string                     `json:"error_code,omitempty"`
	ErrorDetail string                     `json:"error_detail,omitempty"`
	Steps       int                        `json:"steps"`
	Blocks      int                        `json:"blocks"`
	Actions     int                        `json:"actions"`
	Screens     int                        `json:"screens"`
	Usage       api.SandboxDesktopRunUsage `json:"usage"`
	ModelS      float64                    `json:"model_s"`
	AgentS      float64                    `json:"agent_s"`
	// AgentdSteps is whether this harness's agentd groups a turn's actions.
	AgentdSteps bool `json:"agentd_steps"`
	// ActS is each turn's acting time: from the turn stored to the run
	// thinking again.
	ActS []float64 `json:"act_s"`
}

// driveDesktopRun creates a run on the session and answers its model turns
// until it ends.
func driveDesktopRun(ctx context.Context, d *desktopTool, req desktopRunEvalRequest) (desktopRunEvalResult, error) {
	res := desktopRunEvalResult{AgentdSteps: os.Getenv("FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS") == "1"}
	key := cmp.Or(req.key, os.Getenv("FAAS_E2E_ANTHROPIC_API_KEY"))
	if key == "" && req.Script == nil && req.OpenAIScript == nil && req.turn == nil && req.think == nil {
		return res, errors.New("set FAAS_E2E_ANTHROPIC_API_KEY for hosted runs")
	}
	if req.Model == "" {
		req.Model = "scripted"
	}
	if req.Goal == "" && (req.Script != nil || req.OpenAIScript != nil) {
		req.Goal = "scripted run"
	}
	if req.MaxSteps <= 0 {
		req.MaxSteps = 60
	}
	timeout := time.Duration(max(req.TimeoutS, 60)) * time.Second
	began := time.Now()
	id := req.runID
	if id == "" {
		var err error
		if id, _, err = d.agents.CreateSandboxDesktopRun(ctx, d.account, req.SessionID, uuid.NewString(), api.SandboxDesktopRunRequest{
			Goal: req.Goal, IntegrationID: uuid.NewString(), Model: req.Model, MaxSteps: req.MaxSteps,
			View: req.view, Confirm: req.confirm}, nil, 100, 100); err != nil {
			return res, fmt.Errorf("create run: %w", err)
		}
	}
	res.RunID = id
	var acting time.Time
	answered := -1 // the step whose request for a person was answered
	for {
		run, err := d.agents.GetSandboxDesktopRun(ctx, d.account, req.SessionID, id)
		if err != nil {
			return res, fmt.Errorf("read run: %w", err)
		}
		if run.FinishedAt != nil {
			res.State, res.ErrorCode, res.ErrorDetail, res.Usage = run.State, run.ErrorCode, run.ErrorDetail, run.Usage
			if run.Answer != nil {
				res.Answer = *run.Answer
			}
			break
		}
		if time.Since(began) > timeout {
			_, _ = d.agents.CancelSandboxDesktopRun(ctx, d.account, req.SessionID, id)
			res.State = "timed_out"
			break
		}
		if run.State == api.SandboxDesktopRunWaitingForPerson && req.waiting != nil && run.Steps != answered {
			if err := req.waiting(run.HelpReason); err != nil {
				return res, err
			}
			answered = run.Steps
		}
		c, ok, err := d.agents.ClaimSandboxDesktopRun(ctx, 5*time.Minute)
		if err != nil {
			return res, fmt.Errorf("claim run: %w", err)
		}
		if !ok {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if !acting.IsZero() {
			res.ActS = append(res.ActS, time.Since(acting).Seconds())
		}
		called := time.Now()
		if req.think != nil {
			err = req.think(c)
		} else if req.OpenAIScript != nil {
			err = scriptedOpenAIDesktopRunTurn(ctx, d.agents, c, req.OpenAIScript)
		} else if req.turn != nil {
			err = scriptedBrowserRunTurn(ctx, d.agents, c, req.turn)
		} else if req.Script != nil {
			err = scriptedDesktopRunTurn(ctx, d.agents, c, req.Script)
		} else {
			err = thinkDesktopRun(ctx, d.agents, key, c)
		}
		res.ModelS += time.Since(called).Seconds()
		if err != nil {
			return res, err
		}
		acting = time.Now()
	}
	res.AgentS = time.Since(began).Seconds()
	steps, err := d.agents.SandboxDesktopRunSteps(ctx, id)
	if err != nil {
		return res, err
	}
	res.Steps = len(steps)
	seqs := map[int]bool{}
	for _, st := range steps {
		for _, r := range st.Results {
			res.Blocks++
			if r.Seq > 0 {
				seqs[r.Seq] = true
			}
			if r.ShotSeq > 0 {
				res.Screens++
			}
		}
	}
	res.Actions = len(seqs)
	return res, nil
}

// thinkDesktopRun is one model turn of a claimed run, as outboundd's worker
// takes it (pkg/outbound think), without the AI gateway.
func thinkDesktopRun(ctx context.Context, store *agentstore.Store, key string, c agentstore.ClaimedSandboxDesktopRun) error {
	steps, err := store.SandboxDesktopRunSteps(ctx, c.ID)
	if err != nil {
		return err
	}
	in := desktoprun.Input{Model: c.Model, Goal: c.Goal, View: c.View, Confirm: c.Confirm}
	for _, st := range steps {
		step := desktoprun.Step{Content: st.Content}
		for _, r := range st.Results {
			step.Results = append(step.Results, desktoprun.Result{ToolUseID: r.ToolUseID, Toolset: r.Toolset, IsError: r.IsError,
				Text: r.Text, Image: r.Image})
		}
		in.Steps = append(in.Steps, step)
	}
	fail := func(code, detail string, usage api.SandboxDesktopRunUsage) error {
		_, err := store.FinishClaimedSandboxDesktopRun(ctx, c, agentstore.SandboxDesktopRunOutcome{ErrorCode: code, ErrorDetail: detail, Usage: usage})
		return err
	}
	if len(steps) >= c.MaxSteps {
		return fail(api.CodeSandboxDesktopRunStepLimit, fmt.Sprintf("the run took its %d steps", c.MaxSteps), api.SandboxDesktopRunUsage{})
	}
	body, err := desktoprun.Request(in)
	if err != nil {
		return err
	}
	usage := api.SandboxDesktopRunUsage{Calls: 1}
	raw, status, err := anthropicMessages(ctx, key, body)
	if err != nil || status != http.StatusOK {
		return fail(api.CodeSandboxDesktopRunFailed, fmt.Sprintf("model call: %v HTTP %d %.300s", err, status, raw), usage)
	}
	turn, err := desktoprun.ParseResponse(raw)
	if err != nil {
		return fail(api.CodeSandboxDesktopRunFailed, err.Error(), usage)
	}
	usage.InputTokens, usage.OutputTokens, usage.CacheReadTokens = turn.Usage.InputTokens, turn.Usage.OutputTokens, turn.Usage.CacheReadTokens
	if len(turn.ToolUses) > 0 {
		c.Steps = len(steps)
		_, err := store.RecordSandboxDesktopRunTurn(ctx, c, agentstore.SandboxDesktopRunTurn{Content: turn.Content, Note: turn.Note, Usage: usage})
		return err
	}
	answer := strings.TrimSpace(turn.Text)
	if answer == "" {
		return fail(api.CodeSandboxDesktopRunFailed, "the model ended the run without an answer ("+turn.StopReason+")", usage)
	}
	_, err = store.FinishClaimedSandboxDesktopRun(ctx, c, agentstore.SandboxDesktopRunOutcome{Answer: &answer, Usage: usage})
	return err
}

// scriptedDesktopRunTurn stores the script's next turn, or answers once
// the script is done.
func scriptedDesktopRunTurn(ctx context.Context, store *agentstore.Store, c agentstore.ClaimedSandboxDesktopRun, script [][]scriptedCall) error {
	steps, err := store.SandboxDesktopRunSteps(ctx, c.ID)
	if err != nil {
		return err
	}
	if len(steps) >= len(script) {
		answer := "scripted"
		_, err := store.FinishClaimedSandboxDesktopRun(ctx, c, agentstore.SandboxDesktopRunOutcome{Answer: &answer})
		return err
	}
	return recordScriptedTurn(ctx, store, c, len(steps), script[len(steps)], desktoprun.ToolsetName)
}

// scriptedBrowserRunTurn stores the turn the script writes from the steps so
// far, or answers once it writes none.
func scriptedBrowserRunTurn(ctx context.Context, store *agentstore.Store, c agentstore.ClaimedSandboxDesktopRun,
	turn func([]agentstore.SandboxDesktopRunStep) []scriptedCall) error {
	steps, err := store.SandboxDesktopRunSteps(ctx, c.ID)
	if err != nil {
		return err
	}
	calls := turn(steps)
	if calls == nil {
		answer := "scripted"
		_, err := store.FinishClaimedSandboxDesktopRun(ctx, c, agentstore.SandboxDesktopRunOutcome{Answer: &answer})
		return err
	}
	return recordScriptedTurn(ctx, store, c, len(steps), calls, "")
}

// recordScriptedTurn stores calls as the run's step n, of toolset's members
// when it names one.
func recordScriptedTurn(ctx context.Context, store *agentstore.Store, c agentstore.ClaimedSandboxDesktopRun, n int, calls []scriptedCall, toolset string) error {
	var blocks []map[string]any
	for k, call := range calls {
		input := call.Input
		if len(input) == 0 {
			input = json.RawMessage("{}")
		}
		block := map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d_%d", n, k), "name": call.Name, "input": input}
		if ts := cmp.Or(call.Toolset, toolset); ts != "" {
			block["toolset_name"] = ts
		}
		blocks = append(blocks, block)
	}
	content, err := json.Marshal(blocks)
	if err != nil {
		return err
	}
	c.Steps = n
	_, err = store.RecordSandboxDesktopRunTurn(ctx, c, agentstore.SandboxDesktopRunTurn{Content: content})
	return err
}

// scriptedOpenAIDesktopRunTurn stores the OpenAI script's next turn, or
// answers once the script is done.
func scriptedOpenAIDesktopRunTurn(ctx context.Context, store *agentstore.Store, c agentstore.ClaimedSandboxDesktopRun, script []json.RawMessage) error {
	steps, err := store.SandboxDesktopRunSteps(ctx, c.ID)
	if err != nil {
		return err
	}
	if len(steps) >= len(script) {
		answer := "scripted"
		_, err := store.FinishClaimedSandboxDesktopRun(ctx, c, agentstore.SandboxDesktopRunOutcome{Answer: &answer})
		return err
	}
	c.Steps = len(steps)
	_, err = store.RecordSandboxDesktopRunTurn(ctx, c, agentstore.SandboxDesktopRunTurn{Content: script[len(steps)]})
	return err
}

// runScriptedOpenAIDesktopRun is a hosted run with scripted OpenAI turns
// (ADR-20261215080439 amendment 3): agentd acts on computer_call actions,
// a call whose action fails still answers with the screen, and the
// Responses request built from the stored results carries every call's
// screenshot and the failure.
func runScriptedOpenAIDesktopRun(t *testing.T, ctx context.Context, d *desktopTool) {
	t.Helper()
	session, err := openAPIDesktop(ctx, d, "1280x800")
	if err != nil {
		t.Fatalf("open an API desktop: %v", err)
	}
	defer func() { _, _ = d.http(ctx, http.MethodDelete, "/v1/sandboxes/"+session, nil, http.StatusOK) }()
	if res, err := desktopStoreAction(ctx, d, session, "terminal-openai", "desktop_launch", agentstore.SandboxActionArgs{App: "xfce4-terminal"}); err != nil ||
		res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("start a terminal: %v %+v", err, res)
	}
	script := []json.RawMessage{
		json.RawMessage(`[{"type":"reasoning","id":"rs_0","summary":[],"encrypted_content":"e0"},
			{"type":"computer_call","id":"cu_0","call_id":"c0","pending_safety_checks":[],"actions":[{"type":"screenshot"}]}]`),
		json.RawMessage(`[{"type":"computer_call","id":"cu_1","call_id":"c1","pending_safety_checks":[],"actions":[
			{"type":"move","x":640,"y":400},
			{"type":"type","text":"echo openai-ok > /tmp/run-openai-check"},
			{"type":"keypress","keys":["ENTER"]}]}]`),
		json.RawMessage(`[{"type":"computer_call","id":"cu_2","call_id":"c2","pending_safety_checks":[],"actions":[
			{"type":"click","button":"left","x":5000,"y":10},
			{"type":"type","text":"echo never >> /tmp/run-openai-check"}]}]`),
	}
	res, err := driveDesktopRun(ctx, d, desktopRunEvalRequest{SessionID: session, OpenAIScript: script, TimeoutS: 300})
	if err != nil || res.State != api.SandboxDesktopRunSucceeded {
		t.Fatalf("scripted OpenAI run: %v %+v", err, res)
	}
	steps, err := d.agents.SandboxDesktopRunSteps(ctx, res.RunID)
	if err != nil || len(steps) != len(script) {
		t.Fatalf("run steps: %v (%d)", err, len(steps))
	}
	in := desktoprun.Input{Model: "scripted", Goal: "scripted run"}
	for i, st := range steps {
		step := desktoprun.Step{Content: st.Content}
		var shot bool
		for _, r := range st.Results {
			// Steps keep screenshots by reference; the worker's claim reads
			// them in. A stand-in image marks one that exists.
			image := ""
			if r.ShotSeq != 0 {
				image = "SHOT"
			}
			step.Results = append(step.Results, desktoprun.Result{ToolUseID: r.ToolUseID, Toolset: r.Toolset, IsError: r.IsError, Text: r.Text, Image: image})
			if strings.HasSuffix(r.ToolUseID, "#shot") {
				shot = r.ShotSeq != 0 && !r.IsError
			}
			if i < 2 && r.IsError {
				t.Errorf("step %d %s %s failed: %s", i, r.ToolUseID, r.Member, r.Text)
			}
		}
		if !shot {
			t.Errorf("step %d's computer_call got no screen: %+v", i, st.Results)
		}
		in.Steps = append(in.Steps, step)
	}
	last := steps[2].Results
	if len(last) != 3 || !last[0].IsError || last[1].Text != desktoprun.NotExecuted {
		t.Errorf("the failed call answered %+v", last)
	}
	body, err := desktoprun.OpenAIRequest(in)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(body), `"type":"computer_call_output"`); n != 3 || !strings.Contains(string(body), "An action failed") ||
		strings.Count(string(body), "base64,SHOT") != 3 ||
		!strings.Contains(string(body), `"encrypted_content":"e0"`) {
		t.Errorf("the Responses request has %d computer_call_output items: %.2000s", n, body)
	}
	got, err := d.exec(ctx, session, []string{"cat", "/tmp/run-openai-check"}, false, false, 20*time.Second)
	if err != nil || got.Stdout != "openai-ok\n" {
		t.Fatalf("the typed command did not run once: %v %q", err, got.Stdout)
	}
	t.Logf("scripted OpenAI run, agentd steps %t: %d actions, %.1f s in all", res.AgentdSteps, res.Actions, res.AgentS)
}

// anthropicMessages posts one Messages request, to Anthropic or to the base
// URL FAAS_E2E_ANTHROPIC_BASE_URL names, such as an AI gateway integration
// (https://ai.<domain>/i/<integration>), whose access token is then the key.
func anthropicMessages(ctx context.Context, key string, body []byte) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(api.SandboxDesktopRunCallTimeoutSec)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		cmp.Or(os.Getenv("FAAS_E2E_ANTHROPIC_BASE_URL"), "https://api.anthropic.com")+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("content-type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	return raw, res.StatusCode, err
}

// runScriptedDesktopRun is a hosted run with scripted turns on an API
// desktop session (ADR-20261215080439 amendment 1): a terminal, a chain of
// typing ending in a screenshot, and a turn that ends with an action. With
// the harness's FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS on, the chain is one
// action whose screenshot answers the screenshot block and the last turn's
// action answers with the screen; off, each block is its own action. Both
// leave the typed commands' file behind.
func runScriptedDesktopRun(t *testing.T, ctx context.Context, d *desktopTool) {
	t.Helper()
	session, err := openAPIDesktop(ctx, d, "1280x800")
	if err != nil {
		t.Fatalf("open an API desktop: %v", err)
	}
	defer func() { _, _ = d.http(ctx, http.MethodDelete, "/v1/sandboxes/"+session, nil, http.StatusOK) }()
	if res, err := desktopStoreAction(ctx, d, session, "terminal", "desktop_launch", agentstore.SandboxActionArgs{App: "xfce4-terminal"}); err != nil ||
		res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("start a terminal: %v %+v", err, res)
	}
	in := func(v any) json.RawMessage {
		raw, _ := json.Marshal(v)
		return raw
	}
	script := [][]scriptedCall{
		{{Name: "screenshot"}},
		{{Name: "mouse_move", Input: in(map[string]any{"coordinate": []int{640, 400}})},
			{Name: "type", Input: in(map[string]string{"text": "echo steps-ok > /tmp/run-steps-check"})},
			{Name: "key", Input: in(map[string]string{"text": "Return"})},
			// Amendment 5: a wait stays in the group.
			{Name: "wait", Input: in(map[string]any{"duration": 1})},
			{Name: "type", Input: in(map[string]string{"text": "echo two >> /tmp/run-steps-check"})},
			{Name: "key", Input: in(map[string]string{"text": "Return"})},
			{Name: "screenshot"}},
		{{Name: "key", Input: in(map[string]string{"text": "ctrl+l"})}},
	}
	res, err := driveDesktopRun(ctx, d, desktopRunEvalRequest{SessionID: session, Script: script, TimeoutS: 300})
	if err != nil || res.State != api.SandboxDesktopRunSucceeded {
		t.Fatalf("scripted run: %v %+v", err, res)
	}
	steps, err := d.agents.SandboxDesktopRunSteps(ctx, res.RunID)
	if err != nil || len(steps) != len(script) {
		t.Fatalf("run steps: %v (%d)", err, len(steps))
	}
	chain, last := steps[1].Results, steps[2].Results
	seqs := map[int]bool{}
	for _, r := range chain {
		if r.IsError {
			t.Fatalf("chain block %s %s failed: %s", r.ToolUseID, r.Member, r.Text)
		}
		seqs[r.Seq] = true
	}
	shot := chain[len(chain)-1]
	if shot.ShotSeq == 0 {
		t.Errorf("the chain's screenshot block has no screen: %+v", shot)
	}
	if res.AgentdSteps {
		if len(seqs) != 1 || shot.ShotSeq != shot.Seq {
			t.Errorf("grouped chain ran as %d actions (screenshot of action %d, block action %d)", len(seqs), shot.ShotSeq, shot.Seq)
		}
		if len(last) != 1 || last[0].ShotSeq == 0 {
			t.Errorf("a turn ending with an action got no screen after it: %+v", last)
		}
	} else if len(seqs) != len(chain) {
		// The wait is no action: its Seq 0 counts as the odd one.
		t.Errorf("ungrouped chain ran as %d actions, want %d", len(seqs)-1, len(chain)-1)
	}
	got, err := d.exec(ctx, session, []string{"cat", "/tmp/run-steps-check"}, false, false, 20*time.Second)
	if err != nil || got.Stdout != "steps-ok\ntwo\n" {
		t.Fatalf("the typed commands did not run: %v %q", err, got.Stdout)
	}
	t.Logf("scripted run, agentd steps %t: %d actions, act per turn %.2v s, %.1f s in all", res.AgentdSteps, res.Actions, res.ActS, res.AgentS)
}

// runOneCallDesktopRun opens a desktop and its run in one call (amendment
// 7). The first turn asks for the screen as soon as the session is ready,
// as a model does. Its desktop starts with a file (amendment 9). The run leaves
// that one, a file it wrote in a terminal and one its
// browser downloaded (amendment 8), the session closes with the run, and
// the files can still be read.
func runOneCallDesktopRun(t *testing.T, ctx context.Context, d *desktopTool) {
	t.Helper()
	// Amendment 9: a file the desktop starts with, in /workspace.
	const orders = "id\n41\n"
	snap, err := sandboxrunfiles.Upload(ctx, api.NewClient(d.h.APIDURL, d.token), []workspacearchive.File{{Name: "in/orders.csv", Size: int64(len(orders)),
		Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(orders)), nil }}})
	if err != nil {
		t.Fatalf("upload the run's file: %v", err)
	}
	raw, err := d.http(ctx, http.MethodPost, "/v1/desktop-runs", map[string]any{"goal": "write a file", "model": "scripted",
		"snapshot_id": snap.ID, "files": []string{"in/orders.csv"},
		"integration_id": makeOneCallIntegration(t, ctx, d, "one-call-desktop"), "resolution": "1280x800", "network": map[string]any{"mode": "none"}},
		http.StatusAccepted)
	var run api.SandboxDesktopRun
	if err != nil || json.Unmarshal(raw, &run) != nil || run.SandboxID == "" {
		t.Fatalf("one-call desktop run: %v %s", err, raw)
	}
	call := func(name string, input any) scriptedCall {
		raw, _ := json.Marshal(input)
		return scriptedCall{Name: name, Input: raw, Toolset: desktoprun.ToolsetName}
	}
	line := func(command string) []scriptedCall {
		return []scriptedCall{call("type", map[string]string{"text": command}), call("key", map[string]string{"text": "Return"})}
	}
	const turns = 5
	turn := func(steps []agentstore.SandboxDesktopRunStep) []scriptedCall {
		look := call("screenshot", struct{}{})
		switch len(steps) {
		case 0:
			return []scriptedCall{look}
		case 1:
			return []scriptedCall{call("key", map[string]string{"text": "ctrl+alt+t"}), call("wait", map[string]any{"duration": 4}), look}
		case 2:
			return append(append(line("mkdir -p /workspace/outputs/q4 /tmp/site && echo typed > '/workspace/outputs/q4/report 1.txt' && cp /workspace/in/orders.csv /workspace/outputs/ && ln -s /etc/passwd /workspace/outputs/link"),
				line("cd /tmp/site && echo downloaded > dl.bin && python3 -m http.server 8099 &")...), look)
		case 3:
			// The model would start the browser from the desktop; the test does.
			if res, err := desktopStoreAction(ctx, d, run.SandboxID, "browser", "desktop_launch",
				agentstore.SandboxActionArgs{App: "chromium", AppArgs: []string{"http://127.0.0.1:8099/dl.bin"}}); err != nil || res.ExitCode == nil || *res.ExitCode != 0 {
				t.Errorf("start the browser: %v %+v", err, res)
			}
			return []scriptedCall{call("wait", map[string]any{"duration": 8}), look}
		case 4:
			got, err := d.exec(ctx, run.SandboxID, []string{"sh", "-c", "ls -lA ~/ /workspace/outputs /workspace/outputs/q4 2>&1; readlink ~/Downloads"}, false, false, 20*time.Second)
			t.Logf("the desktop's folders (%v):\n%s", err, got.Stdout)
			return []scriptedCall{look}
		}
		return nil
	}
	res, err := driveDesktopRun(ctx, d, desktopRunEvalRequest{SessionID: run.SandboxID, runID: run.ID, turn: turn, TimeoutS: 420})
	steps, _ := d.agents.SandboxDesktopRunSteps(ctx, run.ID)
	if err != nil || res.State != api.SandboxDesktopRunSucceeded || len(steps) != turns {
		t.Fatalf("one-call desktop run: %v %+v (%d steps)", err, res, len(steps))
	}
	for i, st := range steps {
		for _, r := range st.Results {
			if r.IsError || r.Member == "screenshot" && r.ShotSeq == 0 {
				t.Errorf("turn %d: %s answered %+v", i, r.Member, r)
			}
		}
	}
	if closed := waitSandboxClosed(t, ctx, d, run.SandboxID); closed != "run_ended" {
		t.Errorf("the desktop closed as %q, want run_ended", closed)
	}
	checkDesktopRunFiles(t, ctx, d, run, map[string]string{"dl.bin": "downloaded\n", "q4/report 1.txt": "typed\n", "orders.csv": orders})
	t.Logf("one-call desktop run: %.1f s with the desktop's start, act per turn %.2v s", res.AgentS, res.ActS)
}

// checkDesktopRunFiles reads an ended run's files from apid. The link the run
// left beside them is not one.
func checkDesktopRunFiles(t *testing.T, ctx context.Context, d *desktopTool, run api.SandboxDesktopRun, want map[string]string) {
	t.Helper()
	raw, err := d.http(ctx, http.MethodGet, "/v1/sandboxes/"+run.SandboxID+"/runs/"+run.ID, nil, http.StatusOK)
	if err != nil || json.Unmarshal(raw, &run) != nil {
		t.Fatalf("read the ended run: %v %s", err, raw)
	}
	if run.FilesError != "" || run.FilesLeftOut != 1 || len(run.Files) != len(want) {
		t.Errorf("the run kept %+v, left out %d (%s); want %d files and one left out", run.Files, run.FilesLeftOut, run.FilesError, len(want))
	}
	for _, f := range run.Files {
		body, err := d.http(ctx, http.MethodGet, f.URL, nil, http.StatusOK)
		if err != nil || string(body) != want[f.Name] || f.Size != int64(len(body)) {
			t.Errorf("%s = %q, %v; want %q", f.Name, body, err, want[f.Name])
		}
	}
}

// desktopStoreAction runs one desktop action the way agentd's runs do: the
// sandboxes API leaves a desktop's actions to its agent.
func desktopStoreAction(ctx context.Context, d *desktopTool, session, key, kind string,
	args agentstore.SandboxActionArgs) (agentstore.SandboxActionResult, error) {
	a, _, err := d.agents.CreateSandboxAPIAction(ctx, d.account, session, kind, args, "e2e:"+session+":"+key, 1000)
	if err != nil {
		return agentstore.SandboxActionResult{}, err
	}
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		res, err := d.agents.SandboxActionResult(ctx, d.account, session, a.Seq)
		if err == nil && res.State == agentstore.SandboxActionDone {
			return res, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return agentstore.SandboxActionResult{}, fmt.Errorf("%s did not end in time", kind)
}
