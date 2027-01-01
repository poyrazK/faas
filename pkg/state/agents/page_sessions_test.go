package agents_test

// adr: 20261222164500 — a link to a customer's agents page works once, and
// what it becomes ends when it expires or its customer is suspended.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestPageLinkOpensOnce(t *testing.T) {
	s, pool := selling(t, 500, agents.PlanAgentSpec{})
	ctx := context.Background()
	scopes := []string{api.ScopePlatformTenantAgentsRead, api.ScopePlatformTenantAgentsRun}
	mint := func(secret, tenantID string) {
		t.Helper()
		at, err := s.CreatePageLink(ctx, account, tenantID, agents.PageLink{Secret: secret, SellerName: "Seller", Scopes: scopes, TTL: time.Minute})
		if left := time.Until(at); err != nil || left <= 0 || left > 2*time.Minute {
			t.Fatalf("link %s expires in %v, %v", secret, left, err)
		}
	}
	open := func(link, session string) error {
		_, err := s.OpenPageLink(ctx, link, session, "", "", time.Hour)
		return err
	}
	live := func(session string) bool {
		t.Helper()
		_, err := s.PageSession(ctx, session)
		if err != nil && !errors.Is(err, agents.ErrPageSession) {
			t.Fatal(err)
		}
		return err == nil
	}

	mint("link", tenant)
	// On another account's page the link does nothing and stays good.
	if _, err := s.OpenPageLink(ctx, "link", "stolen", "00000000-0000-0000-0000-00000000dead", "", time.Hour); !errors.Is(err, agents.ErrPageSession) {
		t.Fatalf("another account's page opened the link: %v", err)
	}
	var wg sync.WaitGroup
	opened := make([]error, 8)
	for i := range opened {
		wg.Go(func() { opened[i] = open("link", "browser-"+string(rune('a'+i))) })
	}
	wg.Wait()
	winner := ""
	for i, err := range opened {
		name := "browser-" + string(rune('a'+i))
		switch {
		case err == nil && winner == "":
			winner = name
		case !errors.Is(err, agents.ErrPageSession):
			t.Fatalf("open %d = %v after %q won", i, err, winner)
		}
		if live(name) != (err == nil) {
			t.Fatalf("%s live = %v, opened with %v", name, live(name), err)
		}
	}
	got, err := s.PageSession(ctx, winner)
	if err != nil || got.AccountID != account || got.TenantID != tenant || got.TenantName != "Acme" || got.SellerName != "Seller" || !slices.Equal(got.Scopes, scopes) {
		t.Fatalf("session = %+v, %v", got, err)
	}
	if live("link") {
		t.Fatal("a link's secret opened a session")
	}
	var plain int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_page_sessions p WHERE p::text LIKE '%browser-%'`).Scan(&plain); err != nil || plain != 0 {
		t.Fatalf("%d rows hold a secret, %v", plain, err)
	}

	// Signing out ends one browser; the seller ends every one of a customer.
	if err := s.EndPageSession(ctx, winner); err != nil || live(winner) {
		t.Fatalf("signed out = %v, live %v", err, live(winner))
	}
	mint("mine", tenant)
	mint("theirs", neighbor)
	if err := errors.Join(open("mine", "mine-1"), open("theirs", "theirs-1")); err != nil {
		t.Fatal(err)
	}
	if n, err := s.EndTenantPageSessions(ctx, account, tenant); err != nil || n != 1 || live("mine-1") || !live("theirs-1") {
		t.Fatalf("ended %d, %v; mine %v, theirs %v", n, err, live("mine-1"), live("theirs-1"))
	}
	if n, err := s.EndTenantPageSessions(ctx, uuid.NewString(), neighbor); err != nil || n != 0 || !live("theirs-1") {
		t.Fatalf("another account ended %d, %v", n, err)
	}
}

func TestPageSessionEnds(t *testing.T) {
	s, pool := selling(t, 500, agents.PlanAgentSpec{})
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	link := agents.PageLink{Scopes: []string{api.ScopePlatformTenantAgentsRead}, TTL: time.Minute}
	mint := func(secret string) error {
		link.Secret = secret
		_, err := s.CreatePageLink(ctx, account, tenant, link)
		return err
	}
	gone := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, agents.ErrPageSession) {
			t.Errorf("%s = %v", what, err)
		}
	}
	open := func(secret, session string) error {
		_, err := s.OpenPageLink(ctx, secret, session, "", "", time.Hour)
		return err
	}
	read := func(session string) error {
		_, err := s.PageSession(ctx, session)
		return err
	}

	// Expired links and sessions do nothing, and the next link clears them.
	if err := errors.Join(mint("late"), mint("ok"), open("ok", "session")); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE agent_page_sessions SET expires_at = now()`)
	gone("an expired link", open("late", "x"))
	gone("an expired session", read("session"))
	if err := mint("unused"); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_page_sessions`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d rows after a new link, %v", rows, err)
	}

	// Suspension ends both for good, and an inactive customer gets no link.
	if err := errors.Join(mint("used"), open("used", "session")); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE platform_tenants SET status = 'suspended' WHERE id = $1`, tenant)
	gone("a suspended customer's session", read("session"))
	if err := mint("refused"); !errors.Is(err, agents.ErrTenantInactive) {
		t.Errorf("a suspended customer's link = %v", err)
	}
	exec(`UPDATE platform_tenants SET status = 'active' WHERE id = $1`, tenant)
	gone("the old session after reactivation", read("session"))
	gone("the old link after reactivation", open("unused", "x"))

	link.Scopes = []string{api.ScopePlatformTenantAgentsRead, "admin"}
	if err := mint("admin"); err == nil {
		t.Error("the database took a scope the page does not have")
	}
}
