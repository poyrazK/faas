package tenantconnections_test

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/tenantconnections"
)

const (
	account   = "11111111-1111-1111-1111-111111111111"
	other     = "22222222-2222-2222-2222-222222222222"
	tenant    = "33333333-3333-3333-3333-333333333333"
	second    = "44444444-4444-4444-4444-444444444444"
	suspended = "55555555-5555-5555-5555-555555555555"
	foreign   = "66666666-6666-6666-6666-666666666666"
	origin    = "https://seller.example"
)

func open(t *testing.T) (*tenantconnections.Store, *pgxpool.Pool) {
	t.Helper()
	pool := pgtest.Open(t)
	raw, err := migrations.FS.ReadFile("20261222190000100_tenant_connections.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	for _, q := range []string{`CREATE TABLE accounts (id uuid PRIMARY KEY, status text NOT NULL DEFAULT 'active');
		CREATE TABLE platform_tenants (id uuid PRIMARY KEY, account_id uuid NOT NULL REFERENCES accounts(id), external_ref text NOT NULL DEFAULT 'r',
			name text NOT NULL DEFAULT 'Acme', status text NOT NULL DEFAULT 'active');`, up,
		`INSERT INTO accounts (id) VALUES ('` + account + `'),('` + other + `');
		INSERT INTO platform_tenants (id,account_id,status) VALUES ('` + tenant + `','` + account + `','active'),('` + second + `','` + account + `','active'),
			('` + suspended + `','` + account + `','suspended'),('` + foreign + `','` + other + `','active');`} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	return tenantconnections.New(pool), pool
}

func client(t *testing.T, s *tenantconnections.Store, accountID, tenantID, clientID string) tenantconnections.Client {
	t.Helper()
	c, err := s.CreateClient(t.Context(), accountID, tenantconnections.NewClient{TenantID: tenantID, Provider: "linear", DisplayName: "Seller", ClientID: clientID,
		SecretSealed: []byte("sealed"), ReturnOrigins: []string{origin}}, 5)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func start(tenantID, link string) tenantconnections.Start {
	return tenantconnections.Start{TenantID: tenantID, Provider: "linear", Link: link, ReturnURL: origin + "/done", ReturnOrigin: origin,
		Scopes: []string{"read"}, TTL: 10 * time.Minute}
}

// signIn takes a tenant from a link to a claimed exchange.
func signIn(t *testing.T, s *tenantconnections.Store, tenantID, name string) tenantconnections.Exchange {
	t.Helper()
	ctx := t.Context()
	if _, err := s.StartConnection(ctx, account, start(tenantID, name), 10); err != nil {
		t.Fatal(err)
	}
	if err := s.BeginSignIn(ctx, name, name+"-state", name+"-browser"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReceiveCode(ctx, name+"-state", name+"-browser", []byte("code of "+name)); err != nil {
		t.Fatal(err)
	}
	e, ok, err := s.ClaimExchange(ctx, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim: %v, %v", ok, err)
	}
	return e
}

func TestClients(t *testing.T) {
	s, _ := open(t)
	ctx := t.Context()
	c := client(t, s, account, "", "all")
	client(t, s, account, tenant, "own")
	in := tenantconnections.NewClient{Provider: "linear", DisplayName: "Seller", ClientID: "x", ReturnOrigins: []string{origin}}
	if _, err := s.CreateClient(ctx, account, in, 5); !errors.Is(err, tenantconnections.ErrClientExists) {
		t.Errorf("a second client for every tenant: %v", err)
	}
	in.TenantID = foreign
	if _, err := s.CreateClient(ctx, account, in, 5); !errors.Is(err, tenantconnections.ErrTenantNotFound) {
		t.Errorf("another account's tenant: %v", err)
	}
	var limit *tenantconnections.LimitError
	in.TenantID, in.Provider = "", "notion"
	if _, err := s.CreateClient(ctx, account, in, 2); !errors.As(err, &limit) || limit.Limit != "OAuthClientsPerAccount" {
		t.Errorf("over the limit: %v", err)
	}
	list, err := s.Clients(ctx, account)
	if err != nil || len(list) != 2 || !list[0].HasSecret {
		t.Errorf("clients %+v, err %v", list, err)
	}
	if err := s.DeleteClient(ctx, other, c.ID); !errors.Is(err, tenantconnections.ErrNotFound) {
		t.Errorf("another account deletes it: %v", err)
	}
	if err := s.DeleteClient(ctx, account, c.ID); err != nil {
		t.Error(err)
	}
}

func TestStartIsRefused(t *testing.T) {
	s, _ := open(t)
	ctx := t.Context()
	if _, err := s.StartConnection(ctx, account, start(tenant, "a"), 10); !errors.Is(err, tenantconnections.ErrNoClient) {
		t.Errorf("without a client: %v", err)
	}
	client(t, s, account, "", "all")
	bad := start(tenant, "b")
	bad.ReturnOrigin = "https://evil.example"
	var limit *tenantconnections.LimitError
	for name, check := range map[string]struct {
		in    tenantconnections.Start
		limit int
		ok    func(error) bool
	}{
		"foreign tenant":    {start(foreign, "c"), 10, func(err error) bool { return errors.Is(err, tenantconnections.ErrTenantNotFound) }},
		"suspended tenant":  {start(suspended, "d"), 10, func(err error) bool { return errors.Is(err, tenantconnections.ErrTenantInactive) }},
		"unlisted return":   {bad, 10, func(err error) bool { return errors.Is(err, tenantconnections.ErrReturnURL) }},
		"connections limit": {start(tenant, "e"), 0, func(err error) bool { return errors.As(err, &limit) }},
	} {
		if _, err := s.StartConnection(ctx, account, check.in, check.limit); !check.ok(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSignInIsSingleUseAndBoundToTheBrowser(t *testing.T) {
	s, _ := open(t)
	ctx := t.Context()
	client(t, s, account, "", "all")
	client(t, s, account, tenant, "own")
	if _, err := s.StartConnection(ctx, account, start(tenant, "link"), 10); err != nil {
		t.Fatal(err)
	}
	// Reading the page, twice, does not use the link.
	for range 2 {
		page, err := s.OpenSignIn(ctx, "link")
		if err != nil || page.ClientID != "own" || page.SellerName != "Seller" || page.TenantName != "Acme" || !slices.Equal(page.Scopes, []string{"read"}) {
			t.Fatalf("page %+v, err %v", page, err)
		}
	}
	if err := s.BeginSignIn(ctx, "link", "state", "browser"); err != nil {
		t.Fatal(err)
	}
	used := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, tenantconnections.ErrLinkUsed) {
			t.Errorf("%s: %v", what, err)
		}
	}
	_, err := s.OpenSignIn(ctx, "link")
	used("a used link's page", err)
	used("a second browser", s.BeginSignIn(ctx, "link", "state2", "browser2"))
	_, err = s.ReceiveCode(ctx, "state", "another browser", []byte("x"))
	used("a code from another browser", err)
	_, err = s.ReceiveCode(ctx, "another state", "browser", []byte("x"))
	used("a code with another state", err)
	back, err := s.ReceiveCode(ctx, "state", "browser", []byte("code"))
	if err != nil || back.ReturnURL != origin+"/done" || back.AccountID != account {
		t.Fatalf("%+v, %v", back, err)
	}
	_, err = s.ReceiveCode(ctx, "state", "browser", []byte("again"))
	used("a repeated callback", err)
}

func TestExchangeActivatesOncePerTenant(t *testing.T) {
	s, pool := open(t)
	ctx := t.Context()
	client(t, s, account, "", "all")
	first := signIn(t, s, tenant, "one")
	if string(first.CodeSealed) != "code of one" || first.ClientID != "all" || string(first.ClientSecretSealed) != "sealed" {
		t.Fatalf("claimed %+v", first)
	}
	if _, ok, err := s.ClaimExchange(ctx, time.Minute); ok || err != nil {
		t.Fatalf("a code was claimed twice: %v, %v", ok, err)
	}
	expiry := time.Now().Add(time.Hour)
	if err := s.FinishExchange(ctx, first, []byte("tokens one"), &expiry, true, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishExchange(ctx, first, []byte("again"), nil, false, ""); !errors.Is(err, tenantconnections.ErrLinkUsed) {
		t.Errorf("finished twice: %v", err)
	}
	again := signIn(t, s, tenant, "two")
	if err := s.FinishExchange(ctx, again, []byte("tokens two"), nil, false, ""); err != nil {
		t.Fatal(err)
	}
	live, ok, err := s.LiveConnection(ctx, account, tenant, "linear")
	if err != nil || !ok || live.ID != again.ConnectionID || string(live.TokensSealed) != "tokens two" {
		t.Fatalf("live %+v, %v, %v", live, ok, err)
	}
	if old, err := s.Connection(ctx, account, first.ConnectionID); err != nil || old.State != tenantconnections.Revoked || old.Reason != "replaced" {
		t.Errorf("the replaced grant %+v, %v", old, err)
	}
	var kept int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM tenant_connections WHERE state='revoked' AND tokens_sealed IS NOT NULL)
		+(SELECT count(*) FROM tenant_connection_attempts WHERE exchange_sealed IS NOT NULL)`).Scan(&kept); err != nil || kept != 0 {
		t.Errorf("%d secrets outlived their use, err %v", kept, err)
	}
	// Only the run's own tenant reaches the grant, and only while active.
	for name, who := range map[string][2]string{"another tenant": {account, second}, "another account": {other, tenant}, "no tenant": {account, ""}} {
		if _, ok, err := s.LiveConnection(ctx, who[0], who[1], "linear"); ok || err != nil {
			t.Errorf("%s: %v, %v", name, ok, err)
		}
	}
	if _, err := pool.Exec(ctx, "UPDATE platform_tenants SET status='suspended' WHERE id=$1", tenant); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.LiveConnection(ctx, account, tenant, "linear"); ok {
		t.Error("a suspended tenant's grant is still usable")
	}
}

