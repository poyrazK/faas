// Package agentoffers serves the seller side of agents offered to platform
// tenants (ADR-20261222164500 slice 2): offers, the runs a tenant plan
// includes, and the charges of finished runs. Its routes belong to the
// internal agent-offers capability. It reaches apid only through Host
// (ADR-982).
package agentoffers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	offerTitleMax       = 120
	offerDescriptionMax = 2000
	waiverReasonMax     = 500
	requestMaxBytes     = 16 << 10
	offerMaxBytes       = requestMaxBytes + api.AgentOfferSchemaMaxBytes
	chargePageDefault   = 50
	chargePageMax       = 200
)

// Store holds offers and plan agents; *agentstore.Store implements it.
type Store interface {
	PutOffer(ctx context.Context, accountID, agentName string, spec agentstore.OfferSpec, maxOffers int) (agentstore.Offer, agentstore.Version, error)
	Offer(ctx context.Context, accountID, agentName string) (agentstore.Offer, error)
	Offers(ctx context.Context, accountID string) ([]agentstore.Offer, error)
	WithdrawOffer(ctx context.Context, accountID, agentName string) error
	PutPlanAgent(ctx context.Context, accountID, planID, agentName string, spec agentstore.PlanAgentSpec) error
	DeletePlanAgent(ctx context.Context, accountID, planID, agentName string) error
	PlanAgents(ctx context.Context, accountID, planID string) ([]agentstore.PlanAgent, error)
	PutTenantModelKey(ctx context.Context, accountID, tenantID, provider string, sealed []byte) (agentstore.ModelKey, error)
	TenantModelKeys(ctx context.Context, accountID, tenantID string) ([]agentstore.ModelKey, error)
	DeleteTenantModelKey(ctx context.Context, accountID, tenantID, provider string) error
	CreatePageLink(ctx context.Context, accountID, tenantID string, link agentstore.PageLink) (time.Time, error)
	OpenPageLink(ctx context.Context, link, session, accountID, site string, ttl time.Duration) (agentstore.PageSession, error)
	PageSession(ctx context.Context, session string) (agentstore.PageSession, error)
	EndPageSession(ctx context.Context, session string) error
	EndTenantPageSessions(ctx context.Context, accountID, tenantID string) (int64, error)
	PublicStore
	WidgetStore
	InboxStore
	RatingStore
	ScheduleStore
	FileStore
	ChatStore
	ManagedStore
	EmailStore
	CustomerStore
}

var _ Store = (*agentstore.Store)(nil)

// Host is what agent offers need from apid.
type Host interface {
	Log() *slog.Logger
	// Offers is nil on a host without an agent store.
	Offers() Store
	Charges() (state.AgentChargeStore, bool)
	// TenantsAllowed reports whether the account may use platform tenants;
	// on false it has written the problem.
	TenantsAllowed(w http.ResponseWriter, acct state.Account) bool
	// TenantByPath resolves the {id} tenant; on false it has written the
	// problem.
	TenantByPath(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool)
	// SealCredential seals a provider credential for outboundd only; on
	// false it has written the problem.
	SealCredential(w http.ResponseWriter, authorization string) ([]byte, bool)
	Audit(ctx context.Context, event, accountID string, fields map[string]any)
	// UpgradeLink is the page where the tenant moves to a bigger plan, or ""
	// when there is none.
	UpgradeLink(ctx context.Context, accountID, tenantID string) string
	// ServeRunFile writes the contents of one of a run's output files, or
	// the problem.
	ServeRunFile(w http.ResponseWriter, r *http.Request, runID, name string, files []agentstore.OutputFile)
	AccountByID(ctx context.Context, accountID string) (state.Account, error)
	// PublicOrigin is the origin customers open the hosted page on.
	PublicOrigin() string
	// PlatformHost reports whether the host is Gregale's own.
	PlatformHost(host string) bool
	ClientIP(r *http.Request) string
	// OffersOn reports whether the account may use agent offers now, for
	// work that no request started.
	OffersOn(acct state.Account) bool
	// CheckSignupPlan refuses a tenant plan strangers may not start on.
	CheckSignupPlan(ctx context.Context, acct state.Account, planID string) *api.Problem
	// SignupTenant creates the tenant of a new customer on the plan, or
	// returns the one it already created for the reference.
	SignupTenant(ctx context.Context, acct state.Account, externalRef, name, planID string) (string, error)
	// AuthOrigin is the origin of one of the account's Auth apps.
	AuthOrigin(ctx context.Context, acct state.Account, slug string) (string, error)
	// Cards saves customers' cards in the sellers' own Stripe.
	Cards() Cards
	// ChatOn reports whether the account's agents can hold conversations.
	ChatOn(acct state.Account) bool
	// RatingsOn reports whether the account's customers can rate runs.
	RatingsOn(acct state.Account) bool
	// StoreRunFiles stores an archive as a run's input drive, and
	// RemoveRunFiles deletes it.
	StoreRunFiles(ctx context.Context, accountID string, source agentstore.RunSource, archive io.Reader) error
	RemoveRunFiles(ctx context.Context, accountID, digest string) error
	// Webhooks is nil on a host without them.
	Webhooks() state.CustomerAgentWebhookStore
	// CheckWebhookURL refuses an address deliveries may not go to.
	CheckWebhookURL(ctx context.Context, rawURL string) *api.Problem
	SealWebhookSecret(secret string) ([]byte, *api.Problem)
	// Connections is nil while tenant connections are switched off.
	Connections() Connections
	// SellerPages is nil on a host without one.
	SellerPages() state.AgentSellerPageStore
	SendMail(ctx context.Context, mail Mail) error
}

