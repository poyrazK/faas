// adr: 520 — on-demand custom-domain TLS permission check.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func onDemandTLSFixture(t *testing.T) (*state.MemStore, *OnDemandTLSPolicy, *prometheus.Registry) {
	t.Helper()
	ctx := context.Background()
	s := state.NewMemStore()
	owner, err := s.CreateAccount(ctx, "tls-owner@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "tls-app", Type: state.AppTypeApp, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	for domain, verified := range map[string]bool{
		"shop.example.com":          true,
		"pending.example.com":       false,
		"*.tenants.example.net":     true,
		"*.unverified.example.org":  false,
		"exact.tenants.example.net": false,
	} {
		if _, err := s.CreateCustomDomain(ctx, domain, app.ID, "tok"); err != nil {
			t.Fatal(err)
		}
		if verified {
			if ok, err := s.MarkDomainVerifiedIfChallenge(ctx, domain, "tok"); err != nil || !ok {
				t.Fatalf("verify %s = %v, %v", domain, ok, err)
			}
		}
	}
	reg := prometheus.NewRegistry()
	p := NewOnDemandTLSPolicy(s, "gregale.dev", reg, nil)
	p.SetNow(func() time.Time { return time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC) })
	return s, p, reg
}

func TestOnDemandTLSPolicyDecide(t *testing.T) {
	_, p, _ := onDemandTLSFixture(t)
	for _, tc := range []struct {
		host     string
		allowed  bool
		decision string
	}{
		{"shop.example.com", true, OnDemandTLSAllowExact},
		{"SHOP.example.com.", true, OnDemandTLSAllowExact},
		{"pending.example.com", false, OnDemandTLSDenyUnverified},
		{"acme.tenants.example.net", true, OnDemandTLSAllowWildcard},
		{"deep.acme.tenants.example.net", true, OnDemandTLSAllowWildcard},
		// An unverified exact row shadows the verified wildcard above it.
		{"exact.tenants.example.net", false, OnDemandTLSDenyUnverified},
		{"tenants.example.net", false, OnDemandTLSDenyUnknown},
		{"a.unverified.example.org", false, OnDemandTLSDenyUnverified},
		{"unrelated.example.com", false, OnDemandTLSDenyUnknown},
		{"gregale.dev", false, OnDemandTLSDenyPlatform},
		{"a.b.gregale.dev", false, OnDemandTLSDenyPlatform},
		{"*.tenants.example.net", false, OnDemandTLSDenyInvalid},
		{"", false, OnDemandTLSDenyInvalid},
		{"bad_host.example.com", false, OnDemandTLSDenyInvalid},
		{"localhost", false, OnDemandTLSDenyInvalid},
	} {
		t.Run(tc.host, func(t *testing.T) {
			allowed, decision := p.Decide(context.Background(), tc.host)
			if allowed != tc.allowed || decision != tc.decision {
				t.Fatalf("Decide(%q) = %v, %q; want %v, %q", tc.host, allowed, decision, tc.allowed, tc.decision)
			}
		})
	}
}

// The plan is checked when a wildcard domain is created; after a downgrade
// to a plan without wildcard domains it must stop drawing new certificates.
// Exact domains are unaffected.
func TestOnDemandTLSPolicyWildcardFollowsOwnersPlan(t *testing.T) {
	s, p, _ := onDemandTLSFixture(t)
	ctx := context.Background()
	owner, err := s.AccountByEmail(ctx, "tls-owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAccountPlan(ctx, owner.ID, api.PlanFree); err != nil {
		t.Fatal(err)
	}
	if ok, decision := p.Decide(ctx, "new.tenants.example.net"); ok || decision != OnDemandTLSDenyPlan {
		t.Fatalf("wildcard host after downgrade = %v, %q; want deny %q", ok, decision, OnDemandTLSDenyPlan)
	}
	if ok, decision := p.Decide(ctx, "shop.example.com"); !ok {
		t.Fatalf("exact domain after downgrade refused: %s", decision)
	}
}

