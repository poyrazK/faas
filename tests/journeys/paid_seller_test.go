package journeys

// adr: 20261021143000 20261021183000 1311 1502 1504 1506 — selling an API
// for money, the way a seller and their customer do: the seller connects
// Stripe and offers two paid plans, the customer signs up and saves a card,
// calls the API, moves to the bigger plan, is billed and charged for exactly
// what they used, sees the paid invoice with their own key, is refunded, and
// closes their account.
//
// The money moves in a Stripe test account: STRIPE_TEST_KEY below must be a
// test-mode key, and a live one is refused. The Stripe connection belongs to
// the whole Gregale account, so the journey never replaces one that exists
// and removes only its own.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	// stripeTestKeyEnv names the seller's Stripe test-mode key.
	stripeTestKeyEnv = "GREGALE_E2E_STRIPE_TEST_KEY"
	// stripeCheckoutWaitEnv is how long to wait for a person to save a test
	// card on the hosted Checkout (a Go duration such as 15m). Unset, the
	// journey saves the card through Stripe's API and creates the consumer
	// itself, because a Checkout completes only in a browser.
	stripeCheckoutWaitEnv = "GREGALE_E2E_STRIPE_CHECKOUT_WAIT"

	// Unit prices in millicents. Stripe charges no less than 50 cents.
	paidProPrice, paidTeamPrice = 50_000, 100_000
	paidProCalls, paidTeamCalls = 2, 1
	paidTotalMillicents         = paidProCalls*paidProPrice + paidTeamCalls*paidTeamPrice
	paidTotalCents              = paidTotalMillicents / 1000
)

func TestPaidAPISeller(t *testing.T) {
	key := strings.TrimSpace(os.Getenv(stripeTestKeyEnv))
	if key == "" {
		t.Skipf("set %s to a Stripe test-mode key to sell an API for test money", stripeTestKeyEnv)
	}
	if !strings.HasPrefix(key, "sk_test_") && !strings.HasPrefix(key, "rk_test_") {
		t.Fatalf("%s must be a test-mode key (sk_test_ or rk_test_): this journey charges a card", stripeTestKeyEnv)
	}
	var wait time.Duration
	if raw := os.Getenv(stripeCheckoutWaitEnv); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			t.Fatalf("%s %q: want a positive Go duration such as 15m", stripeCheckoutWaitEnv, raw)
		}
		wait = d
	}
	tg := needs(t, tierFull, true)
	tg.addSensitive(key)
	t.Parallel()
	// Checked on the whole test: a skipped step does not stop a story.
	if res := tg.runWithEnv(t, mcpSellerEnv, time.Minute, "api", "consumer", "plans", tg.slug("paid-missing")); strings.Contains(res.problem(), "no such API route") {
		t.Skip("API monetization is not released to this account (platform flag api_monetization)")
	}
	j := &paidSellerJourney{tg: tg, stripeKey: key, wait: wait, app: tg.app(t, "paid-api")}
	s := newStory(t)
	s.step("api_deployed", j.apiDeployed)
	s.step("stripe_connected", func(st *testing.T) { j.stripeConnected(t, st) })
	s.step("paid_plans_offered", j.paidPlansOffered)
	s.step("signup_needs_a_card", j.signupNeedsACard)
	s.step("customer_with_a_card", j.customerWithACard)
	s.step("customer_calls", j.customerCalls)
	s.step("customer_upgrades", j.customerUpgrades)
	s.step("usage_priced", j.usagePriced)
	s.step("customer_charged", j.customerCharged)
	s.check("customer_sees_paid_invoice", j.customerSeesPaidInvoice)
	s.check("not_billed_twice", j.notBilledTwice)
	s.check("customer_portal_opens", j.customerPortalOpens)
	s.check("refund_reaches_customer", j.refundReachesCustomer)
	s.check("customer_closes_account", j.customerClosesAccount)
}

