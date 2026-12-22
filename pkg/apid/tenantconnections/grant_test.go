package tenantconnections_test

import (
	"errors"
	"net/url"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/tenantoauth"
)

// earlier makes the grant old enough to be renewed when a run asks.
func (f *flow) earlier() {
	f.exec("UPDATE tenant_connections SET updated_at=now()-interval '10 minutes', refresh_after=now()-interval '10 minutes'")
}

func (f *flow) grant() tenantoauth.Grant {
	f.Helper()
	g, err := f.worker().Grant(f.Context(), accountID, tenantID, "linear")
	if err != nil {
		f.Fatal(err)
	}
	return g
}

func TestGrantOfARun(t *testing.T) {
	f := newFlow(t)
	w := f.worker()
	if _, err := w.Grant(t.Context(), accountID, tenantID, "linear"); !errors.Is(err, tenantoauth.ErrNotConnected) {
		t.Fatalf("before the customer connects: %v", err)
	}
	id := f.connect()
	if g := f.grant(); g.ConnectionID != id || g.Access != "access-1" || g.Provider.MCPURL != "https://mcp.linear.app/mcp" {
		t.Errorf("grant of %s at %s", g.ConnectionID, g.Provider.MCPURL)
	}
	for name, who := range map[string][3]string{"another account": {otherID, tenantID, "linear"}, "another provider": {accountID, tenantID, "notion"},
		"no tenant": {accountID, "", "linear"}} {
		if _, err := w.Grant(t.Context(), who[0], who[1], who[2]); !errors.Is(err, tenantoauth.ErrNotConnected) {
			t.Errorf("%s: %v", name, err)
		}
	}
	f.exec("UPDATE platform_tenants SET status='suspended'")
	if _, err := w.Grant(t.Context(), accountID, tenantID, "linear"); !errors.Is(err, tenantoauth.ErrNotConnected) {
		t.Errorf("a suspended tenant: %v", err)
	}
}

// Runs that were refused together spend one refresh token, not one each.
func TestRefusedGrantIsRenewedOnce(t *testing.T) {
	f := newFlow(t)
	f.connect()
	f.earlier()
	f.answer = func(url.Values) (int, string) {
		return 200, `{"access_token":"access-2","refresh_token":"refresh-2","expires_in":86400}`
	}
	refused, w := f.grant(), f.worker()
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			if g, err := w.Renew(t.Context(), accountID, tenantID, refused); err != nil || g.Access != "access-2" {
				t.Errorf("renewed: %v", err)
			}
		})
	}
	all.Wait()
	if len(f.sent) != 1 || f.sent[0].Get("refresh_token") != "refresh-1" {
		t.Fatalf("sent %d refreshes", len(f.sent))
	}
	// The new token is refused as well: it is about something else.
	if _, err := w.Renew(t.Context(), accountID, tenantID, f.grant()); !errors.Is(err, tenantoauth.ErrNotRenewed) || len(f.sent) != 1 {
		t.Errorf("a grant renewed a moment ago: %v after %d refreshes", err, len(f.sent))
	}
}

func TestRefusedGrantThatCannotBeRenewed(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		before string
		want   error
	}{
		"grant over":        {400, `{"error":"invalid_grant"}`, "", tenantoauth.ErrNotConnected},
		"wrong secret":      {401, `{"error":"invalid_client"}`, "", tenantoauth.ErrNotRenewed},
		"answer lost":       {0, "", "", tenantoauth.ErrNotConnected},
		"no refresh token":  {200, "{}", "UPDATE tenant_connections SET refreshable=false", tenantoauth.ErrNotRenewed},
		"revoked meanwhile": {200, "{}", "UPDATE tenant_connections SET state='revoked', tokens_sealed=NULL", tenantoauth.ErrNotConnected},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			f.connect()
			f.earlier()
			refused := f.grant()
			if tc.before != "" {
				f.exec(tc.before)
			}
			f.answer = func(url.Values) (int, string) { return tc.status, tc.body }
			if _, err := f.worker().Renew(t.Context(), accountID, tenantID, refused); !errors.Is(err, tc.want) {
				t.Errorf("got %v", err)
			}
		})
	}
}
