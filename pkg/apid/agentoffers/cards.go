package agentoffers

import (
	"context"
	"errors"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// A customer who signed up opens paid runs with a card (ADR-20261227203000
// §3). The card is typed on Stripe's page and kept in the seller's Stripe;
// Gregale sees its brand and last four digits.

// Cards is the seller's Stripe.
type Cards interface {
	// Ready reports whether the seller's Stripe can save a real card.
	Ready(ctx context.Context, acct state.Account) bool
	// CustomerExists reports whether the seller's Stripe still has the
	// customer. It does not after the seller connects another Stripe account.
	CustomerExists(ctx context.Context, acct state.Account, customer string) (bool, *api.Problem)
	// Customer creates the tenant's Stripe customer, once for each customer
	// it replaces; gone is empty for the first.
	Customer(ctx context.Context, acct state.Account, tenantID, email, gone string) (string, *api.Problem)
	// Checkout opens Stripe's page that saves a card to the customer.
	Checkout(ctx context.Context, acct state.Account, customer, successURL, cancelURL string) (string, *api.Problem)
	// Complete makes the card a finished Checkout of this customer saved the
	// one its invoices charge.
	Complete(ctx context.Context, acct state.Account, customer, checkout string) (*api.ProductPaymentMethod, *api.Problem)
	Card(ctx context.Context, acct state.Account, customer string) (*api.ProductPaymentMethod, *api.Problem)
}

var checkoutID = regexp.MustCompile(`^cs_[A-Za-z0-9_]{1,250}$`)

// signedUp reads the card of a customer who signed up; on false it has
// written the problem. Any other customer has no payment here.
func (c customer) signedUp(ctx context.Context) (agentstore.CustomerCard, bool) {
	card, err := c.store.CustomerCard(ctx, c.acct.ID, c.tenantID)
	if errors.Is(err, agentstore.ErrTenantNotFound) {
		httpkit.NoSuchRoute(c.w)
		return card, false
	}
	if err != nil {
		c.fail(ctx, "customer_agent_payment.get", err)
	}
	return card, err == nil
}

// mayCard reports whether a card can open paid runs; on false it has written
// the problem.
func (c customer) mayCard(ctx context.Context, saved agentstore.CustomerCard) bool {
	switch {
	case saved.Standing == agentstore.StandingHeld:
		c.cardFailed(ctx, "you hold this customer to free runs")
	case saved.OwnRef:
		c.cardFailed(ctx, "the customer has your own external_ref, so its statements cannot bill a card; approve the customer instead")
	case !c.s.Host.Cards().Ready(ctx, c.acct):
		c.cardFailed(ctx, "you have no live Stripe connection")
	default:
		return true
	}
	return false
}

// GetSelfPayment handles GET /v1/customer-agents/self/payment.
func (s *Service) GetSelfPayment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	ctx := r.Context()
	saved, ok := c.signedUp(ctx)
	if !ok {
		return
	}
	out := api.CustomerAgentPayment{Standing: saved.Standing, CanSaveCard: saved.Standing != agentstore.StandingHeld && !saved.OwnRef && s.Host.Cards().Ready(ctx, acct)}
	if saved.Standing == agentstore.StandingCard && out.CanSaveCard {
		// Without Stripe's answer the customer still sees that it may pay.
		card, prob := s.Host.Cards().Card(ctx, acct, saved.StripeCustomer)
		if prob != nil {
			s.Host.Log().Warn("agent offers: read the customer's card", "account_id", acct.ID, "tenant_id", c.tenantID, "err", prob.Detail)
		}
		out.Card = customerCard(card)
	}
	c.write(http.StatusOK, out)
}

func customerCard(card *api.ProductPaymentMethod) *api.CustomerAgentCard {
	if card == nil {
		return nil
	}
	return &api.CustomerAgentCard{Brand: card.Brand, Last4: card.Last4, ExpMonth: card.ExpMonth, ExpYear: card.ExpYear}
}