// A company wildcard follows the organization's plan, not the personal plan
// of the member who created its app (bug hunt 2026-10-28 B37).
func TestOnDemandTLSPolicyCompanyWildcardFollowsTheOrganizationsPlan(t *testing.T) {
	ctx := context.Background()
	s := state.NewMemStore()
	member, err := s.CreateAccount(ctx, "company-member@example.com", api.PlanFree)
	if err != nil {
		t.Fatal(err)
	}
	// A Free organization owns its resources from the start; it then upgrades.
	org, err := s.CreateOrg(ctx, state.Org{Slug: "acme-tls", Name: "Acme", Plan: api.PlanFree})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateOrgPlan(ctx, org.ID, api.PlanPro); err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: member.ID, OrgID: org.ID, Slug: "acme-tls-app", Type: state.AppTypeApp, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCustomDomain(ctx, "*.acme.example.net", app.ID, "tok"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkDomainVerifiedIfChallenge(ctx, "*.acme.example.net", "tok"); err != nil || !ok {
		t.Fatalf("verify wildcard = %v, %v", ok, err)
	}
	p := NewOnDemandTLSPolicy(s, "gregale.dev", prometheus.NewRegistry(), nil)
	p.SetNow(func() time.Time { return time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC) })
	if ok, decision := p.Decide(ctx, "shop.acme.example.net"); !ok {
		t.Fatalf("a Pro organization's wildcard refused for its creator's Free plan: %s", decision)
	}
}

func TestOnDemandTLSPolicyWildcardBudgetSparesKnownHosts(t *testing.T) {
	_, p, _ := onDemandTLSFixture(t)
	ctx := context.Background()
	limit := api.OnDemandTLSRegisteredDomainNewHostsPerWeek
	for i := 0; i < limit; i++ {
		if ok, decision := p.Decide(ctx, fmt.Sprintf("t%d.tenants.example.net", i)); !ok {
			t.Fatalf("host %d within budget refused: %s", i, decision)
		}
	}
	if ok, decision := p.Decide(ctx, "one-too-many.tenants.example.net"); ok || decision != OnDemandTLSDenyBudget {
		t.Fatalf("host past budget = %v, %q; want deny %q", ok, decision, OnDemandTLSDenyBudget)
	}
	// The edge asks again on reload and renewal; those must keep working.
	if ok, decision := p.Decide(ctx, "t0.tenants.example.net"); !ok {
		t.Fatalf("known host refused after budget exhausted: %s", decision)
	}
}

// An exact claim past its verification deadline reserves nothing: it must not
// keep denying the certificate of the verified wildcard above it, which
// routing already serves (ADR-167).
func TestOnDemandTLSPolicyExpiredExactClaimFallsThroughToWildcard(t *testing.T) {
	_, p, _ := onDemandTLSFixture(t)
	p.SetNow(func() time.Time { return time.Now().Add(8 * 24 * time.Hour) })
	for _, tc := range []struct {
		host     string
		allowed  bool
		decision string
	}{
		{"exact.tenants.example.net", true, OnDemandTLSAllowWildcard},
		{"pending.example.com", false, OnDemandTLSDenyUnknown},
		{"shop.example.com", true, OnDemandTLSAllowExact},
	} {
		if allowed, decision := p.Decide(context.Background(), tc.host); allowed != tc.allowed || decision != tc.decision {
			t.Errorf("Decide(%q) after the claim expired = %v, %q; want %v, %q", tc.host, allowed, decision, tc.allowed, tc.decision)
		}
	}
}

type failingTLSStore struct{ *state.MemStore }

func (failingTLSStore) DomainByName(context.Context, string) (state.CustomDomain, error) {
	return state.CustomDomain{}, errors.New("db down")
}

func TestOnDemandTLSPolicyFailsClosedOnStoreError(t *testing.T) {
	p := NewOnDemandTLSPolicy(failingTLSStore{state.NewMemStore()}, "gregale.dev", nil, nil)
	if ok, decision := p.Decide(context.Background(), "shop.example.com"); ok || decision != OnDemandTLSDenyError {
		t.Fatalf("store error = %v, %q; want deny %q", ok, decision, OnDemandTLSDenyError)
	}
	nilStore := NewOnDemandTLSPolicy(nil, "", nil, nil)
	if ok, decision := nilStore.Decide(context.Background(), "shop.example.com"); ok || decision != OnDemandTLSDenyError {
		t.Fatalf("nil store = %v, %q; want deny %q", ok, decision, OnDemandTLSDenyError)
	}
}

