// adr: 20261225143614
package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// planBuyer is an account with a subscription and an agent key that chose no
// approval categories, so only the upgrade's own rule can make it ask.
type planBuyer struct {
	t        *testing.T
	env      testEnv
	srv      *server
	web      *cliAuthTestServer
	provider *fakeBillingProvider
	mailer   *recordingMailer
	agent    string
	key      state.APIKey
}

const planUpgradePath = "/v1/agent-connections/self/plan-upgrade"

func newPlanBuyer(t *testing.T, plan api.Plan, subscription string, categories []string) *planBuyer {
	t.Helper()
	env, srv := setupChangePlan(t, plan, subscription)
	b := &planBuyer{t: t, env: env, srv: srv, provider: &fakeBillingProvider{}, mailer: &recordingMailer{}}
	srv.WithBillingProvider(b.provider)
	srv.mailer = b.mailer
	srv.EnablePlatformFlagForAll(platformflags.AgentPlanPurchase)
	b.web = &cliAuthTestServer{Handler: env.h, apid: srv, store: env.store, sessionCookies: map[string]string{}}
	b.agent, b.key = b.mint(api.ScopeAgent, api.ScopeAppsRead)
	if err := env.store.SetAPIKeyApprovalCategories(t.Context(), b.key.ID, categories); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *planBuyer) mint(scopes ...string) (string, state.APIKey) {
	b.t.Helper()
	plaintext, hash, err := api.GenerateAPIKey()
	if err != nil {
		b.t.Fatal(err)
	}
	key, err := b.env.store.CreateAPIKey(b.t.Context(), b.env.acct.ID, hash, "buyer", scopes)
	if err != nil {
		b.t.Fatal(err)
	}
	return plaintext, key
}

func (b *planBuyer) upgrade(plan string) *httptest.ResponseRecorder {
	b.t.Helper()
	return b.upgradeWithKey(plan, "")
}

func (b *planBuyer) upgradeWithKey(plan, idempotencyKey string) *httptest.ResponseRecorder {
	b.t.Helper()
	var headers map[string]string
	if idempotencyKey != "" {
		headers = map[string]string{"Idempotency-Key": idempotencyKey}
	}
	return b.env.doAs(b.t, http.MethodPost, planUpgradePath, map[string]string{"plan": plan}, headers, b.agent)
}

// waitForMails returns the mails once there are want of them, or what came
// within 5 seconds: notices are sent after the response.
func (b *planBuyer) waitForMails(want int) []Message {
	b.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(b.mailer.snapshot()) < want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	return b.mailer.snapshot()
}

func (b *planBuyer) mandatePath() string {
	return "/v1/agent-connections/" + b.key.ID + "/plan-mandate"
}

func (b *planBuyer) setMandate(maxPlan string) {
	b.t.Helper()
	rec := b.env.doAs(b.t, http.MethodPut, b.mandatePath(), map[string]any{"max_plan": maxPlan}, nil, b.env.key)
	var out api.AgentPlanMandateResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || !out.Active || string(out.MaxPlan) != maxPlan || out.MaxMonthlyPriceCents <= 0 {
		b.t.Fatalf("set mandate = %d %s", rec.Code, rec.Body)
	}
}

func (b *planBuyer) mandateActive() bool {
	b.t.Helper()
	rec := b.env.doAs(b.t, http.MethodGet, b.mandatePath(), nil, nil, b.env.key)
	var out api.AgentPlanMandateResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		b.t.Fatalf("read mandate = %d %s", rec.Code, rec.Body)
	}
	return out.Active
}

func (b *planBuyer) wantAsks(rec *httptest.ResponseRecorder) string {
	b.t.Helper()
	var problem api.Problem
	if rec.Code != http.StatusPreconditionRequired || json.Unmarshal(rec.Body.Bytes(), &problem) != nil ||
		problem.AgentApproval == nil || problem.AgentApproval.Category != api.AgentApprovalBilling {
		b.t.Fatalf("upgrade = %d %s; want 428 billing", rec.Code, rec.Body)
	}
	if b.provider.planChangeCalls != 0 {
		b.t.Fatal("an upgrade that asks reached the billing provider")
	}
	return problem.AgentApproval.ID
}