type paidSellerJourney struct {
	tg              *target
	stripeKey       string
	wait            time.Duration
	app, base       string
	proPlan, team   string // plan IDs
	signup, claim   string
	checkoutURL     string
	customer        string // the Stripe customer
	consumer, key   string
	billFrom        time.Time // first minute with a price
	statement       string
	admin           string // reads payment status, also during cleanup
	periodEnd       time.Time
	paymentIntentID string
}

func (j *paidSellerJourney) cli(t *testing.T, args ...string) cliResult {
	t.Helper()
	return j.tg.runWithEnv(t, mcpSellerEnv, time.Minute, args...)
}

func (j *paidSellerJourney) ok(t *testing.T, args ...string) map[string]any {
	t.Helper()
	res := j.cli(t, args...)
	if res.exit != 0 {
		t.Fatalf("gregale %s: exit %d: %s", strings.Join(args, " "), res.exit, res.problem())
	}
	return object(t, res.stdout)
}

// stripe calls Stripe's API as the seller and fails on a refusal.
func (j *paidSellerJourney) stripe(t *testing.T, method, path string, form url.Values) map[string]any {
	t.Helper()
	r := j.stripeSend(method, path, form)
	if r.err != nil || r.status != http.StatusOK {
		t.Fatalf("stripe %s %s: %s", method, path, j.tg.redact(r.String()))
	}
	return jsonBody(t, r)
}

func (j *paidSellerJourney) stripeSend(method, path string, form url.Values) httpResult {
	var body []byte
	header := map[string]string{"Authorization": "Bearer " + j.stripeKey}
	if form != nil {
		body = []byte(form.Encode())
		header["Content-Type"] = "application/x-www-form-urlencoded"
	}
	return send(method, "https://api.stripe.com"+path, header, body)
}

// refreshPayment has Gregale read the statement's invoice from Stripe.
func (j *paidSellerJourney) refreshPayment() httpResult {
	return j.tg.apiCall(http.MethodPost, "/v1/account/statement-invoices/"+j.statement+"/refresh", nil, j.admin)
}

// settleInvoice voids an invoice a failed run left unpaid and has Gregale
// record it. Otherwise Gregale keeps asking a disconnected Stripe about it
// and emails the account's owner every day.
func (j *paidSellerJourney) settleInvoice(owner *testing.T) {
	if j.statement == "" {
		return
	}
	last := ""
	for range 6 {
		r := j.refreshPayment()
		last = r.String()
		if r.status == http.StatusNotFound || strings.Contains(last, "a completed Stripe invoice is required") {
			return // never exported, so never read again
		}
		if r.status == http.StatusOK {
			out := jsonBody(owner, r)
			switch str(out, "payment_status") {
			case "paid", "void", "deleted":
				return
			}
			j.stripeSend(http.MethodPost, "/v1/invoices/"+str(out, "invoice_id")+"/void", url.Values{})
		}
		time.Sleep(11 * time.Second) // a refresh within 10 seconds repeats the last answer
	}
	owner.Errorf("the journey's Stripe invoice is not settled in Gregale, which may email the account's owner about it: %s", j.tg.redact(last))
}

// public calls Gregale's customer API; key is a consumer key or empty.
func (j *paidSellerJourney) public(method, path, key string, body any) httpResult {
	header := map[string]string{}
	if key != "" {
		header["Authorization"] = "Bearer " + key
	}
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
		header["Content-Type"] = "application/json"
	}
	return send(method, j.tg.api+path, header, raw)
}

func paidTime(t *testing.T, v any, path string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, str(v, path))
	if err != nil {
		t.Fatalf("%s in %s: %v", path, compact(v), err)
	}
	return at
}

// sleepUntil waits for a price or plan that starts at the next UTC minute.
func sleepUntil(at time.Time) {
	if d := time.Until(at.Add(2 * time.Second)); d > 0 {
		time.Sleep(d)
	}
}

func (j *paidSellerJourney) apiDeployed(t *testing.T) {
	receipt := j.tg.deployVersion(t, j.app, "v1")
	if j.base = strings.TrimRight(str(receipt, "app_url"), "/"); j.base == "" {
		j.base = j.tg.appURL(j.app)
	}
	j.tg.ok(t, time.Minute, "app", j.app, "--no-require-authn")
	j.tg.ok(t, time.Minute, "app", j.app, "--consumer-auth-mode", "required")
	eventually(t, "the gateway requires a consumer key", 3*time.Minute, 3*time.Second, func() (bool, string) {
		r := get(j.base + "/")
		return r.status == http.StatusUnauthorized && strings.Contains(string(r.body), "consumer_key_required"), r.String()
	})
}

