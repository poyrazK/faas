package journeys

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestProductControlKeys is the customer API key journey
// (ADR-20261216185411): a product's customer signs in through the product's
// Application Auth app, makes an API key in their workspace, calls the
// product with it instead of a session, rotates it and revokes it; the owner
// revokes the replacement. Every step reaches the owner's webhook as a
// product.key event (ADR-20261217075549).
//
// It needs Product Control and Application Auth both released to the journey
// account: it skips while `gregale feature list` hides application-auth, and
// when the catalog is refused with 404 unless
// GREGALE_JOURNEY_REQUIRE_PRODUCT_CONTROL=1.
func TestProductControlKeys(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "application-auth")
	auth := &authJourney{tg: tg, password: "Journey-" + tg.runID + "-Key-Battery-9"}
	auth.email = "product-keys-" + strings.ToLower(tg.runID) + "@example.com"
	tg.addSensitive(auth.password)
	auth.app = tg.app(t, "pkauth")
	auth.base = tg.appURL(auth.app)
	auth.database = tg.slug("pkauth-db")
	t.Cleanup(func() { auth.cleanupDatabase(t) })
	t.Cleanup(func() { auth.cleanupApp(t) })
	k := &productKeysRun{tg: tg, auth: auth, slug: tg.app(t, "pkeys")}
	s := newStory(t)

	s.step("reserve_app", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "deploy", "--name", k.slug, "--create-only", "--app", "--no-require-authn")
	})
	s.step("create_database", auth.createDatabase)
	s.step("create_auth_app", auth.createApp)
	s.step("publish_catalog", k.publishCatalog)
	s.step("owner_webhook", k.ownerWebhook)
	s.step("sign_up", k.signUpWithWorkspace)
	s.step("link_customer", k.linkCustomer)
	s.step("customer_session", k.customerSession)
	s.step("create_key", k.createKey)
	s.check("key_calls_product", func(t *testing.T) { k.wantKey(t, k.secret, http.StatusOK) })
	s.step("rotate_key", k.rotateKey)
	s.step("customer_revokes_old_key", k.customerRevokes)
	s.step("owner_revokes_new_key", k.ownerRevokes)
	s.check("owner_sees_revoked_keys", k.ownerSeesRevoked)
	s.check("owner_webhook_key_events", k.webhookKeyEvents)
}

type productKeysRun struct {
	tg                         *target
	auth                       *authJourney
	slug, revision, webhookID  string
	userToken, orgID, tenantID string
	cookies                    []*http.Cookie
	keyID, secret              string
	nextKeyID, nextSecret      string
}

// publishCatalog publishes the starter catalog signed in through the
// journey's Auth app, under the default access roles (a workspace owner may
// manage keys).
func (k *productKeysRun) publishCatalog(t *testing.T) {
	tg := k.tg
	file := filepath.Join(t.TempDir(), "product.json")
	tg.ok(t, time.Minute, "product", "init", "--operation", "customer-export", "--env", "default", "--file", file)
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("product init wrote invalid JSON: %v", err)
	}
	spec["auth_app"] = k.auth.app
	delete(spec, "access")
	raw, _ = json.Marshal(spec)
	writeFile(t, filepath.Dir(file), "product.json", string(raw))
	res := tg.run(t, time.Minute, "product", "apply", "--app", k.slug, "--file", file, "--json")
	if res.exit != 0 && strings.Contains(res.problem(), "not_found") && os.Getenv("GREGALE_JOURNEY_REQUIRE_PRODUCT_CONTROL") != "1" {
		t.Skipf("Product Control is not released to this account (turn on the product_control platform flag): %s", tg.redact(res.problem()))
	}
	if res.exit != 0 {
		t.Fatalf("product apply failed (exit %d): %s", res.exit, tg.redact(res.problem()))
	}
	if k.revision = str(object(t, res.stdout), "revision"); k.revision == "" {
		t.Fatalf("product apply printed no revision: %s", tail(string(res.stdout), 500))
	}
}

// ownerWebhook names the key events on the product app's webhook.
func (k *productKeysRun) ownerWebhook(t *testing.T) {
	doc := object(t, k.tg.ok(t, time.Minute, "webhook", "create", "--app", k.slug,
		"--target-url", k.tg.appURL(k.slug)+productWebhookPath, "--retry-policy", "none",
		"--event", "product.key.created", "--event", "product.key.rotated", "--event", "product.key.revoked").stdout)
	if k.webhookID = str(doc, "id"); k.webhookID == "" {
		t.Fatalf("webhook create printed no id: %s", compact(doc))
	}
	if secret := str(doc, "webhook_secret"); secret != "" {
		k.tg.addSensitive(secret)
	}
}