// Without a mandate a person approves the upgrade even when the agent's
// categories leave billing out, sees the price, and the approval allows it
// once.
func TestAgentPlanUpgradeAsksAPerson(t *testing.T) {
	b := newPlanBuyer(t, api.PlanHobby, "si_agent", []string{})
	id := b.wantAsks(b.upgrade("pro"))
	page, cookie, form := RenderAgentApprovalForTestAs(t, b.web, id, b.env.acct.Email)
	if body := page.Body.String(); !strings.Contains(body, "from the hobby plan to the pro plan: $30.00 a month") {
		t.Fatalf("review page does not state the upgrade and its price:\n%s", body)
	}
	if rec := DecideAgentApprovalForTest(t, b.web, id, cookie, form, "approve"); rec.Code != http.StatusOK {
		t.Fatalf("approve = %d %s", rec.Code, rec.Body)
	}
	// The approval is for pro, not for scale.
	b.wantAsks(b.upgrade("scale"))
	if rec := b.upgrade("pro"); rec.Code != http.StatusAccepted || b.provider.planChangeTarget != api.PlanPro {
		t.Fatalf("approved upgrade = %d %s (target %s)", rec.Code, rec.Body, b.provider.planChangeTarget)
	}
	if mails := b.mailer.snapshot(); len(mails) != 0 {
		t.Fatalf("an approved upgrade mailed the mandate notice: %+v", mails)
	}
}

// A mandate lets through upgrades up to its ceiling and mails the account;
// past the ceiling, or once expired, the agent asks.
func TestAgentPlanUpgradeWithinMandate(t *testing.T) {
	b := newPlanBuyer(t, api.PlanHobby, "si_agent", []string{api.AgentApprovalBilling})
	b.setMandate("pro")
	b.wantAsks(b.upgrade("scale"))
	if rec := b.upgrade("pro"); rec.Code != http.StatusAccepted || b.provider.planChangeTarget != api.PlanPro {
		t.Fatalf("upgrade within the mandate = %d %s", rec.Code, rec.Body)
	}
	mails := b.waitForMails(1)
	if len(mails) != 1 || !strings.Contains(mails[0].TextBody, "$30.00 a month before tax") || !strings.Contains(mails[0].TextBody, "gregale billing plan hobby") {
		t.Fatalf("mandate notice = %+v", mails)
	}
}

func TestAgentPlanUpgradeDeclinedChargeSendsNoNotice(t *testing.T) {
	b := newPlanBuyer(t, api.PlanHobby, "si_agent", nil)
	b.setMandate("pro")
	b.provider.planChangeErr = billing.ErrPaymentDeclined
	if rec := b.upgrade("pro"); rec.Code != http.StatusPaymentRequired {
		t.Fatalf("declined upgrade = %d %s; want 402", rec.Code, rec.Body)
	}
	time.Sleep(50 * time.Millisecond)
	if mails := b.mailer.snapshot(); len(mails) != 0 {
		t.Fatalf("a declined upgrade mailed %+v", mails)
	}
}

// Every upgrade is charged, so the second one a moment later mails its own
// price too.
func TestAgentPlanUpgradeMailsEachUpgrade(t *testing.T) {
	b := newPlanBuyer(t, api.PlanHobby, "si_agent", nil)
	b.setMandate("scale")
	for _, plan := range []string{"pro", "scale"} {
		if rec := b.upgrade(plan); rec.Code != http.StatusAccepted {
			t.Fatalf("upgrade to %s = %d %s", plan, rec.Code, rec.Body)
		}
	}
	mails := b.waitForMails(2)
	if len(mails) != 2 {
		t.Fatalf("two charged upgrades mailed %d notices: %+v", len(mails), mails)
	}
	if both := mails[0].TextBody + mails[1].TextBody; !strings.Contains(both, "$30.00 a month") || !strings.Contains(both, planMonthlyPrice(api.PlanScale)+" a month") {
		t.Fatalf("the notices do not state both prices: %+v", mails)
	}
}

