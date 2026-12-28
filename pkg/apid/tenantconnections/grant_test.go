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

// Google ends every scope a person gave a client at once, so ending Gmail
// must not end the same customer's Drive.
func TestRevocationSparesAConnectionOfTheSameGrant(t *testing.T) {
	f := newFlow(t)
	seal := func(id string) []byte {
		sealed, err := tenantoauth.SealTokens(f.worker().Recipients, tenantoauth.Tokens{ConnectionID: id, Access: "a", Refresh: "r-" + id, ClientID: "google-client"})
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	ids := map[string]string{}
	for _, provider := range []string{"gmail", "google_drive"} {
		var id string
		if err := f.pool.QueryRow(t.Context(), `WITH c AS (INSERT INTO tenant_oauth_clients (account_id,provider,display_name,client_id,return_origins)
			VALUES ($1::uuid,$3,'Seller','google-client',ARRAY['https://a.example']) RETURNING id)
			INSERT INTO tenant_connections (account_id,platform_tenant_id,oauth_client_id,provider,scopes) SELECT $1::uuid,$2::uuid,id,$3,ARRAY['x'] FROM c RETURNING id::text`,
			accountID, tenantID, provider).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := f.pool.Exec(t.Context(), "UPDATE tenant_connections SET state='active', connected_at=now(), tokens_sealed=$2 WHERE id=$1::uuid", id, seal(id)); err != nil {
			t.Fatal(err)
		}
		ids[provider] = id
	}
	end := func(provider string) {
		f.exec("UPDATE tenant_connections SET state='revoked', reason='seller', tokens_sealed=NULL WHERE provider='" + provider + "'")
		if !f.worker().RevokeStep(t.Context()) || f.queued() != 0 {
			t.Errorf("%s: the tokens stay queued", provider)
		}
	}
	end("gmail")
	if len(f.sent) != 0 {
		t.Fatalf("ending Gmail was sent to Google: %v", f.sent)
	}
	end("google_drive")
	if len(f.sent) != 1 || f.sent[0].Get("token") != "r-"+ids["google_drive"] {
		t.Errorf("the last connection must end the grant: %v", f.sent)
	}
}
