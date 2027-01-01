package agents_test

// adr: 20261227203000: an address becomes one customer when its link is used,
// and that customer gets only free runs until a card or the seller's approval.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const signedUp = "00000000-0000-0000-0000-0000000051a0"

// public opens the seller's page and adds a tenant for a new customer.
func public(t *testing.T, perDay int) (*agents.Store, *pgxpool.Pool) {
	t.Helper()
	s, pool := selling(t, 500, agents.PlanAgentSpec{})
	ctx := context.Background()
	if err := s.PutPublicPage(ctx, agents.PublicPage{AccountID: account, Slug: "acme", SignupPlanID: goldPlan, SignupsPerDay: perDay}); err != nil {
		t.Fatal(err)
	}
	addTenant(t, pool, signedUp)
	return s, pool
}

func addTenant(t *testing.T, pool *pgxpool.Pool, id string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO platform_tenants (id, account_id, status, external_ref) VALUES ('`+id+`', '`+account+`', 'active', 'agent-signup:`+id+`');
		INSERT INTO platform_tenant_plan_assignments (tenant_id, plan_id, effective_from) VALUES ('`+id+`', '`+goldPlan+`', now() - interval '1 hour')`); err != nil {
		t.Fatal(err)
	}
}

func mail(s *agents.Store, secret, address string) error {
	name, domain, _ := strings.Cut(address, "@")
	name, _, _ = strings.Cut(name, "+")
	_, err := s.CreateSignupLink(context.Background(), account, agents.SignupLink{Secret: secret, Email: address, Subject: address, Mailbox: name + "@" + domain, TTL: time.Minute})
	return err
}

func use(s *agents.Store, link, session, tenantID string) (agents.PageSession, error) {
	return s.UseSignupLink(context.Background(), link, agents.SignupSession{TenantID: tenantID, Secret: session, SellerName: "Acme",
		Scopes: []string{api.ScopePlatformTenantAgentsRead, api.ScopePlatformTenantAgentsRun, api.ScopePlatformTenantAgentsConnect}, TTL: time.Hour})
}

func TestPublicPageBelongsToOneSeller(t *testing.T) {
	s, pool := public(t, 50)
	ctx := context.Background()
	const otherPlan = "00000000-0000-0000-0000-0000000051b0"
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenant_plans (id, account_id) VALUES ($1, $2)`, otherPlan, other); err != nil {
		t.Fatal(err)
	}
	page := agents.PublicPage{AccountID: other, Slug: "acme", SignupPlanID: otherPlan, SignupsPerDay: 1}
	if err := s.PutPublicPage(ctx, page); !errors.Is(err, agents.ErrPublicPageSlugTaken) {
		t.Fatalf("a taken name: %v", err)
	}
	page.Slug, page.SignupPlanID = "globex", goldPlan
	if err := s.PutPublicPage(ctx, page); !errors.Is(err, agents.ErrPublicPagePlan) {
		t.Fatalf("another account's plan: %v", err)
	}
	got, err := s.PublicPageBySlug(ctx, "acme")
	if err != nil || got.AccountID != account || got.SignupPlanID != goldPlan || got.SignupsPerDay != 50 {
		t.Fatalf("page %+v, %v", got, err)
	}
	if _, err := s.PublicPageBySlug(ctx, "globex"); !errors.Is(err, agents.ErrPublicPageNotFound) {
		t.Fatalf("a page nobody has: %v", err)
	}
	// Deleting the plan closes the page instead of failing or listing nothing's agents.
	if _, err := pool.Exec(ctx, `DELETE FROM platform_tenant_plans WHERE id = $1`, goldPlan); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PublicPage(ctx, account); err != nil || got.SignupPlanID != "" {
		t.Fatalf("after the plan went: %+v, %v", got, err)
	}
	if err := mail(s, "late", "new@example.com"); !errors.Is(err, agents.ErrSignupsClosed) {
		t.Fatalf("a sign-up without a plan: %v", err)
	}
}

