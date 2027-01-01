package apidserver_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/billing/stripeinvoice"
	"github.com/onebox-faas/faas/pkg/state"
)

const paidSellerKey = "rk_test_51paidWXYZ"

// sellerStripe is a stand-in for the seller's Stripe account that keeps
// state across calls: customers, saved cards, invoices added up from their
// items, payments and refunds. As at Stripe, finalizing leaves an invoice
// open until collect charges it, a repeated idempotency key replays the
// first answer, and a refund leaves the invoice paid. It is our reading of
// Stripe's API; TestPaidAPISeller in tests/journeys runs against Stripe.
type sellerStripe struct {
	mu        sync.Mutex
	customers map[string]*sellerStripeCustomer
	sessions  map[string]*sellerStripeSession
	invoices  map[string]*sellerStripeInvoice
	replies   map[string]string
	refunded  map[string]int64 // by charge
	noCharges bool             // the key may not read charges
	refused   []string         // calls the stand-in does not know or refuses
}

type sellerStripeCustomer struct{ email, card string }

type sellerStripeSession struct{ customer, card string }

type sellerStripeInvoice struct {
	customer, currency, status, collection string
	metadata                               map[string]string
	advance                                bool
	total, paid                            int64
	charges                                int
	items                                  []map[string]string
	finalizedAt, paidAt                    *int64
}

func newSellerStripe() *sellerStripe {
	return &sellerStripe{customers: map[string]*sellerStripeCustomer{}, sessions: map[string]*sellerStripeSession{},
		invoices: map[string]*sellerStripeInvoice{}, replies: map[string]string{}, refunded: map[string]int64{}}
}

func (s *sellerStripe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = r.ParseForm()
	call := r.Method + " " + r.URL.Path
	if r.Header.Get("Authorization") != "Bearer "+paidSellerKey {
		s.refuse(w, call, http.StatusUnauthorized, "Invalid API Key provided")
		return
	}
	replay := r.Header.Get("Idempotency-Key")
	if reply, ok := s.replies[replay]; ok && replay != "" {
		_, _ = fmt.Fprint(w, reply)
		return
	}
	out, status, problem := s.answer(r)
	if problem != "" {
		s.refuse(w, call, status, problem)
		return
	}
	raw, _ := json.Marshal(out)
	if replay != "" {
		s.replies[replay] = string(raw)
	}
	_, _ = w.Write(raw)
}

func (s *sellerStripe) refuse(w http.ResponseWriter, call string, status int, message string) {
	s.refused = append(s.refused, call+": "+message)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"type": "invalid_request_error", "message": message}})
}

func stripeMetadata(r *http.Request) map[string]string {
	out := map[string]string{}
	for k, v := range r.PostForm {
		if name, ok := strings.CutPrefix(k, "metadata["); ok {
			out[strings.TrimSuffix(name, "]")] = v[0]
		}
	}
	return out
}

func (s *sellerStripe) answer(r *http.Request) (any, int, string) {
	path := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/"), "/")
	get := r.Method == http.MethodGet
	id := ""
	if len(path) > 1 {
		id = path[1]
	}
	switch {
	case path[0] == "customers" && (get || r.Method == http.MethodPost):
		return s.customer(r, id)
	case path[0] == "checkout" && len(path) > 1 && id == "sessions":
		return s.checkout(r, strings.Join(path[2:], ""))
	case path[0] == "billing_portal" && id == "sessions" && !get:
		if s.customers[r.PostForm.Get("customer")] == nil {
			return nil, http.StatusBadRequest, "No such customer"
		}
		return map[string]any{"id": "bps_1", "url": "https://billing.stripe.com/p/session/test_1"}, 0, ""
	case path[0] == "charges" && get:
		if s.noCharges {
			return nil, http.StatusForbidden, "The provided key does not have the required permissions"
		}
		return map[string]any{"id": id, "amount_refunded": s.refunded[id]}, 0, ""
	case path[0] == "invoiceitems":
		return s.item(r)
	case path[0] == "invoices":
		return s.invoice(r, id, strings.Join(path[min(2, len(path)):], ""))
	}
	return nil, http.StatusNotFound, "Unrecognized request URL"
}

