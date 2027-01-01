package state_test

// adr: 20261222164500 — amendment 8: a seller's agents page takes a verified
// domain of its own apps, and loses it with the domain.

import (
	"errors"
	"maps"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgAgentSellerPages(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	for domain, verified := range map[string]string{"agents.acme.example": "now()", "new.acme.example": "NULL"} {
		if _, err := pool.Exec(ctx, `INSERT INTO custom_domains(domain, app_id, challenge_token, verified_at) VALUES ($1, $2, 'token', `+verified+`)`, domain, app.ID); err != nil {
			t.Fatal(err)
		}
	}
	if page, err := s.AgentSellerPage(ctx, account.ID); err != nil || page != (state.AgentSellerPage{}) {
		t.Fatalf("no page yet = %+v, %v", page, err)
	}
	for _, domain := range []string{"new.acme.example", "www.globex.example"} {
		if _, err := s.PutAgentSellerPage(ctx, account.ID, state.AgentSellerPage{Domain: domain}); !errors.Is(err, state.ErrNotFound) {
			t.Errorf("domain %s: %v", domain, err)
		}
	}
	if err := s.PutAgentSellerPageLogo(ctx, account.ID, []byte("png"), "image/png"); err != nil {
		t.Fatal(err)
	}
	page, err := s.PutAgentSellerPage(ctx, account.ID, state.AgentSellerPage{SellerName: "Acme", HomeURL: "https://acme.example", AccentColor: "#1a73e8", Domain: "Agents.Acme.example"})
	if err != nil || page.SellerName != "Acme" || page.Domain != "agents.acme.example" || !page.DomainLive || !page.HasLogo {
		t.Fatalf("page = %+v, %v", page, err)
	}
	if logo, kind, err := s.AgentSellerPageLogo(ctx, account.ID); err != nil || string(logo) != "png" || kind != "image/png" {
		t.Fatalf("logo = %q %s, %v", logo, kind, err)
	}
	hosts := func(host string, want map[string]string) {
		t.Helper()
		if got, err := s.AgentPageHosts(ctx, host); err != nil || !maps.Equal(got, want) {
			t.Fatalf("hosts for %q = %v, %v; want %v", host, got, err, want)
		}
	}
	hosts("", map[string]string{"agents.acme.example": account.ID})
	hosts("agents.acme.example", map[string]string{"agents.acme.example": account.ID})
	hosts("new.acme.example", map[string]string{})
	if _, err := pool.Exec(ctx, `UPDATE custom_domains SET verified_at = NULL WHERE domain = 'agents.acme.example'`); err != nil {
		t.Fatal(err)
	}
	hosts("", map[string]string{})
	if page, err := s.AgentSellerPage(ctx, account.ID); err != nil || page.DomainLive {
		t.Fatalf("page on a domain no longer verified = %+v, %v", page, err)
	}
	// The rest of the page can still change, and the domain stays dead.
	if page, err := s.PutAgentSellerPage(ctx, account.ID, state.AgentSellerPage{SellerName: "Acme", Domain: "agents.acme.example"}); err != nil || page.DomainLive || page.Domain == "" {
		t.Fatalf("change a page on such a domain = %+v, %v", page, err)
	}
	hosts("", map[string]string{})
	if _, err := pool.Exec(ctx, `DELETE FROM custom_domains WHERE domain = 'agents.acme.example'`); err != nil {
		t.Fatal(err)
	}
	if page, err := s.AgentSellerPage(ctx, account.ID); err != nil || page.Domain != "" || page.SellerName != "Acme" {
		t.Fatalf("page after its domain was removed = %+v, %v", page, err)
	}
	if err := s.PutAgentSellerPageLogo(ctx, account.ID, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AgentSellerPageLogo(ctx, account.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("a removed logo: %v", err)
	}
}
