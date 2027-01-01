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
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// AgentRunModelErrors keeps why a run's latest model call failed. The spend
// ledger may implement it; the next admitted call clears it.
type AgentRunModelErrors interface {
	NoteAgentRunModelError(ctx context.Context, run AgentRunIdentity, outcome, message string) error
}

const (
	agentRunModelErrorTimeout = 2 * time.Second
	// agentRunErrorBodyMax bounds what is read of a provider's error.
	agentRunErrorBodyMax = 8 << 10
)

// agentRunCallWriter watches the answer to an agent run's call.
type agentRunCallWriter struct {
	http.ResponseWriter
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

func (w *agentRunCallWriter) WriteHeader(status int) {
	if w.status == 0 && status >= http.StatusOK {
		w.status = status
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
	return &agentRunCallWriter{ResponseWriter: w}
}

// recordAgentRunCall keeps how a watched call failed.
func (h *Handler) recordAgentRunCall(ctx context.Context, call *agentRunCallWriter) {
	run, _ := relayAgentRunFromContext(ctx)
	ledger, kept := h.AgentRunSpend.(AgentRunModelErrors)
	outcome, message := call.failure()
	if outcome == "" || !kept {
		return
	}
	// The run may have given up on the call already.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentRunModelErrorTimeout)
	defer cancel()
	if err := ledger.NoteAgentRunModelError(ctx, run, outcome, message); err != nil && h.Log != nil {
		h.Log.Warn("outbound: a run's failed model call was not recorded", "run_id", run.RunID, "err", err)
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
// would meet any model call.
var everyCallRefused = map[string]bool{
	"outbound_account_suspended":      true,
	"outbound_ai_gateway_disabled":    true,
	"outbound_ai_gateway_unavailable": true,
	"outbound_integration_disabled":   true,
	codeSuppliedUnavailable:           true,
}

// failure says what a run that fails after this call ends with, and why. Both
// are empty when the call was answered, or is explained elsewhere.
func (w *agentRunCallWriter) failure() (outcome, message string) {
	if w.status < http.StatusBadRequest {
		return "", ""
	}
	if p := w.problem; p != nil && p.status == w.status {
		if explainedRefusals[p.code] || (!w.model && !everyCallRefused[p.code]) {
			return "", ""
		}
		return w.outcome(w.Header().Get(ShouldRetryHeader) == "false"), fmt.Sprintf("the AI gateway refused the run's last model call: %s (%s).", p.title, p.code)
	}
	if !w.model {
		return "", ""
	}
	message = fmt.Sprintf("the model provider answered the run's last model call with HTTP %d", w.status)
	if kind := providerErrorKind(w.body.Bytes()); kind != "" {
		message += " (" + kind + ")"
	}
	return w.outcome(false), message + "."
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

// providerErrorKind is the name a provider gives its error. Its message is left
// out, since it may repeat what the run sent.
func providerErrorKind(body []byte) string {
	var answer struct {
		Error struct {
			Type   any `json:"type"`
			Code   any `json:"code"`
			Status any `json:"status"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &answer) != nil {
		return ""
	}
	// OpenAI's code and Gemini's status say more than their type.
	for _, name := range []any{answer.Error.Code, answer.Error.Status, answer.Error.Type} {
		if s, ok := name.(string); ok && providerErrorName.MatchString(s) {
			return s
		}
	}
	return ""
}
