package outbound

// Hosted computer-use runs on a sandbox desktop (ADR-20261215080439 §3):
// the worker claims a run that waits for the model, asks the caller's model
// what to do next through the account's own Anthropic integration with the
// computer toolset (or OpenAI integration with the computer tool, amendment
// 3), and stores the turn for agentd to act on, or ends the
// run with its answer. The calls go through the handler in process with the
// internal principal (ADR-1340), so the integration's budgets, guardrails
// and content policy apply; they settle under the "sandbox_desktop_run"
// caller.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/sandboxextract"
)

// AIUsageCallerSandboxDesktopRun aggregates desktop runs' model calls
// (ADR-20261215080439 §3).
const AIUsageCallerSandboxDesktopRun = "sandbox_desktop_run"

// SandboxDesktopRunJob is one claimed run and its steps so far.
type SandboxDesktopRunJob struct {
	ID            string
	SessionID     string
	AccountID     string
	Goal          string
	IntegrationID string
	Model         string
	Schema        json.RawMessage
	MaxSteps      int
	Typed         []desktoprun.TypedCredential
	Steps         []desktoprun.Step
	// View and Confirm are a browser run's (ADR-20261223230500 §1).
	View    string
	Confirm string
	// StartURL is a one-call browser run's first page (§6).
	StartURL string
	// FilesMode is where a one-call desktop run leaves files
	// (ADR-20261215080439 amendment 8), empty when it keeps none.
	FilesMode string
	// InputFiles are the files its desktop started with (amendment 9).
	InputFiles []string
	// Replay is the steps of a recipe the run repeats (ADR-20261226090000);
	// ReplayStop is where the repeat ended, nil while it goes on. SkipAnswer
	// ends the run after the last step without a model call.
	Replay     []desktoprun.RecipeStep
	ReplayStop *desktoprun.ReplayStop
	SkipAnswer bool
	// Claim is the store's own token for the claim; the worker hands it
	// back unchanged.
	Claim any
}

// SandboxDesktopRunTurn is a model turn the worker stores.
type SandboxDesktopRunTurn struct {
	Content     json.RawMessage
	Note        string
	AIRequestID string
	Usage       api.SandboxDesktopRunUsage
}

// SandboxDesktopRunOutcome ends a run: an answer (text or data) or an error.
type SandboxDesktopRunOutcome struct {
	Answer *string
	Data   json.RawMessage
	// GoalReached is what the model said (amendment 12), nil when it did not;
	// GoalProblem is why it did not reach the goal.
	GoalReached *bool
	GoalProblem string
	ErrorCode   string
	ErrorDetail string
	Usage       api.SandboxDesktopRunUsage
}

// SandboxDesktopRunStore hands runs to the worker and keeps their turns.
type SandboxDesktopRunStore interface {
	ClaimSandboxDesktopRun(ctx context.Context) (SandboxDesktopRunJob, bool, error)
	RecordSandboxDesktopRunTurn(ctx context.Context, job SandboxDesktopRunJob, turn SandboxDesktopRunTurn) (bool, error)
	FinishSandboxDesktopRun(ctx context.Context, job SandboxDesktopRunJob, outcome SandboxDesktopRunOutcome) (bool, error)
	// StopSandboxDesktopRunReplay records where a run's repeat ended; false
	// when the claim is gone.
	StopSandboxDesktopRunReplay(ctx context.Context, job SandboxDesktopRunJob, stop desktoprun.ReplayStop) (bool, error)
	// SweepSandboxDesktopRuns fails the runs of ended sessions and clears
	// ended runs' screenshots.
	SweepSandboxDesktopRuns(ctx context.Context) error
}

// SandboxDesktopRunWorker runs claimed runs' model calls through Handler.
type SandboxDesktopRunWorker struct {
	Store   SandboxDesktopRunStore
	Handler *Handler
	// Wake, when set, signals a run that waits for the model; the worker
	// polls every Interval regardless.
	Wake     <-chan struct{}
	Interval time.Duration
	// Workers is how many model calls run at a time;
	// api.SandboxExtractWorkersPerNode when zero.
	Workers int
	Log     *slog.Logger
}