func TestSignupLinkMakesOneCustomer(t *testing.T) {
	s, pool := public(t, 50)
	ctx := context.Background()
	if err := mail(s, "first", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := mail(s, "second", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	first, err := s.PendingSignup(ctx, "first")
	if err != nil || first.TenantID != "" || first.PlanID != goldPlan || first.Email != "ada@example.com" || first.AccountID != account {
		t.Fatalf("pending %+v, %v", first, err)
	}
	if second, err := s.PendingSignup(ctx, "second"); err != nil || second.TenantRef != first.TenantRef {
		t.Fatalf("two links of one address name tenants %q and %q, %v", first.TenantRef, second.TenantRef, err)
	}
	// A tenant that is not the account's own never becomes the customer, and
	// the link stays good.
	if _, err := use(s, "first", "stolen", foreign); !errors.Is(err, agents.ErrTenantNotFound) {
		t.Fatalf("another account's tenant: %v", err)
	}
	var wg sync.WaitGroup
	opened := make([]error, 8)
	for i := range opened {
		wg.Go(func() { _, opened[i] = use(s, "first", fmt.Sprintf("browser-%d", i), signedUp) })
	}
	wg.Wait()
	won := 0
	for _, err := range opened {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, agents.ErrSignupLink):
			t.Fatal(err)
		}
	}
	if won != 1 {
		t.Fatalf("the link signed in %d browsers", won)
	}
	// The next link signs in to the same customer, whatever tenant is offered.
	if p, err := s.PendingSignup(ctx, "second"); err != nil || p.TenantID != signedUp {
		t.Fatalf("a known address: %+v, %v", p, err)
	}
	session, err := use(s, "second", "phone", neighbor)
	if err != nil || session.TenantID != signedUp || session.SellerName != "Acme" || len(session.Scopes) != 3 {
		t.Fatalf("session %+v, %v", session, err)
	}
	if standing, err := s.CustomerStanding(ctx, account, signedUp); err != nil || standing != agents.StandingTrial {
		t.Fatalf("standing %q, %v", standing, err)
	}

	// Closing the page keeps its customers' way in.
	if err := s.ClosePublicPage(ctx, account); err != nil {
		t.Fatal(err)
	}
	if err := mail(s, "third", "ada@example.com"); err != nil {
		t.Fatalf("a customer of a closed page: %v", err)
	}
	if err := mail(s, "eve", "eve@example.com"); !errors.Is(err, agents.ErrSignupsClosed) {
		t.Fatalf("a stranger on a closed page: %v", err)
	}
	// A suspended customer gets no link, and one already sent does nothing.
	if _, err := pool.Exec(ctx, `UPDATE platform_tenants SET status = 'suspended' WHERE id = $1`, signedUp); err != nil {
		t.Fatal(err)
	}
	if err := mail(s, "fourth", "ada@example.com"); !errors.Is(err, agents.ErrTenantInactive) {
		t.Fatalf("a link for a suspended customer: %v", err)
	}
	if _, err := use(s, "third", "laptop", ""); !errors.Is(err, agents.ErrTenantInactive) {
		t.Fatalf("a suspended customer signed in: %v", err)
	}
}