// Repeating an accepted upgrade with its Idempotency-Key answers what the
// first request got even after the plan changed, and a request that waited for
// a person runs with the same key once they approve.
func TestAgentPlanUpgradeRetriesWithTheSameKey(t *testing.T) {
	b := newPlanBuyer(t, api.PlanHobby, "si_agent", nil)
	const key = "upgrade-once"
	id := b.wantAsks(b.upgradeWithKey("pro", key))
	_, cookie, form := RenderAgentApprovalForTestAs(t, b.web, id, b.env.acct.Email)
	if rec := DecideAgentApprovalForTest(t, b.web, id, cookie, form, "approve"); rec.Code != http.StatusOK {
		t.Fatalf("approve = %d %s", rec.Code, rec.Body)
	}
	first := b.upgradeWithKey("pro", key)
	if first.Code != http.StatusAccepted {
		t.Fatalf("approved upgrade with the key that asked = %d %s", first.Code, first.Body)
	}
	for _, plan := range []api.Plan{api.PlanHobby, api.PlanPro} {
		// Before and after the provider's webhook moves the account.
		if err := b.env.store.UpdateAccountPlan(t.Context(), b.env.acct.ID, plan); err != nil {
			t.Fatal(err)
		}
		again := b.upgradeWithKey("pro", key)
		if again.Code != http.StatusAccepted || again.Body.String() != first.Body.String() {
			t.Fatalf("retry on %s = %d %s; want the first answer", plan, again.Code, again.Body)
		}
	}
	if b.provider.planChangeCalls != 1 {
		t.Fatalf("the provider was asked %d times, want once", b.provider.planChangeCalls)
	}
}

// portalProvider also mints signed-in customer portal sessions.
type portalProvider struct {
	*fakeBillingProvider
	sessions int
}

func (p *portalProvider) CreateCustomerPortalSession(context.Context, state.Account, string) (string, error) {
	p.sessions++
	return "https://polar.example/portal/session", nil
}

// A portal link is a signed-in session that can cancel the subscription, so an
// agent whose upgrade fails gets told to ask a person instead; the person's own
// request still gets the link.
func TestAgentPlanUpgradeNeverReturnsABillingPortal(t *testing.T) {
	for name, failure := range map[string]error{
		"declined":       billing.ErrPaymentDeclined,
		"authentication": billing.ErrPaymentAuthenticationRequired,
		"other":          errors.New("provider unavailable"),
	} {
		t.Run(name, func(t *testing.T) {
			b := newPlanBuyer(t, api.PlanHobby, "si_agent", nil)
			provider := &portalProvider{fakeBillingProvider: b.provider}
			b.srv.WithBillingProvider(provider)
			if err := b.env.store.UpdateAccountProviderCustomerID(t.Context(), b.env.acct.ID, "cus_agent"); err != nil {
				t.Fatal(err)
			}
			b.setMandate("pro")
			b.provider.planChangeErr = failure
			rec := b.upgrade("pro")
			var problem api.Problem
			if rec.Code != http.StatusPaymentRequired || json.Unmarshal(rec.Body.Bytes(), &problem) != nil {
				t.Fatalf("failed upgrade = %d %s; want 402", rec.Code, rec.Body)
			}
			if problem.BillingPortalURL != "" || provider.sessions != 0 || !strings.Contains(problem.Hint, "gregale billing portal") {
				t.Fatalf("agent's refusal = %s with %d portal sessions; want none and a hint for its person", rec.Body, provider.sessions)
			}
			rec = b.env.doAs(t, http.MethodPatch, "/v1/account/plan", map[string]string{"plan": "pro"}, nil, b.env.key)
			problem = api.Problem{}
			if json.Unmarshal(rec.Body.Bytes(), &problem) != nil || problem.BillingPortalURL != "https://polar.example/portal/session" {
				t.Fatalf("person's refusal = %d %s; want the portal link", rec.Code, rec.Body)
			}
		})
	}
}

// Without a subscription or a checkout the fallback is the portal too.
func TestAgentPlanUpgradeWithoutCheckoutReturnsNoPortal(t *testing.T) {
	b := newPlanBuyer(t, api.PlanFree, "", nil)
	b.setMandate("hobby")
	rec := b.upgrade("hobby")
	var problem api.Problem
	if rec.Code != http.StatusPaymentRequired || json.Unmarshal(rec.Body.Bytes(), &problem) != nil || problem.BillingPortalURL != "" || problem.Hint == "" {
		t.Fatalf("upgrade with no checkout = %d %s; want 402 without a portal link", rec.Code, rec.Body)
	}
}

// A first paid plan still needs a checkout, which the agent hands over.
func TestAgentPlanUpgradeWithoutSubscriptionReturnsCheckout(t *testing.T) {
	b := newPlanBuyer(t, api.PlanFree, "", nil)
	b.provider.txnID, b.provider.checkoutURL = "txn_1", "https://pay.example/checkout"
	b.setMandate("hobby")
	rec := b.upgrade("hobby")
	var problem api.Problem
	if rec.Code != http.StatusPaymentRequired || json.Unmarshal(rec.Body.Bytes(), &problem) != nil || problem.CheckoutURL != b.provider.checkoutURL {
		t.Fatalf("first upgrade = %d %s; want 402 with the checkout", rec.Code, rec.Body)
	}
}