func (s *sellerStripe) customer(r *http.Request, id string) (any, int, string) {
	if id == "" {
		id = fmt.Sprintf("cus_paid%d", len(s.customers)+1)
		s.customers[id] = &sellerStripeCustomer{email: r.PostForm.Get("email")}
	}
	c := s.customers[id]
	if c == nil {
		return nil, http.StatusNotFound, "No such customer"
	}
	if card := r.PostForm.Get("invoice_settings[default_payment_method]"); card != "" {
		c.card = card
	}
	out := map[string]any{"id": id, "email": c.email, "livemode": false}
	if c.card != "" {
		out["invoice_settings"] = map[string]any{"default_payment_method": map[string]any{"id": c.card,
			"card": map[string]any{"brand": "visa", "last4": "4242", "exp_month": 12, "exp_year": 2040}}}
	}
	return out, 0, ""
}

func (s *sellerStripe) checkout(r *http.Request, id string) (any, int, string) {
	if r.Method == http.MethodPost {
		customer := r.PostForm.Get("customer")
		if s.customers[customer] == nil || r.PostForm.Get("mode") != "setup" {
			return nil, http.StatusBadRequest, "Checkout needs a known customer and setup mode"
		}
		id = fmt.Sprintf("cs_test_%d", len(s.sessions)+1)
		s.sessions[id] = &sellerStripeSession{customer: customer}
	}
	session := s.sessions[id]
	if session == nil {
		return nil, http.StatusNotFound, "No such checkout session"
	}
	out := map[string]any{"id": id, "mode": "setup", "status": "open", "customer": session.customer, "livemode": false,
		"url": "https://checkout.stripe.com/c/pay/" + id, "setup_intent": "seti_1"}
	if session.card != "" {
		out["status"], out["url"] = "complete", nil
		out["setup_intent"] = map[string]any{"id": "seti_1", "status": "succeeded", "payment_method": session.card}
	}
	return out, 0, ""
}

func (s *sellerStripe) item(r *http.Request) (any, int, string) {
	if r.Method == http.MethodGet {
		data := []any{}
		if in := s.invoices[r.URL.Query().Get("invoice")]; in != nil {
			for i, metadata := range in.items {
				data = append(data, map[string]any{"id": fmt.Sprintf("ii_%d", i), "metadata": metadata})
			}
		}
		return map[string]any{"data": data, "has_more": false}, 0, ""
	}
	in := s.invoices[r.PostForm.Get("invoice")]
	amount, err := strconv.ParseInt(r.PostForm.Get("amount"), 10, 64)
	if in == nil || in.status != "draft" || err != nil || in.customer != r.PostForm.Get("customer") || in.currency != r.PostForm.Get("currency") {
		return nil, http.StatusBadRequest, "The item does not fit a draft invoice"
	}
	in.total += amount
	in.items = append(in.items, stripeMetadata(r))
	return map[string]any{"id": "ii"}, 0, ""
}

func (s *sellerStripe) invoice(r *http.Request, id, action string) (any, int, string) {
	if id == "" && r.Method == http.MethodGet {
		return map[string]any{"data": []any{}, "has_more": false}, 0, ""
	}
	if id == "" {
		customer := r.PostForm.Get("customer")
		if s.customers[customer] == nil {
			return nil, http.StatusBadRequest, "No such customer"
		}
		id = fmt.Sprintf("in_paid%d", len(s.invoices)+1)
		s.invoices[id] = &sellerStripeInvoice{customer: customer, currency: r.PostForm.Get("currency"), status: "draft",
			collection: r.PostForm.Get("collection_method"), metadata: stripeMetadata(r)}
	}
	in := s.invoices[id]
	if in == nil {
		return nil, http.StatusNotFound, "No such invoice"
	}
	if action == "finalize" {
		if in.status != "draft" {
			return nil, http.StatusBadRequest, "This invoice is already finalized"
		}
		at := time.Now().Unix()
		in.status, in.finalizedAt, in.advance = "open", &at, r.PostForm.Get("auto_advance") == "true"
	}
	out := map[string]any{"id": id, "livemode": false, "customer": in.customer, "currency": in.currency, "status": in.status,
		"collection_method": in.collection, "auto_advance": in.advance, "metadata": in.metadata, "total": in.total,
		"amount_due": in.total, "amount_paid": in.paid, "amount_remaining": in.total - in.paid,
		"status_transitions": map[string]any{"paid_at": in.paidAt, "finalized_at": in.finalizedAt}}
	if in.status != "draft" {
		out["hosted_invoice_url"] = "https://invoice.stripe.com/i/" + id
	}
	if in.charges > 0 {
		out["charge"] = "ch_" + id
	}
	return out, 0, ""
}