// Service serves the routes.
type Service struct {
	Host Host
	// Background runs work a request does not wait for; nil starts a goroutine.
	Background func(work func())
	pages      pages
}

func (s *Service) offers(w http.ResponseWriter, acct state.Account) (Store, bool) {
	if !s.Host.TenantsAllowed(w, acct) {
		return nil, false
	}
	store := s.Host.Offers()
	if store == nil {
		api.WriteProblem(w, api.ErrCapacity("the agent API is unavailable on this control-plane host"))
		return nil, false
	}
	return store, true
}

// PutOffer handles PUT /v1/agent-offers/{agent}.
func (s *Service) PutOffer(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	var body api.AgentOfferRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, offerMaxBytes) {
		return
	}
	spec, prob := OfferSpec(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	warnings, prob := s.checkOfferConnections(r.Context(), store, acct, r.PathValue("agent"), body.Connections, nil)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	offer, version, err := store.PutOffer(r.Context(), acct.ID, r.PathValue("agent"), spec, api.AgentOffersPerAccount[acct.Plan.PlanIndex()])
	if err != nil {
		s.fail(w, acct, "agent_offer.put", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_offer.saved", acct.ID, map[string]any{"agent_id": offer.AgentID, "revision": offer.Revision,
		"pricing_model": offer.PricingModel, "price_millicents": offer.PriceMillicents, "ai_markup_basis_points": offer.AIMarkupBasisPoints,
		"compute_millicents_per_gb_hour": offer.ComputeMillicentsPerGBHour, "charge_failed_runs": offer.ChargeFailedRuns,
		"charge_failed_checks": offer.ChargesFailedChecks(), "model_key": offer.ModelKey,
		"trial_runs": offer.TrialRuns, "files": offer.Files, "chat": offer.Chat,
		"chat_pricing": offer.ChatPricing, "chat_messages_max": offer.ChatMessagesMax, "chat_person": offer.ChatPerson})
	out := offerJSON(offer)
	out.Warnings = append(priceWarnings(offer, version, acct.Plan), warnings...)
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// OfferSpec checks an offer as far as its text alone allows.
func OfferSpec(body api.AgentOfferRequest) (agentstore.OfferSpec, *api.Problem) {
	spec := agentstore.OfferSpec{Title: strings.TrimSpace(body.Title), Description: strings.TrimSpace(body.Description), PricingModel: body.Pricing.Model}
	if n := utf8.RuneCountInString(spec.Title); n < 1 || n > offerTitleMax {
		return spec, api.ErrValidation(fmt.Sprintf("title must be 1 to %d characters", offerTitleMax))
	}
	if strings.ContainsFunc(spec.Title, unicode.IsControl) {
		return spec, api.ErrValidation("title must be one line of text")
	}
	if utf8.RuneCountInString(spec.Description) > offerDescriptionMax {
		return spec, api.ErrValidation(fmt.Sprintf("description must be at most %d characters", offerDescriptionMax))
	}
	if body.Version != nil {
		if *body.Version < 1 || *body.Version > 1<<30 {
			return spec, api.ErrValidation("version must name an agent version, numbered from 1; leave it out for the latest")
		}
		spec.Version = *body.Version
	}
	switch body.ModelKey {
	case "", api.AgentModelKeySeller:
		spec.ModelKey = api.AgentModelKeySeller
	case api.AgentModelKeyCustomer:
		spec.ModelKey = api.AgentModelKeyCustomer
	default:
		return spec, api.ErrValidation("model_key must be seller or customer")
	}
	if prob := offerPricing(body.Pricing, &spec); prob != nil {
		return spec, prob
	}
	schema, prob := offerSchema(body.InputSchema)
	if prob != nil {
		return spec, prob
	}
	if body.CustomerStart && schema == "" {
		return spec, api.ErrValidation("customer_start needs an input_schema: it is all a customer can send to a run")
	}
	spec.InputSchema, spec.CustomerStart = schema, body.CustomerStart
	if body.TrialRuns < 0 || body.TrialRuns > api.AgentOfferTrialRunsMax {
		return spec, api.ErrValidation(fmt.Sprintf("trial_runs must be 0 to %d", api.AgentOfferTrialRunsMax))
	}
	spec.TrialRuns = body.TrialRuns
	if prob := offerWays(body, &spec); prob != nil {
		return spec, prob
	}
	spec.Connections, prob = offerConnections(body.Connections)
	return spec, prob
}

// offerWays checks what customers may do besides starting runs.
func offerWays(body api.AgentOfferRequest, spec *agentstore.OfferSpec) *api.Problem {
	spec.Files, spec.Chat = cmp.Or(body.Files, api.AgentOfferFilesNone), body.Chat
	switch spec.Files {
	case api.AgentOfferFilesNone:
	case api.AgentOfferFilesOptional, api.AgentOfferFilesRequired:
		if !body.CustomerStart {
			return api.ErrValidation("files needs customer_start: customers send files with the runs they start")
		}
	default:
		return api.ErrValidation("files must be none, optional or required")
	}
	if spec.Chat && !body.CustomerStart {
		return api.ErrValidation("chat needs customer_start: each message a customer sends starts a run")
	}
	if body.ChatPerson && !spec.Chat {
		return api.ErrValidation("chat_person needs chat: a person takes over a conversation")
	}
	spec.ChatPerson = body.ChatPerson
	return offerChatPricing(body, spec)
}

// offerChatPricing checks what a conversation costs.
func offerChatPricing(body api.AgentOfferRequest, spec *agentstore.OfferSpec) *api.Problem {
	spec.ChatPricing, spec.ChatMessagesMax = cmp.Or(body.ChatPricing, api.AgentChatPerMessage), body.ChatMessagesMax
	switch spec.ChatPricing {
	case api.AgentChatPerMessage:
		if spec.ChatMessagesMax != 0 {
			return api.ErrValidation("chat_messages_max is for chat_pricing conversation")
		}
		return nil
	case api.AgentChatPerConversation:
	default:
		return api.ErrValidation("chat_pricing must be message or conversation")
	}
	switch {
	case !spec.Chat:
		return api.ErrValidation("chat_pricing conversation needs chat")
	case spec.PricingModel != api.AgentPricingPerRun:
		return api.ErrValidation("chat_pricing conversation needs pricing.model per_run: usage pricing charges what each message uses")
	case spec.ChatMessagesMax < 1 || spec.ChatMessagesMax > api.AgentOfferChatMessagesMax:
		return api.ErrValidation(fmt.Sprintf("chat_messages_max must be 1 to %d: it is how many messages the price of a conversation covers", api.AgentOfferChatMessagesMax))
	}
	return nil
}

// offerPricing checks the pricing against its model. A field of the other
// model is refused, not ignored: the seller would think it applies.
func offerPricing(p api.AgentOfferPricing, spec *agentstore.OfferSpec) *api.Problem {
	switch p.Model {
	case api.AgentPricingPerRun:
		if p.ChargeFailedRuns != nil {
			return api.ErrValidation("charge_failed_runs is for pricing.model usage; per_run charges only runs that succeed, and with charge_failed_checks those whose outcome checks failed")
		}
		if p.ChargeFailedChecks != nil && *p.ChargeFailedChecks {
			spec.FailedChecks = agentstore.FailedChecksCharged
			if prob := usagePrices(p, spec); prob != nil {
				return prob
			}
		} else if p.AIMarkupBasisPoints != nil || p.ComputeMillicentsPerGBHour != nil {
			return api.ErrValidation("ai_markup_basis_points and compute_millicents_per_gb_hour are for pricing.model usage, or for per_run with charge_failed_checks")
		}
		price := p.PriceMillicents
		if price == nil || *price < 0 || *price > api.AgentOfferPriceMaxMillicents {
			return api.ErrValidation(fmt.Sprintf("pricing.price_millicents must be 0 to %d", api.AgentOfferPriceMaxMillicents))
		}
		spec.PriceMillicents = *price
		return nil
	case api.AgentPricingUsage:
		return usagePricing(p, spec)
	}
	return api.ErrValidation("pricing.model must be per_run or usage")
}

func usagePricing(p api.AgentOfferPricing, spec *agentstore.OfferSpec) *api.Problem {
	if p.PriceMillicents != nil {
		return api.ErrValidation("pricing.price_millicents is for pricing.model per_run")
	}
	if prob := usagePrices(p, spec); prob != nil {
		return prob
	}
	// Whether customers pay for failures is the seller's choice to make, so
	// it has no default.
	if p.ChargeFailedRuns == nil {
		return api.ErrValidation("pricing.charge_failed_runs must say whether runs that fail, time out or are cancelled are charged for what they used")
	}
	spec.ChargeFailedRuns = *p.ChargeFailedRuns
	if p.ChargeFailedChecks != nil {
		spec.FailedChecks = agentstore.FailedChecksFree
		if *p.ChargeFailedChecks {
			spec.FailedChecks = agentstore.FailedChecksCharged
		}
	}
	return nil
}

// usagePrices checks the seller's prices of what a run uses.
func usagePrices(p api.AgentOfferPricing, spec *agentstore.OfferSpec) *api.Problem {
	compute := p.ComputeMillicentsPerGBHour
	if compute == nil || *compute < 0 || *compute > api.AgentOfferComputePriceMaxMillicents {
		return api.ErrValidation(fmt.Sprintf("pricing.compute_millicents_per_gb_hour must be 0 to %d", api.AgentOfferComputePriceMaxMillicents))
	}
	markup := p.AIMarkupBasisPoints
	if spec.ModelKey == api.AgentModelKeyCustomer {
		if markup != nil {
			return api.ErrValidation("pricing.ai_markup_basis_points does not apply with model_key customer: the customer pays its provider itself")
		}
	} else {
		if markup == nil || *markup < 0 || *markup > api.PlatformTenantAIMarkupMaxBasisPoints {
			return api.ErrValidation(fmt.Sprintf("pricing.ai_markup_basis_points must be 0 to %d", api.PlatformTenantAIMarkupMaxBasisPoints))
		}
		spec.AIMarkupBasisPoints = *markup
	}
	spec.ComputeMillicentsPerGBHour = *compute
	return nil
}

// priceWarnings warns when one costly run could lose the seller money. On
// the customer's own key the seller pays for no model call, and usage pricing
// passes the cost on.
func priceWarnings(offer agentstore.Offer, version agentstore.Version, plan api.Plan) []api.AgentOfferWarning {
	return append(checkWarnings(offer, version), lossWarnings(offer, version, plan)...)
}

// checkWarnings warns when the offer says what failed checks cost and the
// version has none that can fail a run.
func checkWarnings(offer agentstore.Offer, version agentstore.Version) []api.AgentOfferWarning {
	if offer.ChargesFailedChecks() == offer.ChargeFailedRuns ||
		slices.ContainsFunc(version.OutcomeChecks, func(c api.AgentOutcomeCheck) bool { return !c.Advisory }) {
		return nil
	}
	return []api.AgentOfferWarning{{Code: api.AgentWarningNoOutcomeChecks,
		Message: "charge_failed_checks has no effect: the agent version has no required outcome checks"}}
}

func lossWarnings(offer agentstore.Offer, version agentstore.Version, plan api.Plan) []api.AgentOfferWarning {
	if offer.ModelKey == api.AgentModelKeyCustomer || offer.PricingModel == api.AgentPricingUsage {
		return nil
	}
	budget := version.AIBudgetMillicents
	if budget == 0 {
		budget = api.AgentRunAIBudgetDefaultMillicents[plan.PlanIndex()]
	}
	if offer.ChatPricing == api.AgentChatPerConversation && offer.PriceMillicents < budget*int64(offer.ChatMessagesMax) {
		return []api.AgentOfferWarning{{Code: api.AgentWarningPriceBelowAICap,
			Message: fmt.Sprintf("a conversation of %d messages may spend up to %d millicents on models but is priced at %d; lower chat_messages_max or the version's AI budget, or raise the price",
				offer.ChatMessagesMax, budget*int64(offer.ChatMessagesMax), offer.PriceMillicents)}}
	}
	if offer.PriceMillicents >= budget {
		return nil
	}
	return []api.AgentOfferWarning{{Code: api.AgentWarningPriceBelowAICap,
		Message: fmt.Sprintf("a run may spend up to %d millicents on models but is priced at %d; lower the version's AI budget or raise the price", budget, offer.PriceMillicents)}}
}

// GetOffer handles GET /v1/agent-offers/{agent}.
func (s *Service) GetOffer(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	offer, err := store.Offer(r.Context(), acct.ID, r.PathValue("agent"))
	if err != nil {
		s.fail(w, acct, "agent_offer.get", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, offerJSON(offer))
}

// ListOffers handles GET /v1/agent-offers.
func (s *Service) ListOffers(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	offers, err := store.Offers(r.Context(), acct.ID)
	if err != nil {
		s.fail(w, acct, "agent_offer.list", err)
		return
	}
	out := api.AgentOfferList{Items: make([]api.AgentOffer, 0, len(offers))}
	for _, offer := range offers {
		out.Items = append(out.Items, offerJSON(offer))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// WithdrawOffer handles DELETE /v1/agent-offers/{agent}.
func (s *Service) WithdrawOffer(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	if err := store.WithdrawOffer(r.Context(), acct.ID, r.PathValue("agent")); err != nil {
		s.fail(w, acct, "agent_offer.withdraw", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_offer.withdrawn", acct.ID, map[string]any{"agent": r.PathValue("agent")})
	w.WriteHeader(http.StatusNoContent)
}

// PutPlanAgent handles
// PUT /v1/account/platform-tenant-plans/{plan_id}/agents/{agent}.
func (s *Service) PutPlanAgent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	var body api.PlanAgentRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if body.IncludedRunsPerMonth < 0 || body.IncludedRunsPerMonth > api.AgentPlanIncludedRunsMax {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("included_runs_per_month must be 0 to %d", api.AgentPlanIncludedRunsMax)))
		return
	}
	for name, limit := range map[string]*int{"max_runs_per_day": body.MaxRunsPerDay, "max_concurrent": body.MaxConcurrent} {
		if limit != nil && (*limit < 0 || *limit > api.AgentPlanStartLimitMax) {
			api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("%s must be 0 to %d", name, api.AgentPlanStartLimitMax)))
			return
		}
	}
	spec := agentstore.PlanAgentSpec{IncludedRunsPerMonth: body.IncludedRunsPerMonth, MaxRunsPerDay: body.MaxRunsPerDay, MaxConcurrent: body.MaxConcurrent}
	if err := store.PutPlanAgent(r.Context(), acct.ID, r.PathValue("plan_id"), r.PathValue("agent"), spec); err != nil {
		s.fail(w, acct, "plan_agent.put", err)
		return
	}
	s.Host.Audit(r.Context(), "platform_tenant_plan.agent_saved", acct.ID, map[string]any{"plan_id": r.PathValue("plan_id"),
		"agent": r.PathValue("agent"), "included_runs_per_month": body.IncludedRunsPerMonth})
	s.listPlanAgents(w, r, acct, store)
}

// DeletePlanAgent handles
// DELETE /v1/account/platform-tenant-plans/{plan_id}/agents/{agent}.
func (s *Service) DeletePlanAgent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	if err := store.DeletePlanAgent(r.Context(), acct.ID, r.PathValue("plan_id"), r.PathValue("agent")); err != nil {
		s.fail(w, acct, "plan_agent.delete", err)
		return
	}
	s.Host.Audit(r.Context(), "platform_tenant_plan.agent_deleted", acct.ID, map[string]any{"plan_id": r.PathValue("plan_id"), "agent": r.PathValue("agent")})
	w.WriteHeader(http.StatusNoContent)
}