// signUpWithWorkspace signs the customer up on the Auth app and creates
// their organization, which they own.
func (k *productKeysRun) signUpWithWorkspace(t *testing.T) {
	r := k.auth.post("/auth/v1/signup", map[string]string{"email": k.auth.email, "password": k.auth.password})
	if k.userToken = str(jsonBody(t, r), "access_token"); r.status != http.StatusOK || k.userToken == "" {
		t.Fatalf("sign-up = %s, want 200 with a session", k.tg.redact(r.String()))
	}
	k.tg.addSensitive(k.userToken)
	orgSlug := "pk-" + strings.ToLower(k.tg.runID)
	body, _ := json.Marshal(map[string]string{"slug": orgSlug, "name": "Key journey workspace"})
	bearer := map[string]string{"Authorization": "Bearer " + k.userToken, "Content-Type": "application/json"}
	if r = send(http.MethodPost, k.auth.base+"/authz/v1/orgs", bearer, body); r.status/100 != 2 {
		t.Fatalf("create organization = %s", k.tg.redact(r.String()))
	}
	list := fetch(http.MethodGet, k.auth.base+"/authz/v1/orgs", bearer)
	for _, org := range orgList(t, list) {
		if str(org, "slug") == orgSlug {
			k.orgID = str(org, "id")
		}
	}
	if k.orgID == "" {
		t.Fatalf("the new organization %s is not listed: %s", orgSlug, k.tg.redact(list.String()))
	}
}

// orgList reads the Auth app's organization list, bare or wrapped.
func orgList(t *testing.T, r httpResult) []any {
	t.Helper()
	var bare []any
	if json.Unmarshal(r.body, &bare) == nil {
		return bare
	}
	for _, key := range []string{"organizations", "orgs", "workspaces"} {
		if list, ok := field(jsonBody(t, r), key).([]any); ok {
			return list
		}
	}
	return nil
}

// linkCustomer makes the platform tenant and assigns it the starter plan,
// linked to the customer's organization.
func (k *productKeysRun) linkCustomer(t *testing.T) {
	tg := k.tg
	tenant := object(t, tg.ok(t, time.Minute, "api", "tenant", "create", "--external-ref", tg.slug("pkeys"), "--name", "Key journey customer").stdout)
	if k.tenantID = str(tenant, "id"); k.tenantID == "" {
		t.Fatalf("tenant create printed no id: %s", compact(tenant))
	}
	tg.ok(t, time.Minute, "product", "customers", "assign", "--app", k.slug, "--tenant", k.tenantID,
		"--plan", "starter", "--revision", k.revision, "--auth-org", k.orgID)
}

// customerSession signs in on the product's customer API, as the portal
// does, and keeps its cookies.
func (k *productKeysRun) customerSession(t *testing.T) {
	body, _ := json.Marshal(map[string]string{"email": k.auth.email, "password": k.auth.password})
	r := send(http.MethodPost, k.customerURL("/session"), k.portalHeaders(false), body)
	if r.status/100 != 2 {
		t.Fatalf("customer sign-in = %s", k.tg.redact(r.String()))
	}
	k.cookies = (&http.Response{Header: r.header}).Cookies()
	for _, c := range k.cookies {
		k.tg.addSensitive(c.Value)
	}
	if len(k.cookies) == 0 {
		t.Fatal("customer sign-in set no session cookie")
	}
}

// createKey makes a work:read key in the customer's workspace.
func (k *productKeysRun) createKey(t *testing.T) {
	body, _ := json.Marshal(map[string]any{"name": "journey", "permissions": []string{"work:read"}, "expires_in_days": 1})
	k.keyID, k.secret = k.issued(t, "create key", send(http.MethodPost, k.customerURL("/keys"), k.portalHeaders(true), body))
}

// rotateKey makes the replacement; the old key keeps working until revoked.
func (k *productKeysRun) rotateKey(t *testing.T) {
	r := send(http.MethodPost, k.customerURL("/keys/"+k.keyID+"/rotate"), k.portalHeaders(true), []byte(`{}`))
	k.nextKeyID, k.nextSecret = k.issued(t, "rotate key", r)
	k.wantKey(t, k.nextSecret, http.StatusOK)
	k.wantKey(t, k.secret, http.StatusOK)
}

func (k *productKeysRun) customerRevokes(t *testing.T) {
	r := send(http.MethodDelete, k.customerURL("/keys/"+k.keyID), k.portalHeaders(true), nil)
	if r.status/100 != 2 {
		t.Fatalf("customer revoke = %s", k.tg.redact(r.String()))
	}
	k.wantKey(t, k.secret, http.StatusUnauthorized)
	k.wantKey(t, k.nextSecret, http.StatusOK)
}