// saveCard is the customer finishing the hosted Checkout.
func (s *sellerStripe) saveCard(card string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, session := range s.sessions {
		session.card = card
	}
}

// collect charges every open invoice Stripe was told to collect. A card
// named pm_declined refuses the payment, which leaves the invoice open.
func (s *sellerStripe) collect() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, in := range s.invoices {
		card := s.customers[in.customer].card
		if in.status != "open" || !in.advance || in.collection != "charge_automatically" || card == "" || card == "pm_declined" {
			continue
		}
		at := time.Now().Unix()
		in.status, in.paid, in.paidAt = "paid", in.total, &at
		in.charges++
	}
}

func (s *sellerStripe) refund(id string, amount int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refunded["ch_"+id] += amount
}

type paidSellerFlow struct {
	t      *testing.T
	e      apidserver.TestEnv
	stripe *sellerStripe
	appID  string
	pro    string
	team   string
	start  time.Time // the first price and statements begin here
	clock  time.Time // what the invoice service takes for now
}

func paidCall[T any](f *paidSellerFlow, method, path, key string, body any, want int) T {
	f.t.Helper()
	var header map[string]string
	switch key {
	case "":
	case "public":
		header = map[string]string{"Authorization": ""}
	default:
		header = map[string]string{"Authorization": "Bearer " + key}
	}
	res := f.e.Do(f.t, method, path, body, header)
	var out T
	if res.Code != want || json.Unmarshal(res.Body.Bytes(), &out) != nil {
		f.t.Fatalf("%s %s: %d %s, want %d", method, path, res.Code, res.Body, want)
	}
	return out
}

func newPaidSellerFlow(t *testing.T) *paidSellerFlow {
	t.Helper()
	withBillingKeys(t)
	f := &paidSellerFlow{t: t, e: apidserver.Setup(t, api.PlanPro), stripe: newSellerStripe(), clock: time.Now()}
	srv := httptest.NewServer(f.stripe)
	t.Cleanup(srv.Close)
	client := &stripeinvoice.Client{BaseURL: srv.URL, HTTP: srv.Client()}
	(*f.e.S()).StatementInvoices().Stripe = client
	(*f.e.S()).StatementInvoices().Now = func() time.Time { return f.clock }
	(*f.e.S()).ConsumerSignup().Stripe = client
	(*f.e.S()).ConsumerBilling().Stripe = client
	// Prices and the sign-up's plan start at the next minute. A minute ahead,
	// the customer is on that plan and a change starts the minute after.
	(*f.e.S()).ConsumerBilling().Now = func() time.Time { return time.Now().Add(time.Minute) }
	f.appID = apidserver.MustSeedApp(t, f.e, "paid")
	for _, p := range []struct {
		name  string
		price int64
		id    *string
	}{{"pro", 50000, &f.pro}, {"team", 100000, &f.team}} {
		*p.id = paidCall[api.APIConsumerPlanResponse](f, http.MethodPost, "/v1/apps/paid/consumer-plans", "",
			api.CreateAPIConsumerPlanRequest{Name: p.name, MaxUnitsPerMonth: 1000}, http.StatusCreated).ID
		card := paidCall[api.APIConsumerRateCardResponse](f, http.MethodPost, "/v1/apps/paid/rate-cards", "",
			api.CreateAPIConsumerRateCardRequest{Currency: "USD", PriceMillicentsPerUnit: p.price, PlanID: *p.id}, http.StatusCreated)
		if f.start.IsZero() {
			f.start = card.EffectiveFrom
		}
	}
	conn := paidCall[api.BillingConnectionResponse](f, http.MethodPut, "/v1/account/billing-connections/stripe", "",
		api.PutBillingConnectionRequest{SecretKey: paidSellerKey, Collection: "charge"}, http.StatusOK)
	if conn.Livemode || conn.Collection != "charge" {
		t.Fatalf("connection = %+v", conn)
	}
	paidCall[api.ConsumerSignupSettingsResponse](f, http.MethodPut, "/v1/apps/paid/consumer-signup", "", api.PutConsumerSignupRequest{
		DisplayName: "Paid API", PlanIDs: []string{f.pro, f.team}, CustomerPlanChanges: true, CustomerClosing: true}, http.StatusOK)
	return f
}