// stripeConnected: the seller connects Stripe so that invoices charge the
// customer's saved card. owner is the whole test, which disconnects it.
func (j *paidSellerJourney) stripeConnected(owner, t *testing.T) {
	if res := j.cli(t, "account", "billing-connection", "status", "stripe"); res.problemCode() != "not_found" {
		t.Fatalf("this account must have no Stripe connection, because the journey would replace it; status: exit %d %s", res.exit, res.problem())
	}
	last4 := j.stripeKey[len(j.stripeKey)-4:]
	// Made before the cleanups so that it outlives them: settling uses it.
	j.admin, _ = j.tg.scopedKeyWithID(t, owner, "paid-refresh", "admin")
	owner.Cleanup(func() {
		res := j.cli(owner, "account", "billing-connection", "status", "stripe")
		if res.problemCode() == "not_found" {
			return
		}
		docs, err := decodeObjects(res.stdout)
		if res.exit != 0 || err != nil || len(docs) != 1 || str(docs[0], "key_last4") != last4 || field(docs[0], "livemode") != false {
			owner.Errorf("the journey's Stripe test connection may still be there; check `gregale account billing-connection status stripe`: %s", res.problem())
			return
		}
		if res := j.cli(owner, "account", "billing-connection", "disconnect", "stripe"); res.exit != 0 {
			owner.Errorf("could not disconnect the journey's Stripe test connection: %s", res.problem())
		}
	})
	owner.Cleanup(func() { j.settleInvoice(owner) }) // runs before the disconnect
	res := j.tg.execInEnv(t, j.tg.token, "", j.stripeKey+"\n", mcpSellerEnv, time.Minute,
		"account", "billing-connection", "connect", "stripe", "--collection", "charge")
	if res.exit != 0 {
		t.Fatalf("billing-connection connect: exit %d: %s", res.exit, j.tg.redact(res.problem()))
	}
	conn := object(t, res.stdout)
	if field(conn, "livemode") != false || str(conn, "collection") != "charge" || strings.Contains(string(res.stdout), j.stripeKey) {
		t.Fatalf("connection = %s; want test mode, collection charge and no key", j.tg.redact(compact(conn)))
	}
}

func (j *paidSellerJourney) paidPlansOffered(t *testing.T) {
	for _, p := range []struct {
		name, price string
		id          *string
	}{{"pro", "50000", &j.proPlan}, {"team", "100000", &j.team}} {
		*p.id = str(j.ok(t, "api", "consumer", "plan-create", j.app, "--name", p.name, "--max-units-per-month", "1000"), "id")
		card := j.ok(t, "api", "consumer", "rate-card-create", j.app, "--plan", p.name, "--currency", "USD", "--price-millicents", p.price)
		if from := paidTime(t, card, "effective_from"); from.After(j.billFrom) {
			j.billFrom = from
		}
	}
	j.ok(t, "api", "consumer", "signup-set", j.app, "--display-name", "Paid journey", "--plans", "pro,team",
		"--customer-plan-changes", "--customer-closing")
	r := j.public(http.MethodGet, "/v1/consumer-signup/"+j.app, "", nil)
	if r.status != http.StatusOK {
		t.Fatalf("sign-up form: %s", r)
	}
	form := jsonBody(t, r)
	plans, _ := field(form, "plans").([]any)
	if len(plans) != 2 || field(form, "livemode") != false {
		t.Fatalf("sign-up form = %s; want two plans in test mode", compact(form))
	}
	for _, plan := range plans {
		prices, _ := field(plan, "prices").([]any)
		want := map[string]float64{"pro": paidProPrice, "team": paidTeamPrice}[str(plan, "name")]
		if len(prices) != 1 || num(prices[0], "price_millicents_per_unit") != want {
			t.Fatalf("offered plan = %s; want one price of %v millicents", compact(plan), want)
		}
	}
}