// ListPlanAgents handles
// GET /v1/account/platform-tenant-plans/{plan_id}/agents.
func (s *Service) ListPlanAgents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if store, ok := s.offers(w, acct); ok {
		s.listPlanAgents(w, r, acct, store)
	}
}

func (s *Service) listPlanAgents(w http.ResponseWriter, r *http.Request, acct state.Account, store Store) {
	list, err := store.PlanAgents(r.Context(), acct.ID, r.PathValue("plan_id"))
	if err != nil {
		s.fail(w, acct, "plan_agent.list", err)
		return
	}
	out := api.PlanAgentList{Items: make([]api.PlanAgent, 0, len(list))}
	for _, a := range list {
		out.Items = append(out.Items, api.PlanAgent{Agent: a.AgentName, IncludedRunsPerMonth: a.IncludedRunsPerMonth,
			MaxRunsPerDay: a.MaxRunsPerDay, MaxConcurrent: a.MaxConcurrent, UpdatedAt: a.UpdatedAt})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) charges(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, state.AgentChargeStore, bool) {
	tenant, ok := s.Host.TenantByPath(w, r, acct)
	if !ok {
		return tenant, nil, false
	}
	store, ok := s.Host.Charges()
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent charges are unavailable on this control-plane host"))
	}
	return tenant, store, ok
}