// signUp takes a customer through the paid sign-up with card saved at
// Stripe, and returns its consumer and key.
func (f *paidSellerFlow) signUp(card string) api.CompleteConsumerSignupResponse {
	f.t.Helper()
	started := paidCall[api.CreateConsumerSignupResponse](f, http.MethodPost, "/v1/consumer-signup/paid", "public",
		api.CreateConsumerSignupRequest{Email: "buyer@example.com", Name: "Buyer", PlanID: f.pro}, http.StatusCreated)
	complete := "/v1/consumer-signup/paid/signups/" + started.ID + "/complete"
	claim := api.CompleteConsumerSignupRequest{ClaimToken: started.ClaimToken}
	early := paidCall[api.Problem](f, http.MethodPost, complete, "public", claim, http.StatusConflict)
	if early.Code != "consumer_signup_checkout_incomplete" || started.CheckoutURL == "" {
		f.t.Fatalf("sign-up without a card = %+v, checkout %q", early, started.CheckoutURL)
	}
	f.stripe.saveCard(card)
	return paidCall[api.CompleteConsumerSignupResponse](f, http.MethodPost, complete, "public", claim, http.StatusOK)
}

// use records n billed calls at a minute, as the gateway's meter does.
func (f *paidSellerFlow) use(consumer string, at time.Time, n int64) {
	f.t.Helper()
	if _, err := (*f.e.Store()).RecordAPIConsumerUsage(f.t.Context(), state.APIConsumerUsageEvent{EventID: uuid.NewString(),
		AccountID: f.e.Acct().ID, AppID: f.appID, ConsumerKey: consumer, WindowStart: at, RequestCount: n, BillableUnits: n}); err != nil {
		f.t.Fatal(err)
	}
}

// draft bills the period: 201 is a new statement, 200 an existing one.
func (f *paidSellerFlow) draft(consumer string, end time.Time, want int) api.APIConsumerUsageStatementResponse {
	f.t.Helper()
	return paidCall[api.APIConsumerUsageStatementResponse](f, http.MethodPost, "/v1/apps/paid/consumers/"+consumer+"/usage-statements", "",
		api.CreateAPIConsumerUsageStatementRequest{PeriodStart: &f.start, PeriodEnd: &end}, want)
}

// bill finalizes and exports a drafted statement.
func (f *paidSellerFlow) bill(consumer, statement string) api.StatementInvoiceExportResponse {
	f.t.Helper()
	path := "/v1/apps/paid/consumers/" + consumer + "/usage-statements/" + statement
	paidCall[api.APIConsumerUsageStatementResponse](f, http.MethodPost, path+"/finalize", "", struct{}{}, http.StatusOK)
	return paidCall[api.StatementInvoiceExportResponse](f, http.MethodPost, path+"/invoice", "", api.CreateStatementInvoiceRequest{}, http.StatusOK)
}