func (k *productKeysRun) ownerRevokes(t *testing.T) {
	k.tg.ok(t, time.Minute, "product", "customers", "revoke-key", "--app", k.slug, "--tenant", k.tenantID, "--id", k.nextKeyID)
	k.wantKey(t, k.nextSecret, http.StatusUnauthorized)
}

// ownerSeesRevoked lists both keys as revoked, without secrets.
func (k *productKeysRun) ownerSeesRevoked(t *testing.T) {
	out := k.tg.ok(t, time.Minute, "product", "customers", "keys", "--app", k.slug, "--tenant", k.tenantID, "--json").stdout
	keys, _ := field(object(t, out), "keys").([]any)
	states := map[string]string{}
	for _, key := range keys {
		states[str(key, "id")] = str(key, "state")
	}
	if len(keys) != 2 || states[k.keyID] != "revoked" || states[k.nextKeyID] != "revoked" {
		t.Fatalf("owner key list = %v; want both keys revoked", states)
	}
	if strings.Contains(string(out), k.secret) || strings.Contains(string(out), k.nextSecret) {
		t.Fatal("the owner key list shows a key secret")
	}
}

// webhookKeyEvents waits for one created, one rotated and two revoked
// events, which name keys and never carry a secret.
func (k *productKeysRun) webhookKeyEvents(t *testing.T) {
	if k.webhookID == "" {
		t.Skip("the owner webhook was not created")
	}
	eventually(t, "the owner webhook got the key events", 3*time.Minute, 5*time.Second, func() (bool, string) {
		events := productWebhookEvents(t, k.tg, k.slug, k.webhookID)
		created, rotated, revoked := events["product.key.created"], events["product.key.rotated"], events["product.key.revoked"]
		if len(created) > 1 || len(rotated) > 1 || len(revoked) > 2 {
			t.Fatalf("a key event was queued more than once: %s", compact(events))
		}
		if len(created) != 1 || len(rotated) != 1 || len(revoked) != 2 {
			return false, compact(events)
		}
		if raw, _ := json.Marshal(events); strings.Contains(string(raw), k.secret) || strings.Contains(string(raw), k.nextSecret) {
			t.Fatal("a key event carries a key secret")
		}
		if str(created[0], "key_id") != k.keyID || str(rotated[0], "key_id") != k.nextKeyID || str(rotated[0], "replaces_key_id") != k.keyID {
			t.Fatalf("key events = %s; want created %s, rotated %s replacing it", compact(events), k.keyID, k.nextKeyID)
		}
		by := map[string]string{}
		for _, e := range revoked {
			by[str(e, "key_id")] = str(e, "revoked_by")
		}
		if by[k.keyID] != "customer" || by[k.nextKeyID] != "owner" {
			t.Fatalf("product.key.revoked = %v; want the old key by the customer, the new one by the owner", by)
		}
		return true, ""
	})
}

// issued reads a key and its secret from a create or rotate answer.
func (k *productKeysRun) issued(t *testing.T, what string, r httpResult) (string, string) {
	t.Helper()
	if r.status/100 != 2 {
		t.Fatalf("%s = %s", what, k.tg.redact(r.String()))
	}
	doc := jsonBody(t, r)
	id, secret := str(doc, "key.id"), str(doc, "secret")
	if id == "" || !strings.HasPrefix(secret, "gpk_") {
		t.Fatalf("%s answered no key id or gpk_ secret", what)
	}
	k.tg.addSensitive(secret)
	return id, secret
}

// wantKey calls the customer's product page with a key and no session.
func (k *productKeysRun) wantKey(t *testing.T, secret string, status int) {
	t.Helper()
	r := fetch(http.MethodGet, k.customerURL("/product"), map[string]string{"Authorization": "Bearer " + secret})
	if r.status != status {
		t.Fatalf("product call with a key = %s; want %d", k.tg.redact(r.String()), status)
	}
}

func (k *productKeysRun) customerURL(path string) string {
	return k.tg.api + "/v1/product-control/customer/" + url.PathEscape(k.slug) + path
}

// portalHeaders are the portal's: its HTTPS origin, the session cookies and,
// for workspace routes, the organization.
func (k *productKeysRun) portalHeaders(workspace bool) map[string]string {
	h := map[string]string{"Content-Type": "application/json"}
	if u, err := url.Parse(k.tg.api); err == nil {
		h["Origin"] = "https://" + u.Host
	}
	if len(k.cookies) > 0 {
		parts := make([]string, 0, len(k.cookies))
		for _, c := range k.cookies {
			parts = append(parts, c.Name+"="+c.Value)
		}
		h["Cookie"] = strings.Join(parts, "; ")
	}
	if workspace {
		h["X-Product-Organization"] = k.orgID
	}
	return h
}