// ListCharges handles GET /v1/account/platform-tenants/{id}/agent-charges:
// the charges of runs that finished in one UTC month, newest first.
func (s *Service) ListCharges(w http.ResponseWriter, r *http.Request, acct state.Account) {
	tenant, store, ok := s.charges(w, r, acct)
	if !ok {
		return
	}
	filter, prob := chargeFilter(r, time.Now())
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	limit := filter.Limit
	filter.Limit++
	charges, err := store.ListPlatformTenantAgentCharges(r.Context(), acct.ID, tenant.ID, filter)
	if err != nil {
		s.fail(w, acct, "agent_charge.list", err)
		return
	}
	out := api.AgentRunChargeList{Currency: api.BillingCurrency, Items: make([]api.AgentRunCharge, 0, min(len(charges), limit))}
	for i, charge := range charges {
		if i == limit {
			out.NextBefore = charges[i-1].RunID
			break
		}
		out.Items = append(out.Items, chargeJSON(charge))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func chargeFilter(r *http.Request, now time.Time) (state.AgentRunChargeFilter, *api.Problem) {
	query := r.URL.Query()
	month := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	if raw := query.Get("month"); raw != "" {
		parsed, err := time.Parse("2006-01", raw)
		if err != nil {
			return state.AgentRunChargeFilter{}, api.ErrValidation("month must be a UTC month such as 2026-12")
		}
		month = parsed
	}
	f := state.AgentRunChargeFilter{Since: month, Until: month.AddDate(0, 1, 0), BeforeRun: query.Get("before"), Limit: chargePageDefault}
	if f.BeforeRun != "" && uuid.Validate(f.BeforeRun) != nil {
		return f, api.ErrValidation("before must be the next_before of an earlier page")
	}
	if raw := query.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > chargePageMax {
			return f, api.ErrValidation(fmt.Sprintf("limit must be 1 to %d", chargePageMax))
		}
		f.Limit = n
	}
	return f, nil
}

// WaiveCharge handles
// POST /v1/account/platform-tenants/{id}/agent-charges/{run_id}/waive.
func (s *Service) WaiveCharge(w http.ResponseWriter, r *http.Request, acct state.Account) {
	tenant, store, ok := s.charges(w, r, acct)
	if !ok {
		return
	}
	var body api.WaiveAgentRunChargeRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	reason := strings.TrimSpace(body.Reason)
	if n := utf8.RuneCountInString(reason); n < 1 || n > waiverReasonMax {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("reason must be 1 to %d characters", waiverReasonMax)))
		return
	}
	charge, created, err := store.WaiveAgentRunCharge(r.Context(), acct.ID, tenant.ID, r.PathValue("run_id"), reason)
	if err != nil {
		s.fail(w, acct, "agent_charge.waive", err)
		return
	}
	if created {
		s.Host.Audit(r.Context(), "agent_charge.waived", acct.ID, map[string]any{"tenant_id": tenant.ID, "run_id": charge.RunID,
			"amount_millicents": charge.AmountMillicents, "credit_grant_id": charge.Waiver.CreditGrantID})
	}
	httpkit.WriteJSON(w, http.StatusOK, chargeJSON(charge))
}