func (j *paidSellerJourney) completeSignup() httpResult {
	return j.public(http.MethodPost, "/v1/consumer-signup/"+j.app+"/signups/"+j.signup+"/complete", "", map[string]string{"claim_token": j.claim})
}

// signupNeedsACard: choosing a paid plan hands the customer to Stripe, and
// no key is issued before a card is saved.
func (j *paidSellerJourney) signupNeedsACard(t *testing.T) {
	r := j.public(http.MethodPost, "/v1/consumer-signup/"+j.app, "", map[string]string{
		"email": j.tg.slug("buyer") + "@example.com", "name": "Paid journey buyer", "plan_id": j.proPlan})
	if r.status != http.StatusCreated {
		t.Fatalf("start sign-up: %s", r)
	}
	out := jsonBody(t, r)
	j.signup, j.claim, j.checkoutURL = str(out, "id"), str(out, "claim_token"), str(out, "checkout_url")
	j.tg.addSensitive(j.claim)
	if u, err := url.Parse(j.checkoutURL); err != nil || u.Scheme != "https" || !strings.HasSuffix(u.Host, "stripe.com") {
		t.Fatalf("checkout URL host is not Stripe's: %v", err)
	}
	if r := j.completeSignup(); r.status < 400 || str(jsonBody(t, r), "code") != "consumer_signup_checkout_incomplete" {
		t.Fatalf("completing before a card is saved: status %d; want consumer_signup_checkout_incomplete", r.status)
	}
	signups, _ := field(j.ok(t, "api", "consumer", "signups", j.app), "signups").([]any)
	for _, s := range signups {
		if str(s, "id") == j.signup {
			j.customer = str(s, "provider_customer_id")
		}
	}
	if !strings.HasPrefix(j.customer, "cus_") {
		t.Fatalf("the seller sees no Stripe customer for the sign-up: %q", j.customer)
	}
}

// customerWithACard: a person saves the card on the Checkout, or the
// journey saves Stripe's test card on the sign-up's customer.
func (j *paidSellerJourney) customerWithACard(t *testing.T) {
	if j.wait > 0 {
		t.Logf("save a card within %s with Stripe's test card 4242 4242 4242 4242: %s", j.wait, j.checkoutURL)
		eventually(t, "the sign-up completes after its card is saved", j.wait, 10*time.Second, func() (bool, string) {
			r := j.completeSignup()
			if r.status != http.StatusOK && r.status != http.StatusCreated {
				return false, r.String()
			}
			out := jsonBody(t, r)
			j.consumer, j.key = str(out, "consumer_id"), str(out, "key")
			return true, "completed"
		})
	} else {
		t.Logf("hosted Checkout not completed: set %s to save a card on it", stripeCheckoutWaitEnv)
		pm := j.stripe(t, http.MethodPost, "/v1/payment_methods/pm_card_visa/attach", url.Values{"customer": {j.customer}})
		j.stripe(t, http.MethodPost, "/v1/customers/"+j.customer, url.Values{"invoice_settings[default_payment_method]": {str(pm, "id")}})
		j.consumer = str(j.ok(t, "api", "consumer", "create", j.app, "--external-ref", j.customer, "--name", "Paid journey buyer"), "id")
		plan := j.ok(t, "api", "consumer", "set-plan", j.app, j.consumer, "--plan", "pro")
		if from := paidTime(t, plan, "effective_from"); from.After(j.billFrom) {
			j.billFrom = from
		}
		j.key = str(j.ok(t, "api", "consumer", "key-create", j.app, j.consumer, "--name", "buyer", "--scopes", "write,billing"), "key")
	}
	if j.consumer == "" || j.key == "" {
		t.Fatal("the customer has no consumer or key")
	}
	j.tg.addSensitive(j.key)
}