func TestAgentPlanUpgradeRefusals(t *testing.T) {
	b := newPlanBuyer(t, api.PlanPro, "si_agent", nil)
	for _, tc := range []struct {
		name, key, method, path string
		body                    any
		want                    int
	}{
		{"downgrade", b.agent, http.MethodPost, planUpgradePath, map[string]string{"plan": "hobby"}, http.StatusConflict},
		{"same plan", b.agent, http.MethodPost, planUpgradePath, map[string]string{"plan": "pro"}, http.StatusConflict},
		{"free", b.agent, http.MethodPost, planUpgradePath, map[string]string{"plan": "free"}, http.StatusBadRequest},
		{"a person's key", b.env.key, http.MethodPost, planUpgradePath, map[string]string{"plan": "scale"}, http.StatusForbidden},
		{"agent sets its mandate", b.agent, http.MethodPut, b.mandatePath(), map[string]any{"max_plan": "scale"}, http.StatusForbidden},
		{"agent clears its mandate", b.agent, http.MethodDelete, b.mandatePath(), nil, http.StatusForbidden},
		{"ceiling not above the plan", b.env.key, http.MethodPut, b.mandatePath(), map[string]any{"max_plan": "pro"}, http.StatusBadRequest},
		{"too long", b.env.key, http.MethodPut, b.mandatePath(), map[string]any{"max_plan": "scale", "expires_in_days": api.AgentPlanMandateMaxDays + 1}, http.StatusBadRequest},
		{"no lifetime", b.env.key, http.MethodPut, b.mandatePath(), map[string]any{"max_plan": "scale", "expires_in_days": 0}, http.StatusBadRequest},
		{"unknown connection", b.env.key, http.MethodPut, "/v1/agent-connections/00000000-0000-0000-0000-000000000000/plan-mandate", map[string]any{"max_plan": "scale"}, http.StatusNotFound},
	} {
		if rec := b.env.doAs(t, tc.method, tc.path, tc.body, nil, tc.key); rec.Code != tc.want {
			t.Errorf("%s = %d %s; want %d", tc.name, rec.Code, rec.Body, tc.want)
		}
	}
	if b.provider.planChangeCalls != 0 || b.mandateActive() {
		t.Fatal("a refused request changed the plan or set a mandate")
	}
}

// An agent that acts in a company organization can neither buy nor hold a
// mandate: only a person changes an organization's plan.
func TestAgentPlanUpgradeRefusesOrganizationAgents(t *testing.T) {
	b := newPlanBuyer(t, api.PlanHobby, "si_agent", nil)
	org, err := b.env.store.CreateOrg(t.Context(), state.Org{Slug: "acme-buyers", Name: "Acme", Plan: api.PlanHobby, Status: state.OrgStatusActive})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.env.store.AddOrgMember(t.Context(), org.ID, b.env.acct.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	plaintext, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := b.env.store.CreateOrgAPIKey(t.Context(), org.ID, b.env.acct.ID, hash, "org-buyer", []string{api.ScopeAgent, api.ScopeAppsRead}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := b.env.doAs(t, http.MethodPost, planUpgradePath, map[string]string{"plan": "pro"}, nil, plaintext)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), api.CodeOrgKeyPersonRequired) {
		t.Errorf("organization agent's upgrade = %d %s; want 403 %s", rec.Code, rec.Body, api.CodeOrgKeyPersonRequired)
	}
	rec = b.env.doAs(t, http.MethodPut, "/v1/agent-connections/"+key.ID+"/plan-mandate", map[string]any{"max_plan": "pro"}, nil, b.env.key)
	if rec.Code != http.StatusConflict && rec.Code != http.StatusNotFound {
		t.Errorf("mandate for an organization agent = %d %s; want refused", rec.Code, rec.Body)
	}
	if b.provider.planChangeCalls != 0 {
		t.Fatal("an organization agent reached the billing provider")
	}
}

