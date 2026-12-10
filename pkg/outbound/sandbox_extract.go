package outbound

// Sandbox browser extraction (ADR-20261210083758 §3): agentd hands a read
// page to this daemon through a sandbox_extractions row; the worker claims
// it, asks the caller's model for JSON matching the caller's schema through
// the account's own AI integration, checks the answer, and writes it back.
// The calls go through the handler in process with the internal principal
// (ADR-1340), so the integration's budgets, guardrails and content policy
// apply; they settle under the "sandbox_extract" caller and are never
// captured, since the page is the customer's data.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxextract"
)

// SandboxExtractJob is one claimed extraction.
type SandboxExtractJob struct {
	ActionID      string
	AccountID     string
	IntegrationID string
	Model         string
	Schema        json.RawMessage
	Instruction   string
	Page          api.SandboxBrowserExtractPage
	CreatedAt     time.Time
}

// SandboxExtractResult is an extraction's answer: data, or a code and why.
type SandboxExtractResult struct {
	Data        json.RawMessage
	ErrorCode   string
	ErrorDetail string
	AIRequestID string
	Usage       api.SandboxBrowserExtractUsage
}

// SandboxExtractStore hands extractions to the worker and keeps their
// answers.
type SandboxExtractStore interface {
	ClaimSandboxExtraction(ctx context.Context) (SandboxExtractJob, bool, error)
	CompleteSandboxExtraction(ctx context.Context, actionID string, result SandboxExtractResult) error
}

// SandboxExtractWorker runs claimed extractions through Handler.
type SandboxExtractWorker struct {
	Store   SandboxExtractStore
	Handler *Handler
	// Wake, when set, signals a new extraction; the worker polls every
	// Interval regardless.
	Wake     <-chan struct{}
	Interval time.Duration
	// Workers is how many extractions run at a time, so one slow provider
	// does not hold every account's queue; api.SandboxExtractWorkersPerNode
	// when zero.
	Workers int
	Log     *slog.Logger
	Now     func() time.Time
}

// sandboxExtractCode is a code sandbox_extractions.error_code keeps.
var sandboxExtractCode = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

// Run processes extractions with Workers loops until ctx ends; each claims
// its own row (FOR UPDATE SKIP LOCKED).
func (w *SandboxExtractWorker) Run(ctx context.Context) {
	workers := w.Workers
	if workers <= 0 {
		workers = api.SandboxExtractWorkersPerNode
	}
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() { w.loop(ctx) })
	}
	wg.Wait()
}