// call makes n successful calls with the customer's key. A refused call is
// not billed, so only the first may be retried while the key spreads.
func (j *paidSellerJourney) call(t *testing.T, n int) {
	t.Helper()
	for range n {
		eventually(t, "the customer's key calls the API", 2*time.Minute, 3*time.Second, func() (bool, string) {
			r := fetch(http.MethodGet, j.base+"/", map[string]string{"Authorization": "Bearer " + j.key})
			return r.status == http.StatusOK, r.String()
		})
	}
}

func (j *paidSellerJourney) customerCalls(t *testing.T) {
	sleepUntil(j.billFrom) // a call before its price starts cannot be billed
	j.call(t, paidProCalls)
}

// customerUpgrades: the customer moves to the bigger plan with their key.
func (j *paidSellerJourney) customerUpgrades(t *testing.T) {
	r := j.public(http.MethodPut, "/v1/consumer-billing/"+j.app+"/plan", j.key, map[string]string{"plan_id": j.team})
	if r.status != http.StatusOK {
		t.Fatalf("change plan: %s", r)
	}
	out := jsonBody(t, r)
	if str(out, "plan_id") != j.team {
		t.Fatalf("change plan = %s; want the team plan", compact(out))
	}
	sleepUntil(paidTime(t, out, "effective_from"))
	j.call(t, paidTeamCalls)
}

// usagePriced: the customer's month to date prices each call at the plan it
// was made on.
func (j *paidSellerJourney) usagePriced(t *testing.T) {
	eventually(t, "every call is metered and priced", 5*time.Minute, 5*time.Second, func() (bool, string) {
		r := j.public(http.MethodGet, "/v1/consumer-billing/"+j.app, j.key, nil)
		if r.status != http.StatusOK {
			return false, r.String()
		}
		out := jsonBody(t, r)
		return num(out, "billable_units") == paidProCalls+paidTeamCalls && num(out, "unpriced_units") == 0 &&
			num(out, "amount_millicents") == paidTotalMillicents, compact(out)
	})
}

func (j *paidSellerJourney) draft(t *testing.T) map[string]any {
	t.Helper()
	return j.ok(t, "api", "consumer", "statement-draft", j.app, j.consumer,
		"--period-start", j.billFrom.UTC().Format(time.RFC3339), "--period-end", j.periodEnd.Format(time.RFC3339))
}

// customerCharged: the statement becomes a Stripe invoice that charges the
// saved card the exact amount.
func (j *paidSellerJourney) customerCharged(t *testing.T) {
	j.periodEnd = time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	st := j.draft(t)
	j.statement = str(st, "id")
	if num(st, "amount_due_millicents") != paidTotalMillicents || num(st, "unpriced_units") != 0 {
		t.Fatalf("statement = %s; want %d millicents due", compact(st), paidTotalMillicents)
	}
	j.ok(t, "api", "consumer", "statement-finalize", j.app, j.consumer, j.statement)
	inv := j.ok(t, "api", "consumer", "statement-export", j.app, j.consumer, j.statement)
	id := str(inv, "invoice_id")
	if id == "" || str(inv, "customer") != j.customer || num(inv, "amount_minor") != paidTotalCents || field(inv, "livemode") != false {
		t.Fatalf("export = %s; want %d cents for %s in test mode", compact(inv), paidTotalCents, j.customer)
	}
	finalized := j.stripe(t, http.MethodGet, "/v1/invoices/"+id, nil)
	if str(finalized, "collection_method") != "charge_automatically" {
		t.Fatalf("invoice collection_method = %q; want charge_automatically", str(finalized, "collection_method"))
	}
	if str(finalized, "status") == "open" {
		if field(finalized, "auto_advance") != true {
			t.Fatal("the open invoice does not have auto_advance, so Stripe would never charge it")
		}
		// Stripe picks when it first charges. Ask now as the seller; if
		// Stripe charged meanwhile, this is refused and the wait sees it paid.
		if r := j.stripeSend(http.MethodPost, "/v1/invoices/"+id+"/pay", url.Values{}); r.status != http.StatusOK {
			t.Logf("pay the invoice: %s", j.tg.redact(r.String()))
		}
	}
	eventually(t, "Stripe charges the card", 2*time.Minute, 5*time.Second, func() (bool, string) {
		got := j.stripe(t, http.MethodGet, "/v1/invoices/"+id, nil)
		return str(got, "status") == "paid" && num(got, "amount_paid") == paidTotalCents,
			"invoice " + str(got, "status")
	})
	intents, _ := field(j.stripe(t, http.MethodGet, "/v1/payment_intents?limit=10&customer="+url.QueryEscape(j.customer), nil), "data").([]any)
	if len(intents) != 1 || str(intents[0], "status") != "succeeded" || num(intents[0], "amount_received") != paidTotalCents {
		t.Fatalf("Stripe payments for the customer: %d; want one of %d cents", len(intents), paidTotalCents)
	}
	j.paymentIntentID = str(intents[0], "id")
}