func (s *Service) fail(w http.ResponseWriter, acct state.Account, operation string, err error) {
	api.WriteProblem(w, s.problem(acct, operation, err))
}

func (s *Service) problem(acct state.Account, operation string, err error) *api.Problem {
	var limit *agentstore.LimitError
	var managed *agentstore.ManagedError
	switch {
	case errors.As(err, &managed):
		return api.NewProblem(http.StatusConflict, api.CodeAgentManaged, "Offer managed by an app",
			fmt.Sprintf("the gregale.yaml of app %q sets this offer; change it there and deploy the app", managed.App))
	case errors.As(err, &limit):
		return api.ErrAgentLimit(acct.Plan, limit.Limit, limit.Max, limit.Observed)
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentNotFound, "Agent not found", "the account has no such agent or version, or the plan does not include it")
	case errors.Is(err, agentstore.ErrNotReleased):
		return api.NewProblem(http.StatusConflict, api.CodeAgentNotReleased, "Agent not released", "the app that manages the agent has not released it; deploy the app, or offer a version you name")
	case errors.Is(err, agentstore.ErrOfferNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentOfferNotFound, "Offer not found", "the agent is not offered to platform tenants")
	case errors.Is(err, agentstore.ErrPlanNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentPlanNotFound, "Tenant plan not found", "the account has no such platform tenant plan")
	case errors.Is(err, agentstore.ErrPresetNotOfferable):
		return presetProblem()
	case errors.Is(err, agentstore.ErrDeliveryTargetMissing):
		return api.NewProblem(http.StatusConflict, api.CodeAgentDeliveryTargetMissing, "Customers cannot start this agent",
			"the version delivers to GitHub, and a customer cannot name an issue, a pull request or a checkout; offer a version without GitHub deliveries")
	case errors.Is(err, agentstore.ErrTenantCurrency):
		return api.NewProblem(http.StatusConflict, api.CodeAgentTenantCurrency, "Plan not in USD", "agent offers are priced in USD, so only a USD tenant plan can include runs")
	case errors.Is(err, agentstore.ErrCustomerKeyIntegration):
		return api.NewProblem(http.StatusConflict, api.CodeAgentCustomerKeyIntegration, "Agent cannot use customer keys",
			"model_key customer needs a version that names a model integration, each on the provider's own API (https://api.openai.com or https://api.anthropic.com)")
	case errors.Is(err, agentstore.ErrOfferConnection):
		return api.ErrValidation("connections may name only providers the agent version's capability policy connects to")
	case errors.Is(err, agentstore.ErrScheduleNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentScheduleNotFound, "Schedule not found", "the tenant has no such schedule")
	case errors.Is(err, agentstore.ErrModelKeyNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentModelKeyNotFound, "Model key not found", "the tenant has no key for that provider")
	case errors.Is(err, agentstore.ErrTenantInactive), errors.Is(err, agentstore.ErrTenantNotFound):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Tenant not active", "the platform tenant is suspended or no longer exists")
	case errors.Is(err, state.ErrAgentRunChargeFree):
		return api.NewProblem(http.StatusConflict, api.CodeAgentChargeFree, "Nothing to waive", "the run charged nothing")
	case disputeProblem(err) != nil:
		return disputeProblem(err)
	case errors.Is(err, state.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentChargeNotFound, "Charge not found",
			"the tenant has no charge for that run; a run is charged within a few minutes of finishing")
	case errors.Is(err, state.ErrConflict):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Too many open credits",
			fmt.Sprintf("a finalized statement bills this run, so waiving it grants credit, but the tenant already holds %d grants with credit left; void one first", api.ConsumerCreditOpenGrantsMax))
	}
	return httpkit.CustomerInternalProblem(s.Host.Log(), operation, "the agent offer request could not be completed", "retry the request", err)
}