func TestOnDemandTLSAskHandler(t *testing.T) {
	_, p, reg := onDemandTLSFixture(t)
	h := p.Handler()
	for _, tc := range []struct {
		name   string
		method string
		remote string
		domain string
		want   int
	}{
		{"allowed", http.MethodGet, "127.0.0.1:41000", "shop.example.com", http.StatusOK},
		{"allowed ipv6 loopback", http.MethodGet, "[::1]:41000", "shop.example.com", http.StatusOK},
		{"denied", http.MethodGet, "127.0.0.1:41000", "unrelated.example.com", http.StatusForbidden},
		{"non-loopback peer", http.MethodGet, "203.0.113.7:41000", "shop.example.com", http.StatusForbidden},
		{"wrong method", http.MethodPost, "127.0.0.1:41000", "shop.example.com", http.StatusMethodNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, OnDemandTLSAskPath+"?domain="+url.QueryEscape(tc.domain), nil)
			req.RemoteAddr = tc.remote
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
	if got := testutil.ToFloat64(p.decisions.WithLabelValues(OnDemandTLSAllowExact)); got != 2 {
		t.Fatalf("allow_exact counter = %v, want 2", got)
	}
	if n, err := testutil.GatherAndCount(reg, "gateway_tls_on_demand_ask_total"); err != nil || n == 0 {
		t.Fatalf("gateway_tls_on_demand_ask_total not registered: n=%d err=%v", n, err)
	}
}

// Random server names on an internet-facing 443 must not become unbounded
// store lookups: the lookup budget refuses past its burst and refills.
func TestOnDemandTLSPolicyLookupBudget(t *testing.T) {
	_, p, _ := onDemandTLSFixture(t)
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	p.SetNow(func() time.Time { return now })
	ctx := context.Background()
	for i := 0; i < api.OnDemandTLSAskLookupBurst; i++ {
		if _, decision := p.Decide(ctx, fmt.Sprintf("scan-%d.example.org", i)); decision != OnDemandTLSDenyUnknown {
			t.Fatalf("lookup %d within burst = %q, want %q", i, decision, OnDemandTLSDenyUnknown)
		}
	}
	if ok, decision := p.Decide(ctx, "overflow.example.org"); ok || decision != OnDemandTLSDenyOverload {
		t.Fatalf("lookup past burst = %v, %q; want deny %q", ok, decision, OnDemandTLSDenyOverload)
	}
	now = now.Add(time.Second)
	if ok, decision := p.Decide(ctx, "overflow.example.org"); ok || decision != OnDemandTLSDenyUnknown {
		t.Fatalf("lookup after refill = %v, %q, want an authoritative unknown denial", ok, decision)
	}
}

// The lookup bucket is shared by every server name a client can send. A
// flood of random names used to deny a real domain its renewal or its
// certificate load after an edge reload. A host the policy recently allowed
// now skips the bucket, and its lookup stays authoritative.
func TestOnDemandTLSPolicyLookupBudgetSparesKnownHosts(t *testing.T) {
	s, p, _ := onDemandTLSFixture(t)
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	p.SetNow(func() time.Time { return now })
	ctx := context.Background()
	for _, host := range []string{"shop.example.com", "a.tenants.example.net"} {
		if ok, decision := p.Decide(ctx, host); !ok {
			t.Fatalf("first ask for %s = %q, want allow", host, decision)
		}
	}
	for i := 0; i < api.OnDemandTLSAskLookupBurst; i++ {
		p.Decide(ctx, fmt.Sprintf("flood-%d.example.org", i))
	}
	if _, decision := p.Decide(ctx, "new.example.com"); decision != OnDemandTLSDenyOverload {
		t.Fatalf("unknown host during the flood = %q, want %q", decision, OnDemandTLSDenyOverload)
	}
	for _, host := range []string{"shop.example.com", "a.tenants.example.net"} {
		if ok, decision := p.Decide(ctx, host); !ok {
			t.Fatalf("known host %s during the flood = %q, want allow", host, decision)
		}
	}
	if err := s.DeleteCustomDomain(ctx, "shop.example.com"); err != nil {
		t.Fatal(err)
	}
	if ok, decision := p.Decide(ctx, "shop.example.com"); ok || decision != OnDemandTLSDenyUnknown {
		t.Fatalf("known host after its domain was deleted = %v, %q; want deny %q", ok, decision, OnDemandTLSDenyUnknown)
	}
	now = now.Add(time.Duration(api.OnDemandTLSAskKnownHostSeconds)*time.Second + time.Second)
	for i := 0; i < api.OnDemandTLSAskLookupBurst; i++ {
		p.Decide(ctx, fmt.Sprintf("flood-again-%d.example.org", i))
	}
	if allowed, decision := p.Decide(ctx, "a.tenants.example.net"); !allowed {
		t.Fatalf("durable host after its recent-host cache expired, bucket drained = %q, want allow", decision)
	}
}

func TestOnDemandTLSPolicyNegativeCache(t *testing.T) {
	s, p, _ := onDemandTLSFixture(t)
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	p.SetNow(func() time.Time { return now })
	ctx := context.Background()
	if _, decision := p.Decide(ctx, "late.example.com"); decision != OnDemandTLSDenyUnknown {
		t.Fatalf("unknown host = %q", decision)
	}
	if _, err := s.CreateCustomDomain(ctx, "late.example.com", "app-1", "tok"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkDomainVerifiedIfChallenge(ctx, "late.example.com", "tok"); err != nil || !ok {
		t.Fatalf("verify = %v, %v", ok, err)
	}
	if ok, decision := p.Decide(ctx, "late.example.com"); !ok {
		t.Fatalf("newly verified host behind negative cache = %q, want allow", decision)
	}
}

func TestOnDemandTLSPolicyRecentlyVerifiedWildcardClearsCachedMiss(t *testing.T) {
	s, p, _ := onDemandTLSFixture(t)
	ctx := context.Background()
	p.SetNow(time.Now)
	host := "a.late-wildcard.example.org"
	if ok, decision := p.Decide(ctx, host); ok || decision != OnDemandTLSDenyUnknown {
		t.Fatalf("initial lookup = %v, %s", ok, decision)
	}
	owner, err := s.DomainByName(ctx, "shop.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCustomDomain(ctx, "*.late-wildcard.example.org", owner.AppID, "tok"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkDomainVerifiedIfChallenge(ctx, "*.late-wildcard.example.org", "tok"); err != nil || !ok {
		t.Fatalf("verify wildcard = %v, %v", ok, err)
	}
	if ok, decision := p.Decide(ctx, host); !ok || decision != OnDemandTLSAllowWildcard {
		t.Fatalf("newly verified wildcard behind cached miss = %v, %s", ok, decision)
	}
}

func TestOnDemandTLSWildcardMissRecoveryStillUsesLookupBudget(t *testing.T) {
	s, p, _ := onDemandTLSFixture(t)
	ctx := context.Background()
	now := time.Now()
	p.SetNow(func() time.Time { return now })
	host := "a.budget-wildcard.example.org"
	if ok, decision := p.Decide(ctx, host); ok || decision != OnDemandTLSDenyUnknown {
		t.Fatalf("initial lookup = %v, %s", ok, decision)
	}
	owner, err := s.DomainByName(ctx, "shop.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCustomDomain(ctx, "*.budget-wildcard.example.org", owner.AppID, "tok"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkDomainVerifiedIfChallenge(ctx, "*.budget-wildcard.example.org", "tok"); err != nil || !ok {
		t.Fatalf("verify wildcard = %v, %v", ok, err)
	}
	p.mu.Lock()
	p.tokens = 0
	p.refilled = now
	p.mu.Unlock()
	if ok, decision := p.Decide(ctx, host); ok || decision != OnDemandTLSDenyOverload {
		t.Fatalf("wildcard recovery bypassed the lookup budget = %v, %s", ok, decision)
	}
}

func TestOnDemandTLSWildcardMissRecoveryRespectsExactReservation(t *testing.T) {
	s, p, _ := onDemandTLSFixture(t)
	ctx := context.Background()
	p.SetNow(time.Now)
	host := "a.reserved-wildcard.example.org"
	if ok, decision := p.Decide(ctx, host); ok || decision != OnDemandTLSDenyUnknown {
		t.Fatalf("initial lookup = %v, %s", ok, decision)
	}
	owner, err := s.DomainByName(ctx, "shop.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCustomDomain(ctx, host, owner.AppID, "exact-token"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCustomDomain(ctx, "*.reserved-wildcard.example.org", owner.AppID, "tok"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkDomainVerifiedIfChallenge(ctx, "*.reserved-wildcard.example.org", "tok"); err != nil || !ok {
		t.Fatalf("verify wildcard = %v, %v", ok, err)
	}
	if ok, decision := p.Decide(ctx, host); ok || decision != OnDemandTLSDenyUnverified {
		t.Fatalf("pending exact reservation must still shadow wildcard = %v, %s", ok, decision)
	}
}

// A sandbox's host on a preview domain is covered by the domain's wildcard
// certificate and never draws one of its own, even below a verified wildcard
// custom domain; other names below it are decided as before.
func TestOnDemandTLSPolicyRefusesSandboxPreviewHosts(t *testing.T) {
	covers := func(host string) bool { return strings.HasSuffix(host, ".preview.theirs.com") }
	p := NewOnDemandTLSPolicy(state.NewMemStore(), "gregale.dev", prometheus.NewRegistry(), nil).RefuseSandboxPreviews(covers)
	const label = "3000-0b8f6f0e-6f3e-4a53-9a53-0c8de3c0f7a1"
	for host, want := range map[string]string{
		label + ".preview.theirs.com": OnDemandTLSDenySandboxPreview,
		"shop.preview.theirs.com":     OnDemandTLSDenyUnknown,
		label + ".other.com":          OnDemandTLSDenyUnknown,
	} {
		if ok, got := p.Decide(t.Context(), host); ok || got != want {
			t.Errorf("%s = %v %s, want %s", host, ok, got, want)
		}
	}
}