// customerSeesPaidInvoice: Gregale learns of the payment and shows it to the
// seller and, with their own key, to the customer.
func (j *paidSellerJourney) customerSeesPaidInvoice(t *testing.T) {
	eventually(t, "Gregale records the payment", 3*time.Minute, 10*time.Second, func() (bool, string) {
		r := j.refreshPayment()
		if r.status != http.StatusOK {
			return false, r.String()
		}
		out := jsonBody(t, r)
		return str(out, "payment_status") == "paid" && num(out, "amount_paid_minor") == paidTotalCents, compact(out)
	})
	r := j.public(http.MethodGet, "/v1/consumer-billing/"+j.app+"/statements", j.key, nil)
	if r.status != http.StatusOK {
		t.Fatalf("customer's statements: %s", r)
	}
	statements, _ := field(jsonBody(t, r), "statements").([]any)
	if len(statements) != 1 || str(statements[0], "invoice.payment_status") != "paid" || !httpsURL(str(statements[0], "invoice.hosted_invoice_url")) {
		t.Fatalf("customer's statements = %s; want one paid invoice with its page", compact(statements))
	}
}

// notBilledTwice: billing the same period again returns the billed statement.
func (j *paidSellerJourney) notBilledTwice(t *testing.T) {
	if again := j.draft(t); str(again, "id") != j.statement {
		t.Fatalf("billing the period again drafted %s; want the billed statement %s", compact(again), j.statement)
	}
}

func (j *paidSellerJourney) customerPortalOpens(t *testing.T) {
	r := j.public(http.MethodPost, "/v1/consumer-billing/"+j.app+"/portal", j.key, map[string]string{})
	if r.status != http.StatusOK {
		t.Fatalf("customer portal: %s", r)
	}
	if u, err := url.Parse(str(jsonBody(t, r), "url")); err != nil || u.Scheme != "https" || !strings.HasSuffix(u.Host, "stripe.com") {
		t.Fatalf("portal URL host is not Stripe's: %v", err)
	}
}

// refundReachesCustomer: the seller refunds in Stripe, as the docs say, and
// the refunded usage is not billed again.
func (j *paidSellerJourney) refundReachesCustomer(t *testing.T) {
	refund := j.stripe(t, http.MethodPost, "/v1/refunds", url.Values{"payment_intent": {j.paymentIntentID}})
	if str(refund, "status") != "succeeded" || num(refund, "amount") != paidTotalCents {
		t.Fatalf("refund status %q for %v; want succeeded for %d cents", str(refund, "status"), num(refund, "amount"), paidTotalCents)
	}
	if again := j.draft(t); str(again, "id") != j.statement {
		t.Fatalf("after the refund, billing the period drafted %s; want nothing new", compact(again))
	}
}

func (j *paidSellerJourney) customerClosesAccount(t *testing.T) {
	r := j.public(http.MethodPost, "/v1/consumer-billing/"+j.app+"/close", j.key, map[string]string{})
	if r.status != http.StatusOK {
		t.Fatalf("close the account: %s", r)
	}
	eventually(t, "the closed customer's key is refused", 2*time.Minute, 3*time.Second, func() (bool, string) {
		r := fetch(http.MethodGet, j.base+"/", map[string]string{"Authorization": "Bearer " + j.key})
		return r.status == http.StatusUnauthorized, r.String()
	})
}
