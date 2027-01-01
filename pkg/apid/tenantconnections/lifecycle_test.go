package tenantconnections_test

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	store "github.com/onebox-faas/faas/pkg/state/tenantconnections"
	"github.com/onebox-faas/faas/pkg/tenantoauth"
)

// connect takes a customer to an active connection that expires soon.
func (f *flow) connect() string {
	f.Helper()
	f.answer = func(url.Values) (int, string) {
		return 200, `{"access_token":"access-1","refresh_token":"refresh-1","expires_in":60}`
	}
	link, id := f.start()
	to, browser := f.agree(link)
	f.callback(url.Values{"code": {"c"}, "state": {to.Query().Get("state")}}.Encode(), browser)
	if !f.worker().Step(f.Context()) || f.connection(id).State != store.Active {
		f.Fatalf("not connected: %+v", f.connection(id))
	}
	f.sent = nil
	return id
}

func (f *flow) exec(query string) {
	f.Helper()
	if _, err := f.pool.Exec(f.Context(), query); err != nil {
		f.Fatal(err)
	}
}

func (f *flow) queued() (n int) {
	f.Helper()
	if err := f.pool.QueryRow(f.Context(), "SELECT count(*) FROM tenant_connection_revocations").Scan(&n); err != nil {
		f.Fatal(err)
	}
	return n
}

func TestGrantIsRenewedBeforeItExpires(t *testing.T) {
	f := newFlow(t)
	id := f.connect()
	f.answer = func(url.Values) (int, string) { return 200, `{"access_token":"access-2","expires_in":86400}` }
	if !f.worker().RefreshStep(t.Context()) || f.worker().RefreshStep(t.Context()) {
		t.Fatal("the grant was not renewed exactly once")
	}
	if got := f.sent[0]; got.Get("grant_type") != "refresh_token" || got.Get("refresh_token") != "refresh-1" || got.Get("client_secret") != "client-secret" {
		t.Errorf("refresh %v", got)
	}
	live, ok, err := f.store.LiveConnection(t.Context(), accountID, tenantID, "linear")
	if err != nil || !ok || live.Generation != 2 {
		t.Fatalf("live %+v %v %v", live, ok, err)
	}
	// The provider sent no new refresh token, so the old one stays.
	tokens, err := tenantoauth.OpenTokens([]*agekey.Identity{f.identity}, id, live.TokensSealed)
	if err != nil || tokens.Access != "access-2" || tokens.Refresh != "refresh-1" {
		t.Errorf("tokens %+v %v", tokens, err)
	}
	if f.queued() != 0 {
		t.Error("a renewal queued a revocation")
	}
}

func TestRefreshThatFails(t *testing.T) {
	for name, tc := range map[string]struct {
		status        int
		body          string
		state, reason string
	}{
		"grant over":      {400, `{"error":"invalid_grant"}`, store.ReconnectRequired, tenantoauth.ReasonGrantOver},
		"wrong secret":    {401, `{"error":"invalid_client"}`, store.Active, ""},
		"rate limited":    {429, ``, store.Active, ""},
		"answer lost":     {0, ``, store.ReconnectRequired, tenantoauth.ReasonRefreshUncertain},
		"server error":    {500, ``, store.ReconnectRequired, tenantoauth.ReasonRefreshUncertain},
		"scope withdrawn": {200, `{"access_token":"a","refresh_token":"b","scope":"read"}`, store.ReconnectRequired, tenantoauth.ReasonScopes},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			id := f.connect()
			f.answer = func(url.Values) (int, string) { return tc.status, tc.body }
			f.worker().RefreshStep(t.Context())
			if c := f.connection(id); c.State != tc.state || c.Reason != tc.reason {
				t.Errorf("connection %+v", c)
			}
			if f.worker().RefreshStep(t.Context()) {
				t.Error("tried again at once")
			}
		})
	}
}

func TestSuspendedTenantIsNotRefreshed(t *testing.T) {
	f := newFlow(t)
	f.connect()
	f.exec("UPDATE platform_tenants SET status='suspended'")
	if f.worker().RefreshStep(t.Context()) {
		t.Error("refreshed for a suspended tenant")
	}
}

