package journeys

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestProductControlKeyCaps is the per-key monthly cap journey
// (ADR-20261216185411): a customer makes an API key that may start one run
// a month. The key starts one export; its next start is refused with the
// cap's name and charges nothing; a retry of the first start still returns
// that run; and the owner's webhook gets product.cap_reached once, however
// often the key is refused (ADR-20261217075549).
//
// It needs what TestProductControlKeys needs: Product Control and
// Application Auth released to the journey account, and Operations
// admission open.
func TestProductControlKeyCaps(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "application-auth")
	auth := &authJourney{tg: tg, password: "Journey-" + tg.runID + "-Cap-Battery-9"}
	auth.email = "product-caps-" + strings.ToLower(tg.runID) + "@example.com"
	tg.addSensitive(auth.password)
	auth.app = tg.app(t, "pcauth")
	auth.base = tg.appURL(auth.app)
	auth.database = tg.slug("pcauth-db")
	t.Cleanup(func() { auth.cleanupDatabase(t) })
	t.Cleanup(func() { auth.cleanupApp(t) })
	c := &productKeyCapsRun{productKeysRun: &productKeysRun{tg: tg, auth: auth, slug: tg.app(t, "pcaps")}}
	c.webhookEvents = []string{"product.cap_reached"}
	c.keyCreate = map[string]any{"monthly_starts": 1}
	s := newStory(t)

	s.step("reserve_app", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "deploy", "--name", c.slug, "--create-only", "--app", "--no-require-authn")
		tg.ok(t, 5*time.Minute, "env", "set", "--app", c.slug, "GREGALE_API_URL="+tg.api, "GREGALE_EXPORT_SCOPE=default", "HOST=0.0.0.0")
	})
	s.step("create_database", auth.createDatabase)
	s.step("create_auth_app", auth.createApp)
	s.step("publish_catalog", c.publishCatalog)
	s.step("owner_webhook", c.ownerWebhook)
	s.step("sign_up", c.signUpWithWorkspace)
	s.step("link_customer", c.linkCustomer)
	s.step("customer_session", c.customerSession)
	s.step("create_capped_key", c.createKey)
	s.check("key_list_shows_cap", c.keyListShowsCap)
	s.step("deploy_operation", c.deployOperation)
	s.step("first_start_is_accepted", c.keyStartsRun)
	s.check("second_start_is_refused", c.secondStartRefused)
	s.check("retry_of_first_start_returns_it", c.retryReturnsFirst)
	s.check("charged_once", c.keyUsageCountsRun)
	s.check("owner_webhook_cap_reached_once", c.webhookCapReached)
}

type productKeyCapsRun struct {
	*productKeysRun
}

// start asks for one export with the capped key under an idempotency key.
func (c *productKeyCapsRun) start(t *testing.T, idempotencyKey string) httpResult {
	t.Helper()
	bearer := map[string]string{"Authorization": "Bearer " + c.secret, "Content-Type": "application/json"}
	page := fetch(http.MethodGet, c.customerURL("/product"), bearer)
	quote := str(jsonBody(t, page), "quotes.export")
	if page.status != http.StatusOK || quote == "" {
		t.Fatalf("product page with the key shows no export quote: %s", c.tg.redact(page.String()))
	}
	body, _ := json.Marshal(map[string]any{"feature": "export", "expected_quote": quote, "input": map[string]int{"count": 3}})
	bearer["Idempotency-Key"] = idempotencyKey
	return send(http.MethodPost, c.customerURL("/start"), bearer, body)
}

// sameMonth skips a check once the UTC month of the first start has passed:
// a key's cap counts its own month only, so a later start would be accepted
// and charged, not refused.
func (c *productKeyCapsRun) sameMonth(t *testing.T) {
	t.Helper()
	if now := time.Now().UTC().Format("2006-01"); c.runPeriod != now {
		t.Skipf("the UTC month turned after the first start (started in %q, now %s)", c.runPeriod, now)
	}
}

// keyListShowsCap reads the cap back from the customer's key list.
func (c *productKeyCapsRun) keyListShowsCap(t *testing.T) {
	r := fetch(http.MethodGet, c.customerURL("/keys"), c.portalHeaders(true))
	keys, _ := field(jsonBody(t, r), "keys").([]any)
	for _, key := range keys {
		if str(key, "id") == c.keyID {
			if num(key, "monthly_starts") != 1 {
				t.Fatalf("listed key = %s; want monthly_starts 1", compact(key))
			}
			return
		}
	}
	t.Fatalf("customer key list = %s; want the capped key", c.tg.redact(r.String()))
}

// secondStartRefused starts twice more under new idempotency keys: both are
// refused at the key's cap, naming it.
func (c *productKeyCapsRun) secondStartRefused(t *testing.T) {
	for _, attempt := range []string{"second", "third"} {
		c.sameMonth(t)
		r := c.start(t, "journey-"+c.tg.runID+"-cap-"+attempt)
		if r.status != http.StatusTooManyRequests || !strings.Contains(string(r.body), "product_key_monthly_starts") {
			t.Fatalf("%s start with a key capped at one = %s; want 429 naming product_key_monthly_starts", attempt, c.tg.redact(r.String()))
		}
	}
}

// retryReturnsFirst repeats the first start: the cap does not refuse a
// retry, which starts nothing.
func (c *productKeyCapsRun) retryReturnsFirst(t *testing.T) {
	r := c.start(t, "journey-"+c.tg.runID+"-key-start")
	if id := str(jsonBody(t, r), "id"); r.status/100 != 2 || id != c.runID {
		t.Fatalf("retry of the first start = %s; want run %s again", c.tg.redact(r.String()), c.runID)
	}
}

// webhookCapReached waits for the one product.cap_reached the refusals
// publish: it names the key and its cap.
func (c *productKeyCapsRun) webhookCapReached(t *testing.T) {
	c.sameMonth(t)
	eventually(t, "the owner webhook got product.cap_reached", 3*time.Minute, 5*time.Second, func() (bool, string) {
		reached := productWebhookEvents(t, c.tg, c.slug, c.webhookID)["product.cap_reached"]
		if len(reached) > 1 {
			t.Fatalf("product.cap_reached was queued %d times; want once a month for a key and cap", len(reached))
		}
		if len(reached) == 0 {
			return false, "no delivery yet"
		}
		e := reached[0]
		if str(e, "cap") != "product_key_monthly_starts" || str(e, "customer_key_id") != c.keyID || str(e, "feature") != "export" || num(e, "limit") != 1 {
			t.Fatalf("product.cap_reached = %s; want the key's monthly-starts cap of 1 on export", compact(e))
		}
		return true, ""
	})
}