// StartSelfCard handles POST /v1/customer-agents/self/payment: it answers
// with Stripe's page.
func (s *Service) StartSelfCard(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	ctx := r.Context()
	saved, ok := c.signedUp(ctx)
	if !ok {
		return
	}
	if !s.pages.connects.allow("card:"+c.tenantID, api.AgentCustomerPageConnectsPerMinute) {
		pageTooMany(w)
		return
	}
	if !c.mayCard(ctx, saved) {
		return
	}
	stripeCustomer, ok := c.stripeCustomer(ctx, saved)
	if !ok {
		return
	}
	back := s.requestOrigin(r) + PagePath
	if page, err := c.store.PublicPage(ctx, acct.ID); err == nil && s.Host.PlatformHost(hostname(r.Host)) {
		back += "?seller=" + url.QueryEscape(page.Slug) + "&"
	} else {
		back += "?"
	}
	// Stripe puts the session's ID where its placeholder stands.
	to, prob := s.Host.Cards().Checkout(ctx, acct, stripeCustomer, back+"checkout={CHECKOUT_SESSION_ID}", back+"checkout=cancelled")
	if prob != nil {
		c.cardFailed(ctx, prob.Detail)
		return
	}
	c.write(http.StatusOK, api.CustomerAgentCheckout{URL: to})
}

// stripeCustomer is the customer to save a card to: the tenant's, or a new one
// when it has none that the seller's Stripe still knows. On false it has
// written the problem.
func (c customer) stripeCustomer(ctx context.Context, saved agentstore.CustomerCard) (string, bool) {
	cards := c.s.Host.Cards()
	if saved.StripeCustomer != "" {
		exists, prob := cards.CustomerExists(ctx, c.acct, saved.StripeCustomer)
		if prob != nil {
			c.cardFailed(ctx, prob.Detail)
			return "", false
		}
		if exists {
			return saved.StripeCustomer, true
		}
	}
	// The seller may have renamed the tenant to something Stripe would not
	// take as an address.
	email := saved.TenantName
	if parsed, err := mail.ParseAddress(email); err != nil || parsed.Address != email {
		email = ""
	}
	id, prob := cards.Customer(ctx, c.acct, c.tenantID, email, saved.StripeCustomer)
	if prob != nil {
		c.cardFailed(ctx, prob.Detail)
		return "", false
	}
	if err := c.store.SetStripeCustomer(ctx, c.acct.ID, c.tenantID, id); err != nil {
		c.fail(ctx, "customer_agent_payment.start", err)
		return "", false
	}
	return id, true
}

// CompleteSelfCard handles POST /v1/customer-agents/self/payment/complete.
// Stripe says whether the Checkout saved a card for this customer; the
// request only names it.
func (s *Service) CompleteSelfCard(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	var body api.CompleteCustomerAgentCheckoutRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	ctx := r.Context()
	saved, ok := c.signedUp(ctx)
	if !ok {
		return
	}
	if !checkoutID.MatchString(body.Checkout) || saved.StripeCustomer == "" {
		api.WriteProblem(w, api.ErrValidation("checkout must be the session Stripe sent you back with"))
		return
	}
	if !c.mayCard(ctx, saved) {
		return
	}
	card, prob := s.Host.Cards().Complete(ctx, acct, saved.StripeCustomer, body.Checkout)
	if prob != nil {
		c.cardFailed(ctx, prob.Detail)
		return
	}
	if card == nil {
		c.cardFailed(ctx, "Stripe kept no card for the customer's invoices")
		return
	}
	if err := c.store.CompleteCustomerCard(ctx, acct.ID, c.tenantID, saved.StripeCustomer); err != nil {
		c.fail(ctx, "customer_agent_payment.complete", err)
		return
	}
	s.Host.Audit(ctx, "agent_standing.set", acct.ID, map[string]any{"tenant_id": c.tenantID, "standing": agentstore.StandingCard, "by": "tenant"})
	c.write(http.StatusOK, api.CustomerAgentPayment{Standing: agentstore.StandingCard, CanSaveCard: true, Card: customerCard(card)})
}

// cardFailed tells the customer to try again and the seller, in its audit
// log, why.
func (c customer) cardFailed(ctx context.Context, reason string) {
	c.s.Host.Audit(ctx, "agent_card.not_saved", c.acct.ID, map[string]any{"tenant_id": c.tenantID, "reason": reason})
	api.WriteProblem(c.w, api.NewProblem(http.StatusConflict, api.CodeAgentCardNotSaved, "Card not saved",
		"no card was saved; try again, or ask the seller to open paid runs for you"))
}