// presetProblem explains why a Claude Code agent cannot be offered.
func presetProblem() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeAgentPresetNotOfferable, "Preset cannot be offered",
		"an agent on the claude-code preset cannot be sold to platform tenants on your model key; use the codex or opencode preset, or your own image")
}

func pricingJSON(o agentstore.OfferSpec) api.AgentOfferPricing {
	chargeChecks := o.ChargesFailedChecks()
	if o.PricingModel != api.AgentPricingUsage {
		out := api.AgentOfferPricing{Model: o.PricingModel, PriceMillicents: &o.PriceMillicents}
		if chargeChecks {
			out.ChargeFailedChecks, out.ComputeMillicentsPerGBHour = &chargeChecks, &o.ComputeMillicentsPerGBHour
			if o.ModelKey != api.AgentModelKeyCustomer {
				out.AIMarkupBasisPoints = &o.AIMarkupBasisPoints
			}
		}
		return out
	}
	out := api.AgentOfferPricing{Model: o.PricingModel, ComputeMillicentsPerGBHour: &o.ComputeMillicentsPerGBHour, ChargeFailedRuns: &o.ChargeFailedRuns}
	// Shown when the seller said it, so an offer that is read, changed and
	// saved keeps the choice, or keeps following charge_failed_runs.
	if o.FailedChecks != agentstore.FailedChecksUnsaid {
		out.ChargeFailedChecks = &chargeChecks
	}
	if o.ModelKey != api.AgentModelKeyCustomer {
		out.AIMarkupBasisPoints = &o.AIMarkupBasisPoints
	}
	return out
}