func TestSignupLinkExpires(t *testing.T) {
	s, pool := public(t, 50)
	if err := mail(s, "old", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE agent_signup_links SET expires_at = now()`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PendingSignup(context.Background(), "old"); !errors.Is(err, agents.ErrSignupLink) {
		t.Fatalf("an expired link: %v", err)
	}
	if _, err := use(s, "old", "browser", signedUp); !errors.Is(err, agents.ErrSignupLink) {
		t.Fatalf("an expired link signed in: %v", err)
	}
}

func TestSignupLimits(t *testing.T) {
	s, pool := public(t, 1)
	ctx := context.Background()
	for i := range api.AgentSignupMailsPerAddressPerDay {
		if err := mail(s, fmt.Sprintf("ada-%d", i), "ada@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	if err := mail(s, "ada-more", "ada@example.com"); !errors.Is(err, agents.ErrSignupMailLimit) {
		t.Fatalf("one address's emails: %v", err)
	}
	if err := mail(s, "bob", "bob@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := use(s, "ada-0", "browser", signedUp); err != nil {
		t.Fatal(err)
	}
	// The day's one new customer is taken: bob's link waits for tomorrow.
	if _, err := s.PendingSignup(ctx, "bob"); !errors.Is(err, agents.ErrSignupsDayFull) {
		t.Fatalf("a second customer today: %v", err)
	}
	if _, err := use(s, "bob", "other-browser", neighbor); !errors.Is(err, agents.ErrSignupsDayFull) {
		t.Fatalf("a second customer signed up today: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_customer_logins SET created_at = now() - interval '1 day'`); err != nil {
		t.Fatal(err)
	}
	if _, err := use(s, "bob", "other-browser", neighbor); err != nil {
		t.Fatalf("the next day: %v", err)
	}

	// Strangers can use up the seller's emails, but not its customers'.
	if _, err := pool.Exec(ctx, `UPDATE agent_customer_logins SET created_at = now() - interval '1 day';
		DELETE FROM agent_signup_links;
		INSERT INTO agent_signup_links (account_id, email, subject_sha256, mailbox_sha256, new_customer, emailed, link_sha256, expires_at)
		SELECT '`+account+`', 'x@example.com', encode(sha256(('s'||n)::bytea), 'hex'), encode(sha256(('s'||n)::bytea), 'hex'), true, true, encode(sha256(('l'||n)::bytea), 'hex'), now()
		FROM generate_series(1, `+fmt.Sprint(api.AgentSignupMailsPerSellerPerDay)+`) n`); err != nil {
		t.Fatal(err)
	}
	if err := mail(s, "carol", "carol@example.com"); !errors.Is(err, agents.ErrSignupMailLimit) {
		t.Fatalf("the seller's emails: %v", err)
	}
	// An address the seller's Auth app vouches for needs no email.
	if _, err := s.CreateSignupLink(ctx, account, agents.SignupLink{Secret: "vouched", Email: "carol@example.com", Subject: "carol@example.com", Mailbox: "carol@example.com", TTL: time.Minute, Vouched: true}); err != nil {
		t.Fatalf("a vouched address: %v", err)
	}
	if err := mail(s, "ada-again", "ada@example.com"); err != nil {
		t.Fatalf("a customer after strangers used the emails: %v", err)
	}
}

