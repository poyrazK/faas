package outbound

// adr: 20261224190100 amendment 1 — why a run's latest model call failed. A
// harness exits with an error then, and only its output would say why.
import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// AgentRunModelErrors keeps why a run's latest model call failed. The spend
// ledger may implement it; the next admitted call clears it.
type AgentRunModelErrors interface {
	// NoteAgentRunModelError keeps the failure of a call that took took. It
	// changes nothing when the run no longer runs under the identity's lease,
	// or its cap or mission refused another call after this one began.
	NoteAgentRunModelError(ctx context.Context, run AgentRunIdentity, took time.Duration, outcome, message string) error
	// ForgetAgentRunModelError drops the failure of a call that ended before
	// one that was answered.
	ForgetAgentRunModelError(ctx context.Context, run AgentRunIdentity) error
}

const (
	agentRunModelErrorTimeout = 2 * time.Second
	// agentRunErrorBodyMax bounds what is read of a provider's error.
	agentRunErrorBodyMax = 8 << 10
)

// agentRunCallWriter watches the answer to an agent run's call.
type agentRunCallWriter struct {
	http.ResponseWriter
	began time.Time
	// gone reports that the run gave up on the call. left is its answer when
	// the status was written: what failed then failed because of that.
	gone func() bool
	left bool
	// model is set once the call is known to ask a model for something.
	model  bool
	status int
	// problem is the gateway's own refusal. Without one, body is the start of
	// what the provider answered with an error status.
	problem *gatewayProblem
	body    bytes.Buffer
}

type gatewayProblem struct {
	status      int
	code, title string
}

