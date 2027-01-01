package apidserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	"github.com/onebox-faas/faas/pkg/apid/tenantconnections"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	tenantconnectionstore "github.com/onebox-faas/faas/pkg/state/tenantconnections"
)

// agentOffersHost adapts *server to agentoffers.Host (ADR-982,
// ADR-20261222164500 slice 2).
type agentOffersHost struct{ s *server }

var _ agentoffers.Host = agentOffersHost{}

// agentOffersCapability is agent offers' id in pkg/productcap/catalog.json.
const agentOffersCapability = "agent-offers"

func (h agentOffersHost) Log() *slog.Logger { return h.s.log }

func (h agentOffersHost) Offers() agentoffers.Store {
	if h.s.agentAPI == nil {
		return nil
	}
	store, _ := h.s.agentAPI.Store.(agentoffers.Store)
	return store
}

func (h agentOffersHost) Charges() (state.AgentChargeStore, bool) {
	store, ok := h.s.store.(state.AgentChargeStore)
	return store, ok
}

func (h agentOffersHost) TenantsAllowed(w http.ResponseWriter, acct state.Account) bool {
	return customersHost(h).TenantsAllowed(w, acct)
}

func (h agentOffersHost) TenantByPath(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool) {
	return customersHost(h).TenantByPath(w, r, acct)
}

func (h agentOffersHost) Audit(ctx context.Context, event, accountID string, fields map[string]any) {
	h.s.audit.Emit(ctx, event, &accountID, fields)
}

func (h agentOffersHost) SealCredential(w http.ResponseWriter, authorization string) ([]byte, bool) {
	return sealOutboundCredential(w, authorization)
}

// UpgradeLink never fails a refusal: without a link the customer still
// learns which limit it reached.
func (h agentOffersHost) UpgradeLink(ctx context.Context, accountID, tenantID string) string {
	link, _, err := h.s.tenantPlans.UpgradeLink(ctx, accountID, tenantID, nil)
	if err != nil {
		h.s.log.Warn("agent offers: upgrade link", "err", err)
		return ""
	}
	return link
}

func (h agentOffersHost) ServeRunFile(w http.ResponseWriter, r *http.Request, runID, name string, files []agentstore.OutputFile) {
	h.s.agentAPI.ServeRunFile(w, r, runID, name, files)
}

func (h agentOffersHost) AccountByID(ctx context.Context, accountID string) (state.Account, error) {
	return h.s.store.AccountByID(ctx, accountID)
}

func (h agentOffersHost) PublicOrigin() string { return "https://" + h.s.platformHost() }

func (h agentOffersHost) PlatformHost(host string) bool {
	return apid.IsPlatformHost(host, h.s.platformHost())
}

// OffersOn holds work no request started to what guards a request.
func (h agentOffersHost) OffersOn(acct state.Account) bool {
	return !h.s.verificationOverdueNow(acct) && (h.s.capGate == nil ||
		h.s.capGate.Enabled(agentOffersCapability, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)}))
}

func (h agentOffersHost) CheckSignupPlan(ctx context.Context, acct state.Account, planID string) *api.Problem {
	return h.s.tenantPlans.CheckSignupPlan(ctx, acct, planID)
}

func (h agentOffersHost) SignupTenant(ctx context.Context, acct state.Account, externalRef, name, planID string) (string, error) {
	store, ok := h.s.store.(state.PlatformTenantStore)
	if !ok {
		return "", errors.New("platform tenants are unavailable")
	}
	// Checked first, so a plan that cannot be assigned leaves no tenant behind.
	if prob := h.CheckSignupPlan(ctx, acct, planID); prob != nil {
		return "", fmt.Errorf("check the sign-up plan: %s", prob.Detail)
	}
	tenant, created, err := store.CreatePlatformTenant(ctx, acct.ID, externalRef, name, acct.Plan.ConsumerKeysPerAccount())
	if err != nil {
		return "", fmt.Errorf("create the customer's tenant: %w", err)
	}
	if created {
		h.s.audit.Emit(ctx, "platform_tenant.created", &acct.ID, map[string]any{"tenant_id": tenant.ID, "external_ref": tenant.ExternalRef, "by": "signup"})
	}
	if prob := h.s.tenantPlans.AssignFirst(ctx, acct, tenant, planID); prob != nil {
		return "", fmt.Errorf("assign the sign-up plan: %s", prob.Detail)
	}
	return tenant.ID, nil
}

