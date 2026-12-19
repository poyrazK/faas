//go:build metal

// adr: 20261215080439 amendment 1 — the hosted run eval. The desktop bridge
// (serveDesktopBridge) also opens API desktop sessions and drives hosted
// computer-use runs on them: the run row is the store's, agentd acts on it
// as in production (FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS from the test's
// environment), and the bridge stands in for outboundd's model call: the
// request desktoprun.Request builds, sent to Anthropic's Messages API with
// FAAS_E2E_ANTHROPIC_API_KEY instead of through the AI gateway.
// scripts/agent-eval/desktop_eval.py --variants run,run-batch uses it.
package agentchain_test

import (
	"bytes"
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
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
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
	return sb.ID, nil
}

type desktopRunEvalRequest struct {
	SessionID string `json:"session_id"`
	Goal      string `json:"goal"`
	Model     string `json:"model"`
	MaxSteps  int    `json:"max_steps"`
	Batch     bool   `json:"batch"`
	TimeoutS  int    `json:"timeout_s"`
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
}

// driveDesktopRun creates a run on the session and answers its model turns
// until it ends.
func driveDesktopRun(ctx context.Context, d *desktopTool, req desktopRunEvalRequest) (desktopRunEvalResult, error) {
	res := desktopRunEvalResult{AgentdSteps: os.Getenv("FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS") == "1"}
	key := os.Getenv("FAAS_E2E_ANTHROPIC_API_KEY")
	if key == "" {
		return res, errors.New("set FAAS_E2E_ANTHROPIC_API_KEY for hosted runs")
	}
	if req.MaxSteps <= 0 {
		req.MaxSteps = 60
	}
	timeout := time.Duration(max(req.TimeoutS, 60)) * time.Second
	began := time.Now()
	id, _, err := d.agents.CreateSandboxDesktopRun(ctx, d.account, req.SessionID, uuid.NewString(), api.SandboxDesktopRunRequest{
		Goal: req.Goal, IntegrationID: uuid.NewString(), Model: req.Model, MaxSteps: req.MaxSteps}, nil, 100)
	if err != nil {
		return res, fmt.Errorf("create run: %w", err)
	}
	res.RunID = id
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
		c, ok, err := d.agents.ClaimSandboxDesktopRun(ctx, 5*time.Minute)
		if err != nil {
			return res, fmt.Errorf("claim run: %w", err)
		}
		if !ok {
			time.Sleep(150 * time.Millisecond)
			continue
		}
		called := time.Now()
		err = thinkDesktopRun(ctx, d.agents, key, c, req.Batch)
		res.ModelS += time.Since(called).Seconds()
		if err != nil {
			return res, err
		}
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
func thinkDesktopRun(ctx context.Context, store *agentstore.Store, key string, c agentstore.ClaimedSandboxDesktopRun, batch bool) error {
	steps, err := store.SandboxDesktopRunSteps(ctx, c.ID)
	if err != nil {
		return err
	}
	in := desktoprun.Input{Model: c.Model, Goal: c.Goal, Batch: batch}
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

// anthropicMessages posts one Messages request.
func anthropicMessages(ctx context.Context, key string, body []byte) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(api.SandboxDesktopRunCallTimeoutSec)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.anthropic.com/v1/messages", bytes.NewReader(body))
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