// loop claims and runs extractions one at a time until ctx ends.
func (w *SandboxExtractWorker) loop(ctx context.Context) {
	interval := w.Interval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	for {
		processed, err := w.ProcessOne(ctx)
		if err != nil && ctx.Err() == nil && w.Log != nil {
			w.Log.Warn("outboundd: sandbox extraction", "err", err)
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

func (w *SandboxExtractWorker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// ProcessOne runs at most one extraction and reports whether it claimed
// one.
func (w *SandboxExtractWorker) ProcessOne(ctx context.Context) (bool, error) {
	job, ok, err := w.Store.ClaimSandboxExtraction(ctx)
	if err != nil || !ok {
		return false, err
	}
	result := w.extract(ctx, job)
	err = w.Store.CompleteSandboxExtraction(context.WithoutCancel(ctx), job.ActionID, result)
	if err != nil && result.ErrorCode == "" {
		// The answer could not be kept: the action still ends now, with why,
		// rather than at its timeout as if the model never answered.
		failed := sandboxExtractFailure(api.CodeSandboxExtractFailed, "the model's answer could not be kept", result.Usage)
		failed.AIRequestID = result.AIRequestID
		if retryErr := w.Store.CompleteSandboxExtraction(context.WithoutCancel(ctx), job.ActionID, failed); retryErr == nil {
			return true, fmt.Errorf("keep sandbox extraction %s's answer: %w", job.ActionID, err)
		}
	}
	if err != nil {
		return true, fmt.Errorf("complete sandbox extraction %s: %w", job.ActionID, err)
	}
	return true, nil
}

func sandboxExtractFailure(code, detail string, usage api.SandboxBrowserExtractUsage) SandboxExtractResult {
	return SandboxExtractResult{ErrorCode: code, ErrorDetail: sandboxextract.Cut(detail, api.SandboxBrowserExtractErrorDetailMaxBytes), Usage: usage}
}

// extract asks the model, once more when its first answer does not match
// the schema, within the extraction's time.
func (w *SandboxExtractWorker) extract(ctx context.Context, job SandboxExtractJob) SandboxExtractResult {
	var usage api.SandboxBrowserExtractUsage
	integration, err := w.Handler.Resolver.Integration(ctx, job.IntegrationID)
	principal := internalPrincipal{accountID: job.AccountID, caller: AIUsageCallerSandboxExtract}
	if err != nil && !errors.Is(err, ErrIntegrationNotFound) {
		return sandboxExtractFailure(api.CodeSandboxExtractFailed, "the AI integration could not be read; retry the extract", usage)
	}
	if err != nil || !internalAllowed(integration, principal) {
		return sandboxExtractFailure(api.CodeSandboxExtractIntegration,
			"the AI integration "+job.IntegrationID+" is not one of this account's AI gateway integrations", usage)
	}
	schema, err := sandboxextract.CompileSchema(job.Schema)
	if err != nil {
		return sandboxExtractFailure(api.CodeSandboxExtractFailed, "extract.schema "+err.Error(), usage)
	}
	deadline := job.CreatedAt.Add(time.Duration(api.SandboxBrowserExtractTimeoutSec) * time.Second)
	messages := sandboxextract.Messages(job.Instruction, job.Page)
	var requestID string
	for attempt := range 2 {
		left := deadline.Sub(w.now())
		if left <= time.Second {
			return sandboxExtractFailure(api.CodeSandboxExtractTimeout, "the model did not answer within the extraction's time", usage)
		}
		body, err := sandboxextract.Request(job.Model, job.Schema, messages)
		if err != nil {
			return sandboxExtractFailure(api.CodeSandboxExtractFailed, "the model request could not be built", usage)
		}
		translation, err := translateRouteRequest(integration, "/v1/chat/completions", "", body, job.Model)
		if err != nil {
			return sandboxExtractFailure(api.CodeSandboxExtractFailed,
				"the integration's provider cannot answer this request: "+err.Error(), usage)
		}
		call := w.Handler.internalCall(ctx, principal, integration.ID, replayAttempt{path: translation.path,
			rawQuery: translation.rawQuery, body: translation.body, translator: translation.translator, model: job.Model}, left)
		usage.Calls++
		if call.outcome.settled {
			usage.InputTokens += call.outcome.usage.InputTokens
			usage.OutputTokens += call.outcome.usage.OutputTokens
		}
		if call.callID != "" {
			requestID = call.callID
		}
		if failed, ok := sandboxExtractCallFailure(call, usage); ok {
			failed.AIRequestID = requestID
			return failed
		}
		answer, err := sandboxextract.ParseResponse(call.body)
		if err != nil {
			return SandboxExtractResult{ErrorCode: api.CodeSandboxExtractFailed, ErrorDetail: sandboxextract.Cut(err.Error(), api.SandboxBrowserExtractErrorDetailMaxBytes),
				AIRequestID: requestID, Usage: usage}
		}
		data, problem := sandboxextract.Check(answer.Text, schema)
		if problem == "" {
			return SandboxExtractResult{Data: data, AIRequestID: requestID, Usage: usage}
		}
		if attempt == 0 {
			messages = sandboxextract.Retry(messages, answer.Text, problem)
			continue
		}
		// The detail quotes the answer, cut to 4 KiB (§3).
		return SandboxExtractResult{ErrorCode: api.CodeSandboxExtractInvalidOutput, AIRequestID: requestID, Usage: usage,
			ErrorDetail: "the model's answer does not match the schema (" + sandboxextract.Cut(problem, 500) + "); its answer: " +
				sandboxextract.Cut(answer.Text, api.SandboxBrowserExtractInvalidAnswerMaxBytes)}
	}
	return sandboxExtractFailure(api.CodeSandboxExtractFailed, "the model did not answer", usage)
}

// sandboxExtractCallFailure is a failed call's result: the gateway's own
// outbound_ai_* refusal code, or sandbox_extract_failed with the status.
func sandboxExtractCallFailure(call internalCallResult, usage api.SandboxBrowserExtractUsage) (SandboxExtractResult, bool) {
	switch {
	case call.succeeded():
		return SandboxExtractResult{}, false
	case call.aborted || call.status == 0:
		return sandboxExtractFailure(api.CodeSandboxExtractFailed, "the model's response broke off", usage), true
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
		return sandboxExtractFailure(code, detail, usage), true
	}
	return sandboxExtractFailure(api.CodeSandboxExtractFailed,
		fmt.Sprintf("the model's provider answered %d %s", call.status, http.StatusText(call.status)), usage), true
}