func (h agentOffersHost) AuthOrigin(ctx context.Context, acct state.Account, slug string) (string, error) {
	_, origin, err := h.s.productAuthOrigin(ctx, acct, slug)
	return origin, err
}

func (h agentOffersHost) Cards() agentoffers.Cards { return agentCards(h) }

// agentCards keeps customers' cards in the seller's own Stripe
// (ADR-20261227203000 §3).
type agentCards struct{ s *server }

// Ready wants a live key: with a test one, anyone could open paid runs with
// Stripe's published test cards.
func (c agentCards) Ready(ctx context.Context, acct state.Account) bool {
	_, live, prob := c.s.statementInvoices.StripeKey(ctx, acct.ID)
	return prob == nil && live
}

func (c agentCards) CustomerExists(ctx context.Context, acct state.Account, customer string) (bool, *api.Problem) {
	return c.s.statementInvoices.StripeCustomerExists(ctx, acct, customer)
}

func (c agentCards) Customer(ctx context.Context, acct state.Account, tenantID, email, gone string) (string, *api.Problem) {
	key := "gregale-agent-customer-" + tenantID
	if gone != "" {
		key += "-" + gone // Stripe would answer the old key with the customer that is gone
	}
	return c.s.statementInvoices.SignupCustomer(ctx, acct, state.BillingProviderStripe, key, email, "",
		map[string]string{"gregale_tenant": tenantID})
}

func (c agentCards) Checkout(ctx context.Context, acct state.Account, customer, successURL, cancelURL string) (string, *api.Problem) {
	return c.s.statementInvoices.StripeSetupCheckout(ctx, acct, customer, api.BillingCurrency, "", successURL, cancelURL)
}

func (c agentCards) Complete(ctx context.Context, acct state.Account, customer, checkout string) (*api.ProductPaymentMethod, *api.Problem) {
	return c.s.statementInvoices.CompleteStripeSetup(ctx, acct, customer, checkout)
}

func (c agentCards) Card(ctx context.Context, acct state.Account, customer string) (*api.ProductPaymentMethod, *api.Problem) {
	return c.s.statementInvoices.StripePaymentMethod(ctx, acct, customer)
}

func (h agentOffersHost) ChatOn(acct state.Account) bool {
	return h.s.platformFlagEnabled(platformflags.AgentConversationTurns, acct)
}

func (h agentOffersHost) RatingsOn(acct state.Account) bool {
	return h.s.platformFlagEnabled(platformflags.AgentRunScores, acct)
}

func (h agentOffersHost) StoreRunFiles(ctx context.Context, accountID string, source agentstore.RunSource, archive io.Reader) error {
	return h.s.agentAPI.StoreInputArchive(ctx, accountID, source, archive)
}

func (h agentOffersHost) RemoveRunFiles(ctx context.Context, accountID, digest string) error {
	return h.s.agentAPI.RemoveInputArchive(ctx, accountID, digest)
}

func (h agentOffersHost) Webhooks() state.CustomerAgentWebhookStore {
	store, _ := h.s.store.(state.CustomerAgentWebhookStore)
	return store
}

func (h agentOffersHost) CheckWebhookURL(ctx context.Context, rawURL string) *api.Problem {
	if prob := validateWebhookURL(rawURL); prob != nil {
		return prob
	}
	return webhookTargetProblem(resolveAndCheckEgress(ctx, rawURL))
}