func TestRevocationReachesTheProvider(t *testing.T) {
	for name, end := range map[string]func(*flow, string){
		"seller": func(f *flow, id string) { f.call(f.h.Revoke, api.PlanPro, "DELETE", "/", "", id) },
		// Deleting the account takes the client, the tenant and the
		// connection with it.
		"account deleted": func(f *flow, _ string) { f.exec("DELETE FROM accounts WHERE id='" + accountID + "'") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			end(f, f.connect())
			f.answer = func(url.Values) (int, string) { return 503, "" }
			if !f.worker().RevokeStep(t.Context()) || f.worker().RevokeStep(t.Context()) || f.queued() != 1 {
				t.Fatal("a failed revocation must wait and stay queued")
			}
			f.exec("UPDATE tenant_connection_revocations SET next_at=now()")
			f.answer = func(url.Values) (int, string) { return 200, "{}" }
			if !f.worker().RevokeStep(t.Context()) || f.queued() != 0 {
				t.Fatal("not revoked")
			}
			if last := f.sent[len(f.sent)-1]; last.Get("token") != "refresh-1" || last.Get("token_type_hint") != "refresh_token" {
				t.Errorf("sent %v", last)
			}
		})
	}
}

// Revoking the old grant could end the new one: same person, same client.
func TestReconnectingDoesNotRevokeAtTheProvider(t *testing.T) {
	f := newFlow(t)
	first := f.connect()
	f.connect()
	if c := f.connection(first); c.State != store.Revoked || f.queued() != 0 {
		t.Errorf("%+v with %d revocations", c, f.queued())
	}
}

func TestRevokedDuringRefresh(t *testing.T) {
	f := newFlow(t)
	id := f.connect()
	f.answer = func(form url.Values) (int, string) {
		if form.Get("grant_type") == "refresh_token" {
			f.call(f.h.Revoke, api.PlanPro, "DELETE", "/", "", id)
		}
		return 200, `{"access_token":"access-2","refresh_token":"refresh-2"}`
	}
	f.worker().RefreshStep(t.Context())
	if c := f.connection(id); c.State != store.Revoked {
		t.Errorf("connection %+v", c)
	}
	if last := f.sent[len(f.sent)-1]; len(f.sent) != 2 || last.Get("token") != "refresh-2" {
		t.Errorf("the new grant was not revoked: %v", f.sent)
	}
}

func TestLapsedGrants(t *testing.T) {
	f := newFlow(t)
	id := f.connect()
	f.exec("UPDATE tenant_connections SET refreshable=false, expires_at=now()-interval '1 second'")
	if n, err := f.store.ExpireGrants(t.Context()); n != 1 || err != nil {
		t.Fatalf("expired %d, %v", n, err)
	}
	if c := f.connection(id); c.State != store.ReconnectRequired || c.Reason != "expired" {
		t.Errorf("connection %+v", c)
	}
	f.exec("UPDATE tenant_connection_revocations SET created_at=now()-interval '2 days'")
	if n, err := f.store.ExpireRevocations(t.Context(), 0); n != 1 || err != nil {
		t.Errorf("deleted %d, %v", n, err)
	}
}

// Switched off, outboundd still ends access at the provider. It takes no new
// grant and renews none.
func TestEndingsGoOnWhileSwitchedOff(t *testing.T) {
	f := newFlow(t)
	expiring := f.connect()
	f.exec("INSERT INTO tenant_connection_revocations (connection_id,account_id,oauth_client_id,provider,tokens_sealed) SELECT id,account_id,oauth_client_id,provider,tokens_sealed FROM tenant_connections WHERE id='" + expiring + "'")
	sent := len(f.sent)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	w := f.worker()
	go func() { defer close(done); w.RunEndings(ctx) }()
	for deadline := time.Now().Add(20 * time.Second); f.queued() != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Error("the ended grant was not revoked")
			break
		}
	}
	cancel()
	<-done
	if len(f.sent) != sent+1 || f.sent[sent].Get("token") != "refresh-1" || f.sent[sent].Get("grant_type") != "" {
		t.Errorf("sent %v", f.sent[sent:])
	}
	if c := f.connection(expiring); c.State != store.Active {
		t.Errorf("connection %+v", c)
	}
}
