package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/aidev"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// A development token always takes the uncached path. Disabling its flag,
// closing the preview or removing the binding takes effect on the next call.
type DevelopmentLedger interface {
	Lookup(context.Context, [32]byte) (aidev.Token, error)
	Reserve(context.Context, aidev.Token, string, string, int64) error
	Complete(context.Context, string, int, int64, bool) error
}

const developmentEnvironment = "X-Gregale-AI-Environment"

type developmentCall struct {
	token          aidev.Token
	id             string
	reserved, cost int64
	status         int
	cached         bool
}

func (h *Handler) developmentEnabled(t aidev.Token) bool {
	if h.Development == nil || h.AIGatewayFlags == nil {
		return false
	}
	flags := h.AIGatewayFlags.Snapshot()
	subject := platformflags.Subject{AccountID: t.AccountID, Plan: t.Plan}
	return flags.Enabled(platformflags.AIGatewayDevCredentialsAndCI, subject) && flags.Enabled(platformflags.AIGateway, subject)
}
func (p *PublicHandler) lookupDevelopment(ctx context.Context, hash [32]byte) (AIAccessToken, error) {
	h := p.Handler
	if h == nil || h.Development == nil || h.AIGatewayFlags == nil || !h.AIGatewayFlags.Snapshot().GloballyEnabled(platformflags.AIGatewayDevCredentialsAndCI) {
		return AIAccessToken{}, ErrAIAccessTokenNotFound
	}
	t, err := h.Development.Lookup(ctx, hash)
	if errors.Is(err, aidev.ErrDenied) {
		return AIAccessToken{}, ErrAIAccessTokenNotFound
	}
	if err != nil {
		return AIAccessToken{}, err
	}
	if !h.developmentEnabled(t) || !p.now().Before(t.Expires) {
		return AIAccessToken{}, ErrAIAccessTokenNotFound
	}
	return AIAccessToken{ID: t.ID, AccountID: t.AccountID, AppID: t.AppID, ExpiresAt: t.Expires, IntegrationIDs: map[string]struct{}{t.IntegrationID: {}}, development: &developmentCall{token: t}}, nil
}

func (h *Handler) allowsDevelopment(d *developmentCall, i Integration, path string) bool {
	t := d.token
	if !h.developmentEnabled(t) || i.ID != t.IntegrationID || i.AccountID != t.AccountID || i.CredentialSource != CredentialSourceCustomerSealed ||
		t.Plan != string(i.AccountPlan) ||
		(!AIGatewayEntitled(i.AccountPlan) && (i.AccountPlan != api.PlanFree || !t.Pilot)) {
		return false
	}
	switch i.AIProvider {
	case api.OutboundAIProviderOpenAI:
		return path == "/v1/chat/completions"
	case api.OutboundAIProviderAnthropic:
		return path == "/v1/messages" && !t.Pilot
	case api.OutboundAIProviderGemini:
		return strings.HasPrefix(path, "/v1beta/models/") && strings.HasSuffix(path, ":generateContent") && !t.Pilot
	}
	return false
}

// Keep paid external calls within one priced text generation. Reject tools,
// extra generations, files and side calls instead of silently weakening policy.
func developmentReservation(d *developmentCall, i Integration, plan *aiCallPlan, req *aiRequest) (int64, bool) {
	if req == nil || len(req.body) > api.AIDevelopmentMaxRequestBytes || plan == nil || plan.unmetered || !plan.endpoint.generation || plan.endpoint.batch ||
		!slices.Contains(d.token.Models, plan.facts.model) || plan.facts.outputCeiling <= 0 || plan.facts.outputCeiling > api.AIDevelopmentMaxOutputTokens ||
		(d.token.Pilot && (plan.facts.outputCeiling > api.AIDevelopmentPilotMaxOutputTokens || len(req.body) > api.AIDevelopmentPilotMaxRequestBytes || plan.facts.model != aidev.PilotModel)) {
		return 0, false
	}
	policy := i.AIContentPolicy.Normalized()
	if policy.Moderation.Action != api.OutboundAIModerationOff || policy.Response.Moderation != api.OutboundAIModerationOff {
		return 0, false
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(req.body, &body) != nil {
		return 0, false
	}
	for key, raw := range body {
		switch key {
		case "model", "messages", "system", "contents", "systemInstruction", "temperature", "top_p", "max_tokens", "max_completion_tokens", "stream", "stream_options", "stop", "stop_sequences":
		case "generationConfig":
			var config map[string]json.RawMessage
			if json.Unmarshal(raw, &config) != nil {
				return 0, false
			}
			for name := range config {
				if name != "temperature" && name != "maxOutputTokens" && name != "topP" {
					return 0, false
				}
			}
		default:
			return 0, false
		}
	}
	if body["max_tokens"] != nil && body["max_completion_tokens"] != nil {
		return 0, false
	}
	// The body limits above bound the text; the comparison text cap is smaller.
	turns, reason := textMessages(plan.path, req.body, 0)
	if reason != "" || len(turns) > 64 {
		return 0, false
	}
	// Use a byte per token and allow for framing instead of relying on the
	// ordinary mean input estimate for the credential's smaller budget.
	cost := aiCallCostMillicents(i, AIUsage{Known: true, Model: plan.facts.model, InputTokens: int64(len(req.body) + 16*len(turns) + 128), OutputTokens: int64(plan.facts.outputCeiling)})
	return max(cost, plan.reserve.cost), cost > 0
}

// developmentMaxRequestBytes is the body limit of a development credential.
func developmentMaxRequestBytes(t aidev.Token) int {
	if t.Pilot {
		return api.AIDevelopmentPilotMaxRequestBytes
	}
	return api.AIDevelopmentMaxRequestBytes
}

func (h *Handler) reserveDevelopment(w http.ResponseWriter, r *http.Request, d *developmentCall, i Integration, plan *aiCallPlan, req *aiRequest) bool {
	if req != nil && len(req.body) > developmentMaxRequestBytes(d.token) {
		writeProblem(w, http.StatusRequestEntityTooLarge, "outbound_request_too_large", "Outbound request body exceeds the gateway limit", "")
		return false
	}
	amount, valid := developmentReservation(d, i, plan, req)
	if !valid || !h.developmentEnabled(d.token) {
		writeProblem(w, 403, "outbound_ai_development_scope", "This token requires an allowed text model and explicit output limit", "")
		return false
	}
	d.id, d.reserved, d.status = uuid.NewString(), amount, 429
	err := h.Development.Reserve(r.Context(), d.token, d.id, plan.facts.model, amount)
	switch {
	case errors.Is(err, aidev.ErrBudget):
		writeProblem(w, 429, "outbound_ai_development_budget", "Development allowance exhausted", "")
	case errors.Is(err, aidev.ErrDenied):
		writeProblem(w, 403, "outbound_ai_development_scope", "Development credential is no longer active", "")
	case err != nil:
		writeProblem(w, 503, "outbound_ai_development_unavailable", "Development ledger unavailable", "")
	default:
		return true
	}
	return false
}

func (h *Handler) finishDevelopment(ctx context.Context, d *developmentCall) {
	done, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := h.Development.Complete(done, d.id, d.status, d.cost, d.cached); err != nil && h.Log != nil {
		h.Log.Warn("AI development settlement deferred to reservation", "call_id", d.id, "err", err)
	}
}