// Run processes runs with Workers loops, and sweeps once a minute, until
// ctx ends.
func (w *SandboxDesktopRunWorker) Run(ctx context.Context) {
	workers := w.Workers
	if workers <= 0 {
		workers = api.SandboxExtractWorkersPerNode
	}
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() { w.loop(ctx) })
	}
	wg.Go(func() { w.sweep(ctx) })
	wg.Wait()
}

func (w *SandboxDesktopRunWorker) loop(ctx context.Context) {
	interval := w.Interval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	for {
		processed, err := w.ProcessOne(ctx)
		if err != nil && ctx.Err() == nil && w.Log != nil {
			w.Log.Warn("outboundd: sandbox desktop run", "err", err)
		}
		if processed && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-w.Wake:
		case <-time.After(interval):
		}
	}
}

func (w *SandboxDesktopRunWorker) sweep(ctx context.Context) {
	for {
		if err := w.Store.SweepSandboxDesktopRuns(ctx); err != nil && ctx.Err() == nil && w.Log != nil {
			w.Log.Warn("outboundd: sweep sandbox desktop runs", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// ProcessOne runs at most one model call and reports whether it claimed a
// run.
func (w *SandboxDesktopRunWorker) ProcessOne(ctx context.Context) (bool, error) {
	job, ok, err := w.Store.ClaimSandboxDesktopRun(ctx)
	if err != nil || !ok {
		return false, err
	}
	keep := context.WithoutCancel(ctx)
	turn, outcome, err := w.replay(keep, &job)
	if err != nil {
		return true, err
	}
	if turn == nil && outcome == nil {
		turn, outcome = w.think(ctx, job)
	}
	if outcome != nil {
		if _, err := w.Store.FinishSandboxDesktopRun(keep, job, *outcome); err != nil {
			return true, fmt.Errorf("finish sandbox desktop run %s: %w", job.ID, err)
		}
		return true, nil
	}
	if _, err := w.Store.RecordSandboxDesktopRunTurn(keep, job, *turn); err != nil {
		return true, fmt.Errorf("record sandbox desktop run %s's turn: %w", job.ID, err)
	}
	return true, nil
}

// replay is a recipe's next turn, or the run's end when it asked for no
// answer (ADR-20261226090000 §3). Both are nil when the model goes on: the
// run repeats nothing, or its repeat ended here or before.
func (w *SandboxDesktopRunWorker) replay(ctx context.Context, job *SandboxDesktopRunJob) (*SandboxDesktopRunTurn, *SandboxDesktopRunOutcome, error) {
	if len(job.Replay) == 0 {
		return nil, nil, nil
	}
	if job.ReplayStop == nil {
		if len(job.Steps) >= job.MaxSteps {
			return nil, nil, nil // think answers the step limit.
		}
		use, stop := desktoprun.NextReplay(job.Replay, job.Steps)
		if use != nil {
			integration, p := w.integration(ctx, *job)
			if p != nil {
				return nil, p, nil
			}
			content, err := desktoprun.TurnContent(integration.AIProvider, *use)
			if err != nil {
				return nil, nil, fmt.Errorf("write a recipe's turn: %w", err)
			}
			return &SandboxDesktopRunTurn{Content: content, Note: "Repeated from the recipe."}, nil, nil
		}
		ok, err := w.Store.StopSandboxDesktopRunReplay(ctx, *job, *stop)
		if err != nil {
			return nil, nil, fmt.Errorf("end run %s's repeat: %w", job.ID, err)
		}
		if !ok {
			return nil, nil, fmt.Errorf("run %s changed while its repeat ended", job.ID)
		}
		job.ReplayStop = stop
	}
	if job.ReplayStop.Done && job.SkipAnswer {
		answer := api.SandboxBrowserRecipeSkippedAnswer
		return nil, &SandboxDesktopRunOutcome{Answer: &answer}, nil
	}
	return nil, nil, nil
}

func runFailure(code, detail string, usage api.SandboxDesktopRunUsage) *SandboxDesktopRunOutcome {
	return &SandboxDesktopRunOutcome{ErrorCode: code, ErrorDetail: sandboxextract.Cut(detail, api.SandboxBrowserExtractErrorDetailMaxBytes),
		Usage: usage}
}

// think asks the model for the run's next turn: tool calls to act on, or
// the run's end. A schema answer that does not match is sent back once.
func (w *SandboxDesktopRunWorker) think(ctx context.Context, job SandboxDesktopRunJob) (*SandboxDesktopRunTurn, *SandboxDesktopRunOutcome) {
	var usage api.SandboxDesktopRunUsage
	if len(job.Steps) >= job.MaxSteps {
		return nil, runFailure(api.CodeSandboxDesktopRunStepLimit,
			fmt.Sprintf("the run took its %d steps without finishing; start a new run with a higher max_steps or a narrower goal", job.MaxSteps), usage)
	}
	integration, p := w.integration(ctx, job)
	if p != nil {
		return nil, p
	}
	principal := internalPrincipal{accountID: job.AccountID, caller: AIUsageCallerSandboxDesktopRun}
	var schema *sandboxextract.Schema
	if len(job.Schema) > 0 {
		var err error
		if schema, err = sandboxextract.CompileSchema(job.Schema); err != nil {
			return nil, runFailure(api.CodeSandboxDesktopRunFailed, "schema "+err.Error(), usage)
		}
	}
	in := desktoprun.Input{Model: job.Model, Goal: job.Goal, Schema: job.Schema, Typed: job.Typed, Steps: job.Steps,
		View: job.View, Confirm: job.Confirm, StartURL: job.StartURL, FilesMode: job.FilesMode, InputFiles: job.InputFiles, Replay: job.ReplayStop}
	build, parse, path := desktoprun.Request, desktoprun.ParseResponse, "/v1/messages"
	if integration.AIProvider == api.OutboundAIProviderOpenAI {
		// Amendment 3: OpenAI's computer tool through the Responses API.
		build, parse, path = desktoprun.OpenAIRequest, desktoprun.ParseOpenAIResponse, "/v1/responses"
	}
	var requestID string
	var goal desktoprun.GoalVerdict
	for attempt := range 2 {
		body, err := build(in)
		if err != nil {
			return nil, runFailure(api.CodeSandboxDesktopRunFailed, "the model request could not be built", usage)
		}
		call := w.Handler.internalCall(ctx, principal, integration.ID, replayAttempt{path: path, body: body, model: job.Model},
			time.Duration(api.SandboxDesktopRunCallTimeoutSec)*time.Second)
		usage.Calls++
		if call.callID != "" {
			requestID = call.callID
		}
		if failed := runCallFailure(call, usage); failed != nil {
			return nil, failed
		}
		turn, err := parse(call.body)
		if err != nil {
			return nil, runFailure(api.CodeSandboxDesktopRunFailed, err.Error(), usage)
		}
		usage.InputTokens += turn.Usage.InputTokens
		usage.OutputTokens += turn.Usage.OutputTokens
		usage.CacheReadTokens += turn.Usage.CacheReadTokens
		switch {
		case turn.StopReason == "refusal":
			detail := "the model declined to continue"
			if turn.RefusalCategory != "" {
				detail += " (" + turn.RefusalCategory + ")"
			}
			return nil, runFailure(api.CodeSandboxDesktopRunRefused, detail, usage)
		case len(turn.ToolUses) > 0:
			return &SandboxDesktopRunTurn{Content: turn.Content, Note: turn.Note, AIRequestID: requestID, Usage: usage}, nil
		case turn.StopReason == "max_tokens":
			return nil, runFailure(api.CodeSandboxDesktopRunFailed, "the model's answer was cut off at its output limit", usage)
		}
		text, said := desktoprun.SplitGoal(turn.Text)
		if said.Reached != nil {
			goal = said // A second answer without the line keeps the first's.
		}
		if schema == nil {
			answer := sandboxextract.Cut(text, api.SandboxDesktopRunAnswerMaxBytes)
			if answer == "" {
				answer = goal.Answer()
			}
			if strings.TrimSpace(answer) == "" {
				return nil, runFailure(api.CodeSandboxDesktopRunFailed, "the model ended the run without an answer", usage)
			}
			return nil, &SandboxDesktopRunOutcome{Answer: &answer, GoalReached: goal.Reached, GoalProblem: goal.Problem, Usage: usage}
		}
		data, problem := sandboxextract.Check(text, schema)
		if problem == "" {
			return nil, &SandboxDesktopRunOutcome{Data: data, GoalReached: goal.Reached, GoalProblem: goal.Problem, Usage: usage}
		}
		if attempt == 0 {
			in.Retry = &desktoprun.Retry{Content: turn.Content, Problem: problem}
			continue
		}
		failed := runFailure(api.CodeSandboxDesktopRunInvalidOutput, "the model's answer does not match the schema ("+
			sandboxextract.Cut(problem, 500)+"); its answer: "+sandboxextract.Cut(turn.Text, api.SandboxBrowserExtractInvalidAnswerMaxBytes), usage)
		failed.GoalReached, failed.GoalProblem = goal.Reached, goal.Problem
		return nil, failed
	}
	return nil, runFailure(api.CodeSandboxDesktopRunFailed, "the model did not answer", usage)
}

// integration is the run's integration when it is one of the account's
// own Anthropic (§3) or OpenAI (amendment 3) integrations, or the run's
// failure.
func (w *SandboxDesktopRunWorker) integration(ctx context.Context, job SandboxDesktopRunJob) (Integration, *SandboxDesktopRunOutcome) {
	var usage api.SandboxDesktopRunUsage
	integration, err := w.Handler.Resolver.Integration(ctx, job.IntegrationID)
	principal := internalPrincipal{accountID: job.AccountID, caller: AIUsageCallerSandboxDesktopRun}
	switch {
	case err != nil && !errors.Is(err, ErrIntegrationNotFound):
		return Integration{}, runFailure(api.CodeSandboxDesktopRunFailed, "the AI integration could not be read", usage)
	case err != nil || !internalAllowed(integration, principal):
		return Integration{}, runFailure(api.CodeSandboxDesktopRunIntegration,
			"the AI integration "+job.IntegrationID+" is not one of this account's AI gateway integrations", usage)
	case !desktoprun.Provider(integration.AIProvider):
		return Integration{}, runFailure(api.CodeSandboxDesktopRunIntegration,
			"the AI integration "+job.IntegrationID+" is a "+integration.AIProvider+" integration; runs use Anthropic's or OpenAI's models", usage)
	}
	return integration, nil
}

// runCallFailure is a failed call's outcome: the gateway's own
// outbound_ai_* refusal code, or sandbox_desktop_run_failed with the
// status. It is nil for a call that succeeded.
func runCallFailure(call internalCallResult, usage api.SandboxDesktopRunUsage) *SandboxDesktopRunOutcome {
	switch {
	case call.succeeded():
		return nil
	case call.aborted || call.status == 0:
		return runFailure(api.CodeSandboxDesktopRunFailed, "the model's response broke off", usage)
	}
	code := problemCode(call.body, call.contentType)
	if strings.HasPrefix(code, "outbound_") && sandboxExtractCode.MatchString(code) {
		var problem struct {
			Detail string `json:"detail"`
			Title  string `json:"title"`
		}
		_ = json.Unmarshal(call.body, &problem)
		detail := problem.Detail
		if detail == "" {
			detail = problem.Title
		}
		return runFailure(code, detail, usage)
	}
	detail := fmt.Sprintf("the model's provider answered %d %s", call.status, http.StatusText(call.status))
	var providerErr struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(call.body, &providerErr) == nil && providerErr.Error.Message != "" {
		detail += ": " + sandboxextract.Cut(providerErr.Error.Message, 1000)
	}
	return runFailure(api.CodeSandboxDesktopRunFailed, detail, usage)
}