// sync runs the payment sync worker a day later.
func (f *paidSellerFlow) sync() {
	f.t.Helper()
	f.clock = f.clock.Add(24 * time.Hour)
	if err := (*f.e.S()).StatementInvoices().SyncOnce(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
}

// customerInvoice is the only invoice the customer sees with their own key.
func (f *paidSellerFlow) customerInvoice(key string) api.ConsumerBillingInvoice {
	f.t.Helper()
	out := paidCall[api.ConsumerBillingStatementsResponse](f, http.MethodGet, "/v1/consumer-billing/paid/statements", key, nil, http.StatusOK)
	if len(out.Statements) != 1 || out.Statements[0].Invoice == nil {
		f.t.Fatalf("customer's statements = %+v, want one with an invoice", out.Statements)
	}
	return *out.Statements[0].Invoice
}

// TestPaidSellerFlow sells an API for money from sign-up to closing: a card
// saved at Stripe, usage priced on two plans, one charge for the exact
// amount, the paid invoice shown to the customer, later usage billed alone,
// a refund and the account closed.
func TestPaidSellerFlow(t *testing.T) {
	f := newPaidSellerFlow(t)
	buyer := f.signUp("pm_visa")
	changed := paidCall[api.ConsumerBillingPlanChangeResponse](f, http.MethodPut, "/v1/consumer-billing/paid/plan", buyer.Key,
		api.ChangeConsumerBillingPlanRequest{PlanID: f.team}, http.StatusOK)

	// Two calls on pro at $0.50 and one on team at $1.00 are $2.00.
	f.use(buyer.ConsumerID, changed.EffectiveFrom.Add(-time.Minute), 2)
	f.use(buyer.ConsumerID, changed.EffectiveFrom, 1)
	end := changed.EffectiveFrom.Add(time.Minute)
	statement := f.draft(buyer.ConsumerID, end, http.StatusCreated)
	if statement.AmountDueMillicents != 200000 || statement.UnpricedUnits != 0 || statement.BillableUnits != 3 {
		t.Fatalf("statement = %+v, want 3 calls for 200000 millicents", statement)
	}
	export := f.bill(buyer.ConsumerID, statement.ID)
	if export.AmountMinor != 200 || export.Livemode || export.Collection != "charge" || f.stripe.invoices[export.InvoiceID].total != 200 {
		t.Fatalf("export = %+v, Stripe invoice = %+v; want 200 cents", export, f.stripe.invoices[export.InvoiceID])
	}

	// The invoice is not paid until Stripe has charged the card.
	f.sync()
	if got := f.customerInvoice(buyer.Key); got.PaymentStatus != "open" || got.PaidAt != nil {
		t.Fatalf("invoice before the charge = %+v, want open", got)
	}
	f.stripe.collect()
	f.sync()
	got := f.customerInvoice(buyer.Key)
	if got.PaymentStatus != "paid" || got.AmountMinor != 200 || got.PaidAt == nil || got.AmountRemainingMinor == nil ||
		*got.AmountRemainingMinor != 0 || got.HostedInvoiceURL == "" {
		t.Fatalf("invoice after the charge = %+v, want 200 cents paid", got)
	}

	// Billing the same period again charges nothing more.
	if again := f.draft(buyer.ConsumerID, end, http.StatusOK); again.ID != statement.ID {
		t.Fatalf("second draft = %+v, want the billed statement %s", again, statement.ID)
	}
	if again := f.bill(buyer.ConsumerID, statement.ID); again.InvoiceID != export.InvoiceID {
		t.Fatalf("second export = %+v, want invoice %s", again, export.InvoiceID)
	}
	// A call metered late is billed alone.
	f.use(buyer.ConsumerID, changed.EffectiveFrom, 1)
	late := f.draft(buyer.ConsumerID, end, http.StatusCreated)
	if late.ID == statement.ID || late.AmountDueMillicents != 100000 || late.BillableUnits != 1 {
		t.Fatalf("late statement = %+v, want one call for 100000 millicents", late)
	}
	lateExport := f.bill(buyer.ConsumerID, late.ID)
	f.stripe.collect()
	if first, second := f.stripe.invoices[export.InvoiceID], f.stripe.invoices[lateExport.InvoiceID]; len(f.stripe.invoices) != 2 ||
		first.charges != 1 || first.paid != 200 || second.charges != 1 || second.paid != 100 {
		t.Fatalf("Stripe invoices = %+v and %+v, want 200 and 100 cents charged once each", first, second)
	}

	portal := paidCall[api.ConsumerBillingPortalResponse](f, http.MethodPost, "/v1/consumer-billing/paid/portal", buyer.Key, struct{}{}, http.StatusOK)
	if !strings.HasPrefix(portal.URL, "https://billing.stripe.com/") {
		t.Fatalf("portal = %+v", portal)
	}

	// The seller refunds in Stripe: the invoice stays paid, the customer sees
	// the refund, and the refunded usage is not billed again.
	f.stripe.refund(export.InvoiceID, 200)
	f.sync()
	statements := paidCall[api.ConsumerBillingStatementsResponse](f, http.MethodGet, "/v1/consumer-billing/paid/statements", buyer.Key, nil, http.StatusOK)
	refunds := map[string]int64{}
	for _, st := range statements.Statements {
		if st.Invoice == nil || st.Invoice.PaymentStatus != "paid" || st.Invoice.AmountRefundedMinor == nil {
			t.Fatalf("customer's statement after the refund = %+v, want paid with a known refund", st)
		}
		refunds[st.ID] = *st.Invoice.AmountRefundedMinor
	}
	if len(refunds) != 2 || refunds[statement.ID] != 200 || refunds[late.ID] != 0 {
		t.Fatalf("refunds = %v, want 200 on %s only", refunds, statement.ID)
	}
	if again := f.draft(buyer.ConsumerID, end, http.StatusOK); again.ID != late.ID {
		t.Fatalf("draft after the refund = %+v, want nothing new", again)
	}

	paidCall[api.ConsumerBillingCloseResponse](f, http.MethodPost, "/v1/consumer-billing/paid/close", buyer.Key, struct{}{}, http.StatusOK)
	paidCall[api.Problem](f, http.MethodGet, "/v1/consumer-billing/paid", buyer.Key, nil, http.StatusUnauthorized)
	if len(f.stripe.refused) != 0 {
		t.Fatalf("Stripe refused calls: %q", f.stripe.refused)
	}
}

// TestPaidSellerFlowDeclinedCard: a declined card leaves the invoice unpaid
// for the customer and the seller until a new card is charged.
func TestPaidSellerFlowDeclinedCard(t *testing.T) {
	f := newPaidSellerFlow(t)
	buyer := f.signUp("pm_declined")
	at := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	f.use(buyer.ConsumerID, at, 3)
	export := f.bill(buyer.ConsumerID, f.draft(buyer.ConsumerID, at.Add(time.Minute), http.StatusCreated).ID)
	f.stripe.collect()
	f.sync()
	got := f.customerInvoice(buyer.Key)
	if got.PaymentStatus != "open" || got.AmountRemainingMinor == nil || *got.AmountRemainingMinor != 150 || got.PaidAt != nil {
		t.Fatalf("invoice after a declined card = %+v, want 150 cents open", got)
	}
	f.stripe.customers[f.stripe.invoices[export.InvoiceID].customer].card = "pm_visa"
	f.stripe.collect()
	f.sync()
	if got := f.customerInvoice(buyer.Key); got.PaymentStatus != "paid" || *got.AmountRemainingMinor != 0 {
		t.Fatalf("invoice after a new card = %+v, want paid", got)
	}
}

// TestPaidSellerFlowRefundChecks: a partial refund shows after a refresh, a
// key that cannot read charges keeps the payment and the last known refund,
// and a disconnected Stripe sends the owner nothing about a paid invoice.
func TestPaidSellerFlowRefundChecks(t *testing.T) {
	f := newPaidSellerFlow(t)
	buyer := f.signUp("pm_visa")
	at := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	f.use(buyer.ConsumerID, at, 4)
	statement := f.draft(buyer.ConsumerID, at.Add(time.Minute), http.StatusCreated)
	export := f.bill(buyer.ConsumerID, statement.ID)
	f.stripe.collect()
	refresh := func() api.StatementInvoiceExportResponse {
		return paidCall[api.StatementInvoiceExportResponse](f, http.MethodPost, "/v1/account/statement-invoices/"+statement.ID+"/refresh", "", nil, http.StatusOK)
	}
	f.stripe.noCharges = true
	if got := refresh(); got.PaymentStatus != "paid" || got.AmountRefundedMinor != nil {
		t.Fatalf("refresh without access to charges = %+v, want paid and no known refund", got)
	}
	f.stripe.noCharges = false
	f.stripe.refund(export.InvoiceID, 50)
	if got := refresh(); got.PaymentStatus != "paid" || got.AmountRefundedMinor == nil || *got.AmountRefundedMinor != 50 || *got.AmountPaidMinor != 200 {
		t.Fatalf("refresh after a partial refund = %+v, want 50 of 200 refunded", got)
	}
	f.stripe.noCharges = true
	f.stripe.refund(export.InvoiceID, 50)
	f.sync()
	if got := f.customerInvoice(buyer.Key); got.AmountRefundedMinor == nil || *got.AmountRefundedMinor != 50 {
		t.Fatalf("invoice after a refused check = %+v, want the last known refund of 50", got)
	}

	if res := f.e.Do(t, http.MethodDelete, "/v1/account/billing-connections/stripe", nil, nil); res.Code != http.StatusNoContent {
		t.Fatalf("disconnect: %d %s", res.Code, res.Body)
	}
	calls := len(f.stripe.refused)
	mailer := &apidserver.RecordingMailer{}
	*(*f.e.S()).Mailer() = mailer
	f.sync()
	f.sync()
	if sent := mailer.Snapshot(); len(sent) != 0 {
		t.Fatalf("emails after disconnecting = %+v, want none about a paid invoice", sent)
	}
	if got := f.customerInvoice(buyer.Key); got.PaymentStatus != "paid" || *got.AmountRefundedMinor != 50 || len(f.stripe.refused) != calls {
		t.Fatalf("invoice after disconnecting = %+v, want it unchanged and Stripe left alone", got)
	}
}
