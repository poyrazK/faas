package outbound

import (
	"context"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// Refused model calls (ADR-20261222121500 amendment 11): a call that the
// gateway refuses never reaches a provider, so it has no model_call event.
// Without one of its own, a run that waits out a daily limit looks slow and
// says nothing of why.

// outboundRejectionHeader carries the stable reason of a refusal.
const outboundRejectionHeader = "X-Gregale-Outbound-Rejection"

// refusedModelCallEvent is a model_call_refused event's metadata.
type refusedModelCallEvent struct {
	Provider string `json:"provider"`
	Model    string `json:"model,omitempty"`
	Reason   string `json:"reason"`
	// Step and StepMillis are those of a model_call event.
	Step       int32 `json:"step,omitempty"`
	StepMillis int64 `json:"step_ms,omitempty"`
}

type heldRunRefusalKey struct{}

// heldRunRefusal keeps the refusal of one target of a route until it is known
// whether the run gets it or the route's next target answers.
type heldRunRefusal struct{ event *refusedModelCallEvent }

// runModelCall is what a refusal's event says of an agent run's model call. It
// stands in for the call's response writer, so that writeProblem can tell it
// the code of a refusal that sets no rejection header. answered is set once the
// provider answered: the headers are then the provider's.
type runModelCall struct {
	http.ResponseWriter
	run      AgentRunIdentity
	provider string
	model    string
	code     string
	answered bool
}

// Unwrap lets http.ResponseController reach the writer's deadlines and flush.
func (c *runModelCall) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// refusedWith keeps the code of a problem that the gateway answers with. A 502
// is no refusal: the gateway let the call through and the provider failed.
func (c *runModelCall) refusedWith(status int, code string) {
	if status != http.StatusBadGateway {
		c.code = code
	}
}

// runCallsModel reports whether a run's request asks a model for work. Listing
// models and counting tokens do not, and refusing them holds no run up.
func runCallsModel(r *http.Request, integration Integration, path string) bool {
	return r.Method == http.MethodPost && classifyAIEndpoint(integration.AIProvider, path).metered()
}

// noteRefusal records that the gateway refused the call, by the reason its
// response carries or else by its problem's code.
func (h *Handler) noteRefusal(ctx context.Context, call *runModelCall) {
	reason := call.Header().Get(outboundRejectionHeader)
	if reason == "" {
		reason = call.code
	}
	if call.answered || reason == "" {
		return
	}
	model := strings.ReplaceAll(strings.ToValidUTF8(call.model, ""), "\x00", "")
	event := &refusedModelCallEvent{Provider: call.provider, Model: safetext.Truncate(plainJSON(model), runEventModelMax), Reason: reason}
	event.Step, event.StepMillis = agentRunStepOf(ctx)
	if held, ok := ctx.Value(heldRunRefusalKey{}).(*heldRunRefusal); ok {
		held.event = event
		return
	}
	appendRunEvent(ctx, h.AgentRunSpend, call.run, api.AgentRunEventModelCallRefused, *event, RunEventContent{})
}

// holdRunRefusal returns the request of one target of a route, and the func
// that records its refusal unless the route goes on to another target.
func (h *Handler) holdRunRefusal(attempt *http.Request) (*http.Request, func(fellBack bool)) {
	run, ok := relayAgentRunFromContext(attempt.Context())
	if !ok {
		return attempt, func(bool) {}
	}
	held := &heldRunRefusal{}
	ctx := attempt.Context()
	return attempt.WithContext(context.WithValue(ctx, heldRunRefusalKey{}, held)), func(fellBack bool) {
		if held.event != nil && !fellBack {
			appendRunEvent(ctx, h.AgentRunSpend, run, api.AgentRunEventModelCallRefused, *held.event, RunEventContent{})
		}
	}
}