// A person who lowers or cancels the plan ends the mandate, so the agent
// cannot buy the plan straight back.
func TestLoweringThePlanEndsMandates(t *testing.T) {
	for name, lower := range map[string]func(b *planBuyer) *httptest.ResponseRecorder{
		"downgrade": func(b *planBuyer) *httptest.ResponseRecorder {
			return b.env.doAs(b.t, http.MethodPatch, "/v1/account/plan", map[string]string{"plan": "free"}, nil, b.env.key)
		},
		"cancel": func(b *planBuyer) *httptest.ResponseRecorder {
			return b.env.doAs(b.t, http.MethodPost, "/v1/billing/cancel", nil, nil, b.env.key)
		},
		"dashboard": func(b *planBuyer) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			if flag, ok := b.srv.dashboardScheduleDowngrade(b.t.Context(), b.subscribedAccount(), api.PlanFree); !ok || flag != "downgrade_scheduled" {
				b.t.Fatalf("dashboard downgrade = %q, %v", flag, ok)
			}
			return rec
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newPlanBuyer(t, api.PlanHobby, "si_agent", nil)
			b.setMandate("scale")
			if rec := lower(b); rec.Code/100 != 2 {
				t.Fatalf("%s = %d %s", name, rec.Code, rec.Body)
			}
			if b.mandateActive() {
				t.Fatal("the mandate outlived the change")
			}
			b.provider.planChangeCalls = 0
			b.wantAsks(b.upgrade("pro"))
		})
	}
}

// A project apply over one app's cron limit is offered the plan whose per-app
// limit admits it, not one whose account limit does.
func TestProjectCronQuotaOffersThePlanThatFits(t *testing.T) {
	hobby := api.MustLimitsFor(api.PlanHobby)
	perApp := api.MustLimitsFor(api.PlanPro).CronLimitPerApp + 5
	for name, tc := range map[string]struct {
		quota state.QuotaError
		want  api.Plan
	}{
		"one workload": {state.QuotaError{Kind: state.QuotaErrorKindCrons, Scope: state.CronQuotaScopeApp, Limit: hobby.CronLimitPerApp, Observed: perApp}, api.PlanScale},
		"account":      {state.QuotaError{Kind: state.QuotaErrorKindCrons, Limit: hobby.CronLimitPerAccount, Observed: perApp}, api.PlanPro},
		"exactly full": {state.QuotaError{Kind: state.QuotaErrorKindCrons, Limit: hobby.CronLimitPerAccount, Observed: api.MustLimitsFor(api.PlanPro).CronLimitPerAccount}, api.PlanPro},
	} {
		if got := quotaProblem(api.PlanHobby, hobby, &tc.quota); got.PlanUpgrade == nil || got.PlanUpgrade.Plan != tc.want {
			t.Errorf("%s: offer = %+v, want %s", name, got.PlanUpgrade, tc.want)
		}
	}
}

func (b *planBuyer) subscribedAccount() state.Account {
	b.t.Helper()
	acct, err := b.env.store.AccountByID(b.t.Context(), b.env.acct.ID)
	if err != nil {
		b.t.Fatal(err)
	}
	return acct
}

// mandateKeeper cannot clear mandates.
type mandateKeeper struct{ MemStore *state.MemStore }

func (mandateKeeper) ClearAgentPlanMandates(context.Context, string) (int64, error) {
	return 0, errors.New("store unavailable")
}

// A downgrade in the dashboard that cannot end the mandates does not happen.
func TestDashboardDowngradeNeedsMandatesEnded(t *testing.T) {
	b := newPlanBuyer(t, api.PlanHobby, "si_agent", nil)
	b.setMandate("scale")
	acct := b.subscribedAccount()
	b.srv.store = statetest.NewMem(mandateKeeper{MemStore: b.env.store})
	if flag, ok := b.srv.dashboardScheduleDowngrade(t.Context(), acct, api.PlanFree); !ok || flag != "downgrade_failed" || b.provider.planChangeCalls != 0 {
		t.Fatalf("downgrade = %q, %v after %d provider calls; want downgrade_failed and none", flag, ok, b.provider.planChangeCalls)
	}
}

func TestAgentPlanPurchaseFlagOff(t *testing.T) {
	b := newPlanBuyer(t, api.PlanHobby, "si_agent", nil)
	b.setMandate("pro")
	b.srv.SeedPlatformFlag(platformflags.AgentPlanPurchase, platformflags.FromAccountList(true, false, nil))
	if rec := b.upgrade("pro"); rec.Code != http.StatusNotFound || b.provider.planChangeCalls != 0 {
		t.Fatalf("upgrade with the flag off = %d %s", rec.Code, rec.Body)
	}
}