func TestTrialCustomerStartsOnlyFreeRuns(t *testing.T) {
	s, _ := public(t, 50)
	ctx := context.Background()
	spec := startable(500)
	spec.TrialRuns = 1
	if _, _, err := s.PutOffer(ctx, account, "triage", spec, 5); err != nil {
		t.Fatal(err)
	}
	if err := mail(s, "link", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := use(s, "link", "browser", signedUp); err != nil {
		t.Fatal(err)
	}
	if _, _, err := start(s, signedUp, "free"); err != nil {
		t.Fatalf("the free run: %v", err)
	}
	if _, _, err := start(s, signedUp, "paid"); !errors.Is(err, agents.ErrCustomerPaymentRequired) {
		t.Fatalf("a paid run on trial: %v", err)
	}
	// The seller's own customers have no such check.
	for _, key := range []string{"free", "paid"} {
		if _, _, err := start(s, neighbor, key); err != nil {
			t.Fatalf("a customer the seller created, %s: %v", key, err)
		}
	}
	if err := s.SetCustomerStanding(ctx, account, neighbor, agents.StandingHeld); !errors.Is(err, agents.ErrTenantNotFound) {
		t.Fatalf("held a customer who did not sign up: %v", err)
	}
	if err := s.SetCustomerStanding(ctx, account, foreign, agents.StandingApproved); !errors.Is(err, agents.ErrTenantNotFound) {
		t.Fatalf("approved another account's tenant: %v", err)
	}
	for _, standing := range []string{agents.StandingApproved, agents.StandingCard} {
		if err := s.SetCustomerStanding(ctx, account, signedUp, standing); err != nil {
			t.Fatal(err)
		}
		if _, _, err := start(s, signedUp, standing); err != nil {
			t.Fatalf("a paid run with standing %s: %v", standing, err)
		}
	}
	// A card does not lift the seller's hold.
	if err := s.SetCustomerStanding(ctx, account, signedUp, agents.StandingHeld); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteCustomerCard(ctx, account, signedUp, "cus_Ada1"); !errors.Is(err, agents.ErrTenantNotFound) {
		t.Fatalf("a held customer's card: %v", err)
	}
	if _, _, err := start(s, signedUp, "again"); !errors.Is(err, agents.ErrCustomerPaymentRequired) {
		t.Fatalf("a held customer's paid run: %v", err)
	}
}

func TestSavedCardOpensPaidRuns(t *testing.T) {
	s, pool := public(t, 50)
	ctx := context.Background()
	if _, err := s.CustomerCard(ctx, account, tenant); !errors.Is(err, agents.ErrTenantNotFound) {
		t.Fatalf("the card of a customer the seller created: %v", err)
	}
	if err := mail(s, "link", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := use(s, "link", "browser", signedUp); err != nil {
		t.Fatal(err)
	}
	if card, err := s.CustomerCard(ctx, account, signedUp); err != nil || card.StripeCustomer != "" || card.Standing != agents.StandingTrial {
		t.Fatalf("before: %+v, %v", card, err)
	}
	if err := s.SetStripeCustomer(ctx, account, signedUp, "cus_Ada1"); err != nil {
		t.Fatal(err)
	}
	// Asking to save a card is not saving one.
	if _, _, err := start(s, signedUp, "early"); !errors.Is(err, agents.ErrCustomerPaymentRequired) {
		t.Fatalf("a paid run before the card: %v", err)
	}
	if err := s.CompleteCustomerCard(ctx, other, signedUp, "cus_Ada1"); !errors.Is(err, agents.ErrTenantNotFound) {
		t.Fatalf("another account's completion: %v", err)
	}
	if err := s.CompleteCustomerCard(ctx, account, signedUp, "cus_Ada1"); err != nil {
		t.Fatal(err)
	}
	var ref string
	if err := pool.QueryRow(ctx, `SELECT external_ref FROM platform_tenants WHERE id = $1`, signedUp).Scan(&ref); err != nil || ref != "cus_Ada1" {
		t.Fatalf("statements bill %q, %v", ref, err)
	}
	if card, err := s.CustomerCard(ctx, account, signedUp); err != nil || card.StripeCustomer != "cus_Ada1" || card.Standing != agents.StandingCard {
		t.Fatalf("after: %+v, %v", card, err)
	}
	if _, _, err := start(s, signedUp, "paid"); err != nil {
		t.Fatalf("a paid run with a card: %v", err)
	}
	// A completion that fails changes nothing: no card standing without a
	// customer to bill.
	if err := mail(s, "bob", "bob@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := use(s, "bob", "browser-2", neighbor); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE platform_tenants SET status = 'suspended' WHERE id = $1`, neighbor); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteCustomerCard(ctx, account, neighbor, "cus_Bob1"); !errors.Is(err, agents.ErrTenantNotFound) {
		t.Fatalf("a suspended customer's card: %v", err)
	}
	if standing, err := s.CustomerStanding(ctx, account, neighbor); err != nil || standing != agents.StandingTrial {
		t.Fatalf("a suspended customer's standing: %q, %v", standing, err)
	}
}

// A tag may be somebody else's mailbox, so it never signs in as the customer;
// it may be the customer's too, so it gets no second round of free runs.
func TestOneMailboxIsOneCustomer(t *testing.T) {
	s, _ := public(t, 50)
	ctx := context.Background()
	for secret, address := range map[string]string{"plain": "ada@example.com", "tagged": "ada+2@example.com"} {
		if err := mail(s, secret, address); err != nil {
			t.Fatal(err)
		}
	}
	plain, err := s.PendingSignup(ctx, "plain")
	if err != nil {
		t.Fatal(err)
	}
	if tagged, err := s.PendingSignup(ctx, "tagged"); err != nil || tagged.TenantRef != plain.TenantRef {
		t.Fatalf("one mailbox names tenants %q and %q, %v", plain.TenantRef, tagged.TenantRef, err)
	}
	if _, err := use(s, "plain", "browser", signedUp); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PendingSignup(ctx, "tagged"); !errors.Is(err, agents.ErrSignupMailbox) {
		t.Fatalf("a second address of the mailbox: %v", err)
	}
	if _, err := use(s, "tagged", "other-browser", neighbor); !errors.Is(err, agents.ErrSignupMailbox) {
		t.Fatalf("a second address of the mailbox signed in: %v", err)
	}
}

// Anyone can ask for a customer's link, so the daily limit must not keep the
// customer out.
func TestMailLimitDoesNotLockCustomersOut(t *testing.T) {
	s, pool := public(t, 50)
	ctx := context.Background()
	if err := mail(s, "first", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := use(s, "first", "browser", signedUp); err != nil {
		t.Fatal(err)
	}
	for i := range api.AgentSignupMailsPerAddressPerDay - 1 {
		if err := mail(s, fmt.Sprintf("stranger-%d", i), "ada@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	if err := mail(s, "more", "ada@example.com"); !errors.Is(err, agents.ErrSignupMailLimit) {
		t.Fatalf("an email while the last one still works: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_signup_links SET expires_at = now()`); err != nil {
		t.Fatal(err)
	}
	if err := mail(s, "way-in", "ada@example.com"); err != nil {
		t.Fatalf("a customer without a usable link: %v", err)
	}
	if _, err := use(s, "way-in", "laptop", ""); err != nil {
		t.Fatal(err)
	}
}

func TestCardNeverReplacesTheSellersReference(t *testing.T) {
	s, pool := public(t, 50)
	ctx := context.Background()
	if err := mail(s, "link", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := use(s, "link", "browser", signedUp); err != nil {
		t.Fatal(err)
	}
	setRef := func(ref string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE platform_tenants SET external_ref = $2 WHERE id = $1`, signedUp, ref); err != nil {
			t.Fatal(err)
		}
	}
	setRef("crm-42")
	if card, err := s.CustomerCard(ctx, account, signedUp); err != nil || !card.OwnRef {
		t.Fatalf("a tenant with the seller's reference: %+v, %v", card, err)
	}
	if err := s.CompleteCustomerCard(ctx, account, signedUp, "cus_Ada1"); !errors.Is(err, agents.ErrTenantNotFound) {
		t.Fatalf("a card over the seller's reference: %v", err)
	}
	if standing, err := s.CustomerStanding(ctx, account, signedUp); err != nil || standing != agents.StandingTrial {
		t.Fatalf("standing %q, %v", standing, err)
	}

	// A new Stripe customer has no card: paid runs wait for one again.
	setRef("agent-signup:x")
	if err := s.CompleteCustomerCard(ctx, account, signedUp, "cus_Ada1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStripeCustomer(ctx, account, signedUp, "cus_Ada2"); err != nil {
		t.Fatal(err)
	}
	if card, err := s.CustomerCard(ctx, account, signedUp); err != nil || card != (agents.CustomerCard{Standing: agents.StandingTrial, TenantName: "Acme", StripeCustomer: "cus_Ada2"}) {
		t.Fatalf("after another Stripe account: %+v, %v", card, err)
	}
	if err := s.CompleteCustomerCard(ctx, account, signedUp, "cus_Ada2"); err != nil {
		t.Fatal(err)
	}
	if card, err := s.CustomerCard(ctx, account, signedUp); err != nil || card.Standing != agents.StandingCard || card.StripeCustomer != "cus_Ada2" {
		t.Fatalf("the new card: %+v, %v", card, err)
	}
}