func (h agentOffersHost) SealWebhookSecret(secret string) ([]byte, *api.Problem) {
	return sealAccountReleaseWebhookSecret(secret)
}

func (h agentOffersHost) Connections() agentoffers.Connections {
	if !h.s.tenantConnectionsOn() {
		return nil
	}
	return agentPageConnections{h.s.tenantConnections}
}

func (h agentOffersHost) SellerPages() state.AgentSellerPageStore {
	store, _ := h.s.store.(state.AgentSellerPageStore)
	return store
}

func (h agentOffersHost) SendMail(ctx context.Context, mail agentoffers.Mail) error {
	msg := Message{To: []string{mail.To}, Subject: mail.Subject, TextBody: mail.Text, MessageID: mail.ID}
	if mail.StopURL != "" {
		msg.Headers = map[string]string{"List-Unsubscribe": "<" + mail.StopURL + ">"}
	}
	return h.s.mailer.Send(ctx, msg)
}

// agentPageConnections gives the hosted page the tenant's own connections.
type agentPageConnections struct{ h *tenantconnections.Handler }

func (c agentPageConnections) Clients(ctx context.Context, accountID string) ([]tenantconnectionstore.Client, error) {
	return c.h.Store.Clients(ctx, accountID)
}

func (c agentPageConnections) Current(ctx context.Context, accountID, tenantID string) ([]tenantconnectionstore.Connection, error) {
	return c.h.Store.TenantConnections(ctx, accountID, tenantID)
}

func (c agentPageConnections) Start(ctx context.Context, acct state.Account, in api.StartTenantConnectionRequest) (api.StartedTenantConnection, *api.Problem) {
	return c.h.StartFromPage(ctx, acct, in)
}

func (c agentPageConnections) End(ctx context.Context, accountID, tenantID, provider string) (int, error) {
	return c.h.Store.RevokeAtProvider(ctx, accountID, tenantID, provider, "customer", false)
}

// agentCustomerWorkInterval is how late a scheduled run or an email may be.
const agentCustomerWorkInterval = 30 * time.Second

// runAgentCustomerWork makes released offers current, starts due runs, sends
// the emails about runs and waiting chats, and removes old uploads until ctx ends.
// Every row it works on is claimed first, so each apid may run it.
func (s *server) runAgentCustomerWork(ctx context.Context) {
	t := time.NewTicker(agentCustomerWorkInterval)
	defer t.Stop()
	for {
		s.agentOffers.ApplyReleasedOffers(ctx)
		s.agentOffers.RunDueSchedules(ctx, time.Now)
		s.agentOffers.SendRunNotices(ctx)
		s.agentOffers.SendChatNotices(ctx)
		s.agentOffers.CleanUp(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (h agentOffersHost) ClientIP(r *http.Request) string { return middleware.ClientIP(r) }

// agentPageCall serves the hosted page's calls. Behind the page's session
// they meet the checks a tenant token's calls meet, but their request budget
// is the session's, not the seller's.
func (s *server) agentPageCall() http.HandlerFunc {
	guarded := s.recordCustomerErrors(s.capabilityAllowed(s.requireVerificationNotOverdue(s.agentOffers.PageCall)))
	return s.agentOffers.WithPageSession(guarded)
}

// agentInboxCall serves a person of a seller's inbox, who has no account.
func (s *server) agentInboxCall(serve func(agentoffers.StaffRequest)) http.HandlerFunc {
	return s.agentOffers.WithInboxSession(s.capabilityAllowed(s.requireVerificationNotOverdue(s.agentOffers.InboxCall(serve))))
}

// agentWidgetCall is agentPageCall for the widget on a seller's site.
func (s *server) agentWidgetCall(serve accountHandler) http.HandlerFunc {
	return s.agentOffers.WithWidgetSession(s.recordCustomerErrors(s.capabilityAllowed(s.requireVerificationNotOverdue(serve))))
}
