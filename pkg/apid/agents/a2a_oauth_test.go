package agents_test

// ADR-20261218143724 slice 5a-2: A2A callers of a listing's external OAuth
// issuer, against migrated Postgres.
import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestA2AOAuth(t *testing.T) {
	f, _ := newCrossAccountFixture(t)
	ctx := t.Context()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": srv.URL + "/", "jwks_uri": srv.URL + "/jwks"})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k1", Algorithm: "ES256", Use: "sig"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	verifier := agents.NewA2ATokenVerifier(srv.Client())
	f.h.A2AOAuth = verifier
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "k1"))
	if err != nil {
		t.Fatal(err)
	}
	audience := "https://api.example.test/v1/a2a/agents/partner"
	token := func(iss, sub, aud string, exp time.Time) string {
		raw, err := jwt.Signed(signer).Claims(jwt.Claims{Issuer: iss, Subject: sub, Audience: jwt.Audience{aud}, Expiry: jwt.NewNumericDate(exp)}).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	soon := time.Now().Add(time.Hour)

	card, err := agentcard.Validate(api.AgentCard{Name: "Partner reviewer", Description: "Reviews contracts for another company.", Accepts: []string{"handoffs", "a2a"},
		Skills: []api.AgentCardSkill{{ID: "review", Description: "Review a contract."}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveAgentCard(ctx, partnerAccount, partnerApp, partnerDeploy, card); err != nil {
		t.Fatal(err)
	}
	if _, handled, _ := f.h.A2AOAuthCaller(ctx, "partner", token(srv.URL, "user-1", audience, soon)); handled {
		t.Fatal("a token was handled before any listing named an issuer")
	}
	if _, err := verifier.Discover(ctx, srv.URL+"/other"); err == nil {
		t.Fatal("discovery of an issuer without metadata")
	}
	// Some issuers end in a slash, and so do their tokens' iss claims: the
	// listing keeps the issuer as its metadata writes it.
	issuer := srv.URL + "/"
	found, err := verifier.Discover(ctx, srv.URL)
	if err != nil || found.JWKSURL != srv.URL+"/jwks" || found.Issuer != issuer {
		t.Fatalf("discover: %+v %v", found, err)
	}
	// A listing may name only an issuer: no Gregale account is listed.
	l, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: partnerAccount, App: "partner", MaxConcurrent: 4, OAuthIssuer: found.Issuer, OAuthAudience: audience, OAuthJWKSURL: found.JWKSURL, MissionBudgetCents: 700})
	if err != nil || l.OAuthIssuer != issuer {
		t.Fatalf("listing: %+v %v", l, err)
	}

	if rows, err := f.store.Listings(ctx, partnerAccount); err != nil || len(rows) != 1 || rows[0].OAuthIssuer != issuer ||
		rows[0].OAuthAudience != audience || rows[0].MissionBudgetCents != 700 {
		t.Fatalf("listed: %+v %v", rows, err)
	}

	one, handled, err := f.h.A2AOAuthCaller(ctx, "partner", token(issuer, "user-1", audience, soon))
	if !handled || err != nil || one.Consumer == "" {
		t.Fatalf("a valid token: %+v %v %v", one, handled, err)
	}
	again, _, err := f.h.A2AOAuthCaller(ctx, "partner", token(issuer, "user-1", audience, soon))
	if err != nil || again.Consumer != one.Consumer {
		t.Fatalf("the same subject got another consumer: %+v %v", again, err)
	}
	two, _, err := f.h.A2AOAuthCaller(ctx, "partner", token(issuer, "user-2", audience, soon))
	if err != nil || two.Consumer == "" || two.Consumer == one.Consumer {
		t.Fatalf("a second subject: %+v %v", two, err)
	}
	var ref string
	if err := f.pool.QueryRow(ctx, `SELECT external_ref FROM api_consumers WHERE id = $1 AND app_id = $2`, one.Consumer, partnerApp).Scan(&ref); err != nil || !strings.HasPrefix(ref, "oauth:") {
		t.Fatalf("consumer ref: %q %v", ref, err)
	}
	for name, bad := range map[string]string{
		"wrong audience": token(issuer, "user-1", "https://elsewhere.example", soon),
		"expired":        token(issuer, "user-1", audience, time.Now().Add(-time.Hour)),
		"no subject":     token(issuer, "", audience, soon),
		"tampered":       token(issuer, "user-1", audience, soon) + "x",
	} {
		if _, handled, err := f.h.A2AOAuthCaller(ctx, "partner", bad); !handled || !agents.IsA2AOAuthRefusal(err) {
			t.Fatalf("%s: handled=%v err=%v", name, handled, err)
		}
	}
	for name, other := range map[string]string{"another issuer": token("https://other.example", "user-1", audience, soon), "not a JWT": "gk_live_abc"} {
		if _, handled, _ := f.h.A2AOAuthCaller(ctx, "partner", other); handled {
			t.Fatalf("%s was handled as the listing's token", name)
		}
	}

	// The subject is the task's caller; another subject cannot read it.
	caller := a2aClient{t: t, f: f, caller: one}
	if w := caller.do("GET", "/.well-known/agent-card.json", nil, false); w.Code != 200 || !strings.Contains(w.Body.String(), `"openIdConnectUrl":"`+srv.URL+`/.well-known/openid-configuration"`) {
		t.Fatalf("card: %d %s", w.Code, w.Body.String())
	}
	res, code := caller.rpc("SendMessage", a2aMessage("m1", "Review the NDA"))
	if code != 0 {
		t.Fatalf("send: %d", code)
	}
	id, _ := taskOf(t, res)
	if _, code := (a2aClient{t: t, f: f, caller: two}).rpc("GetTask", map[string]any{"id": id}); code != -32001 {
		t.Fatalf("another subject read the task: %d", code)
	}

	// A revoked consumer's tokens stop working.
	f.sql(t, `UPDATE api_consumers SET status = 'revoked', revoked_at = now() WHERE id = $1`, one.Consumer)
	if _, handled, err := f.h.A2AOAuthCaller(ctx, "partner", token(issuer, "user-1", audience, soon)); !handled || !agents.IsA2AOAuthRefusal(err) {
		t.Fatalf("a revoked consumer: handled=%v err=%v", handled, err)
	}
}