func TestConcurrentSignInsLeaveOneLiveGrant(t *testing.T) {
	s, pool := open(t)
	client(t, s, account, "", "all")
	a, b := signIn(t, s, tenant, "one"), signIn(t, s, tenant, "two")
	var wg sync.WaitGroup
	for _, e := range []tenantconnections.Exchange{a, b} {
		wg.Go(func() {
			if err := s.FinishExchange(t.Context(), e, []byte("tokens"), nil, false, ""); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var live int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM tenant_connections WHERE state='active'").Scan(&live); err != nil || live != 1 {
		t.Errorf("%d live grants, err %v", live, err)
	}
}

func TestRevokeWinsOverAnExchange(t *testing.T) {
	s, _ := open(t)
	ctx := t.Context()
	client(t, s, account, "", "all")
	e := signIn(t, s, tenant, "one")
	if _, err := s.Revoke(ctx, other, e.ConnectionID, "seller"); !errors.Is(err, tenantconnections.ErrNotFound) {
		t.Errorf("another account revokes: %v", err)
	}
	for range 2 {
		if c, err := s.Revoke(ctx, account, e.ConnectionID, "seller"); err != nil || c.State != tenantconnections.Revoked {
			t.Fatalf("%+v, %v", c, err)
		}
	}
	if err := s.FinishExchange(ctx, e, []byte("tokens"), nil, false, ""); !errors.Is(err, tenantconnections.ErrLinkUsed) {
		t.Errorf("a revoked sign-in became active: %v", err)
	}
}

func TestSignInsThatDoNotFinish(t *testing.T) {
	s, pool := open(t)
	ctx := t.Context()
	c := client(t, s, account, "", "all")
	failed := signIn(t, s, tenant, "failed")
	if err := s.FinishExchange(ctx, failed, nil, nil, false, "provider_rejected"); err != nil {
		t.Fatal(err)
	}
	lost := signIn(t, s, tenant, "lost")
	abandoned, err := s.StartConnection(ctx, account, start(tenant, "abandoned"), 10)
	if err != nil {
		t.Fatal(err)
	}
	declined, err := s.StartConnection(ctx, account, start(tenant, "declined"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BeginSignIn(ctx, "declined", "state", "browser"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RefuseSignIn(ctx, "state", "browser", "access_denied"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenant_connection_attempts SET expires_at=now()-interval '1 second' WHERE connection_id=$1`, abandoned.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenant_connection_attempts SET lease_until=now()-interval '1 second' WHERE connection_id=$1`, lost.ConnectionID); err != nil {
		t.Fatal(err)
	}
	if n, uncertain, err := s.ExpireSignIns(ctx); n != 1 || uncertain != 1 || err != nil {
		t.Errorf("expired %d, uncertain %d, err %v", n, uncertain, err)
	}
	for id, reason := range map[string]string{failed.ConnectionID: "provider_rejected", lost.ConnectionID: "exchange_uncertain",
		abandoned.ID: "sign_in_expired", declined.ID: "access_denied"} {
		if got, err := s.Connection(ctx, account, id); err != nil || got.State != tenantconnections.ReconnectRequired || got.Reason != reason {
			t.Errorf("want %s, got %+v, %v", reason, got, err)
		}
	}
	page, err := s.Connections(ctx, account, tenant, "", 3)
	if err != nil || len(page) != 3 {
		t.Fatalf("first page %d, err %v", len(page), err)
	}
	if rest, err := s.Connections(ctx, account, tenant, page[2].ID, 3); err != nil || len(rest) != 1 {
		t.Errorf("second page %d, err %v", len(rest), err)
	}
	if err := s.DeleteClient(ctx, account, c.ID); err != nil {
		t.Errorf("a client without live grants: %v", err)
	}
}

func TestClientWithALiveGrantStays(t *testing.T) {
	s, _ := open(t)
	c := client(t, s, account, "", "all")
	e := signIn(t, s, tenant, "one")
	if err := s.FinishExchange(t.Context(), e, []byte("tokens"), nil, false, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteClient(t.Context(), account, c.ID); !errors.Is(err, tenantconnections.ErrClientInUse) {
		t.Errorf("deleted: %v", err)
	}
}