func (w *agentRunCallWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Flush is for the writers above this one that stream through http.Flusher.
func (w *agentRunCallWriter) Flush() { _ = http.NewResponseController(w.ResponseWriter).Flush() }

func (w *agentRunCallWriter) WriteHeader(status int) {
	if w.status == 0 && status >= http.StatusOK {
		w.status, w.left = status, w.gone()
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *agentRunCallWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if room := agentRunErrorBodyMax - w.body.Len(); w.status >= http.StatusBadRequest && w.problem == nil && room > 0 {
		w.body.Write(p[:min(len(p), room)])
	}
	return w.ResponseWriter.Write(p)
}

// agentRunCallOf finds the run's writer under the ones that wrap it; nil when
// no agent run made the call.
func agentRunCallOf(w http.ResponseWriter) *agentRunCallWriter {
	for w != nil {
		if call, ok := w.(*agentRunCallWriter); ok {
			return call
		}
		inner, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		w = inner.Unwrap()
	}
	return nil
}

// nextTarget forgets what an AI route's target before this one answered.
func (w *agentRunCallWriter) nextTarget() {
	if w != nil {
		w.model, w.problem = false, nil
	}
}

// asks marks a call that asks a model for something that costs money: a
// generation, a batch or a realtime session. It is told before the checks that
// can refuse the call.
func (w *agentRunCallWriter) asks(r *http.Request, integration Integration, path string) {
	if w != nil {
		w.model = isWebSocketUpgrade(r) || r.Method == http.MethodPost && classifyAIEndpoint(integration.AIProvider, path).metered()
	}
}

// noteRunProblem tells the run's writer that the gateway refuses the call.
func noteRunProblem(w http.ResponseWriter, status int, code, title string) {
	if call := agentRunCallOf(w); call != nil {
		call.problem = &gatewayProblem{status: status, code: code, title: title}
	}
}

// watchAgentRunCall returns the writer to answer an agent run's call with; nil
// when no agent run made the call, or the outermost writer watches it already.
func (h *Handler) watchAgentRunCall(w http.ResponseWriter, r *http.Request) *agentRunCallWriter {
	_, ok := relayAgentRunFromContext(r.Context())
	if _, kept := h.AgentRunSpend.(AgentRunModelErrors); !ok || !kept || agentRunCallOf(w) != nil {
		return nil
	}
	return &agentRunCallWriter{ResponseWriter: w, began: time.Now(), gone: func() bool { return r.Context().Err() != nil }}
}

// recordAgentRunCall keeps how a watched call failed, or that it did not.
func (h *Handler) recordAgentRunCall(ctx context.Context, call *agentRunCallWriter) {
	run, _ := relayAgentRunFromContext(ctx)
	ledger, kept := h.AgentRunSpend.(AgentRunModelErrors)
	outcome, message := call.failure()
	answered := call.model && call.status >= http.StatusOK && call.status < http.StatusBadRequest && !call.gone()
	if !kept || outcome == "" && !answered {
		return
	}
	// The run may have given up on the call already.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentRunModelErrorTimeout)
	defer cancel()
	var err error
	if answered {
		err = ledger.ForgetAgentRunModelError(ctx, run)
	} else {
		err = ledger.NoteAgentRunModelError(ctx, run, time.Since(call.began), outcome, message)
	}
	if err != nil && h.Log != nil {
		h.Log.Warn("outbound: how a run's model call ended was not recorded", "run_id", run.RunID, "err", err)
	}
}

// explainedRefusals have an explanation of their own: the run's spend cap, its
// mission and its loop limit.
var explainedRefusals = map[string]bool{
	"outbound_agent_run_budget_exhausted": true,
	"outbound_agent_run_budget_held":      true,
	"outbound_agent_run_loop":             true,
	api.CodeAgentMissionBudgetReached:     true,
	api.CodeAgentMissionClosed:            true,
}

// everyCallRefused are the refusals that come before the call is read, and
// would meet any model call, now and in the next run. Some are a 503.
var everyCallRefused = map[string]bool{
	"outbound_account_suspended":      true,
	"outbound_ai_gateway_disabled":    true,
	"outbound_ai_gateway_unavailable": true,
	"outbound_integration_disabled":   true,
	codeSuppliedUnavailable:           true,
}

// failure says what a run that fails after this call ends with, and why. Both
// are empty when the call was answered, is explained elsewhere, or failed
// because the run ended first.
func (w *agentRunCallWriter) failure() (outcome, message string) {
	if w.status < http.StatusBadRequest || w.left {
		return "", ""
	}
	if p := w.problem; p != nil && p.status == w.status {
		if explainedRefusals[p.code] || (!w.model && !everyCallRefused[p.code]) {
			return "", ""
		}
		lasts := everyCallRefused[p.code] || w.Header().Get(ShouldRetryHeader) == "false" && !ownTraceLimit(w.Header().Get("X-Gregale-Outbound-Rejection"))
		return w.outcome(lasts), fmt.Sprintf("the AI gateway refused the run's last model call: %s (%s).", p.title, p.code)
	}
	if !w.model {
		return "", ""
	}
	kind, unpaid := providerError(w.body.Bytes())
	message = fmt.Sprintf("the model provider answered the run's last model call with HTTP %d", w.status)
	if kind != "" {
		message += " (" + kind + ")"
	}
	return w.outcome(unpaid), message + "."
}

// ownTraceLimit reports a limit that the run's own trace reached. SDKs should
// not retry it, but the next run has a trace of its own.
func ownTraceLimit(rejection string) bool {
	return traceRejection(rejection) && rejection != ReasonTraceUntracked
}

// outcome tells a failure that the next run would meet too from one that may
// pass, or that depends on what the agent sent.
func (w *agentRunCallWriter) outcome(lasts bool) string {
	switch w.status {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusNotFound:
		lasts = true
	}
	if lasts {
		return api.AgentOutcomeModelRefused
	}
	return api.AgentOutcomeModelCallFailed
}

var providerErrorName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)

// unpaidErrors are the names providers give an account without credit, which
// waiting does not fix. OpenAI answers it with a 429, like a rate limit.
var unpaidErrors = map[string]bool{"insufficient_quota": true, "billing_hard_limit_reached": true, "billing_not_active": true}

// providerError is the name a provider gives its error, and whether it says
// that the account has no credit. The provider's message is not kept, since it
// may repeat what the run sent.
func providerError(body []byte) (kind string, unpaid bool) {
	var answer struct {
		Error struct {
			Type    any `json:"type"`
			Code    any `json:"code"`
			Status  any `json:"status"`
			Message any `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &answer) != nil {
		return "", false
	}
	if said, ok := answer.Error.Message.(string); ok && answer.Error.Type == "invalid_request_error" {
		// Anthropic has no name of its own for it.
		unpaid = strings.HasPrefix(said, "Your credit balance is too low")
	}
	// OpenAI's code and Gemini's status say more than their type.
	for _, name := range []any{answer.Error.Code, answer.Error.Status, answer.Error.Type} {
		if s, ok := name.(string); ok && providerErrorName.MatchString(s) {
			if kind == "" {
				kind = s
			}
			unpaid = unpaid || unpaidErrors[s]
		}
	}
	return kind, unpaid
}