func offerJSON(o agentstore.Offer) api.AgentOffer {
	out := api.AgentOffer{Agent: o.AgentName, Title: o.Title, Description: o.Description,
		Pricing: pricingJSON(o.OfferSpec), MaxRunMillicents: o.MaxRunMillicents, ModelKey: o.ModelKey,
		CustomerStart: o.CustomerStart, TrialRuns: o.TrialRuns, Files: cmp.Or(o.Files, api.AgentOfferFilesNone), Chat: o.Chat,
		ChatPricing: cmp.Or(o.ChatPricing, api.AgentChatPerMessage), ChatMessagesMax: o.ChatMessagesMax, ChatPerson: o.ChatPerson, Revision: o.Revision, CreatedAt: o.CreatedAt, RevisedAt: o.RevisedAt}
	if o.Version != 0 {
		version := o.Version
		out.Version = &version
	}
	if o.ManagedVersion != 0 {
		version := o.ManagedVersion
		out.ManagedVersion = &version
	}
	if o.InputSchema != "" {
		out.InputSchema = json.RawMessage(o.InputSchema)
	}
	if o.Connections != "" {
		// What the store holds was marshalled from this type.
		_ = json.Unmarshal([]byte(o.Connections), &out.Connections)
	}
	return out
}

func chargeJSON(c state.AgentRunCharge) api.AgentRunCharge {
	out := api.AgentRunCharge{RunID: c.RunID, Agent: c.AgentName, AgentID: c.AgentID, OfferRevision: c.OfferRevision,
		AmountMillicents: c.AmountMillicents, Reason: c.Reason, FinishedAt: c.FinishedAt, StatementID: c.StatementID}
	if u := c.Usage; u != nil {
		out.Usage = &api.AgentRunChargeUsage{AICostMillicents: u.AICostMillicents, ComputeMBMillis: u.ComputeMBMillis, Capped: u.Capped}
	}
	if w := c.Waiver; w != nil {
		out.Waiver = &api.AgentRunChargeWaiver{Reason: w.Reason, CreditGrantID: w.CreditGrantID, WaivedAt: w.WaivedAt}
	}
	if d := c.Dispute; d != nil {
		dispute := disputeJSON(*d)
		out.Dispute = &dispute
	}
	return out
}
