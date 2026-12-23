package statementinvoices

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/billing/stripeinvoice"
	"github.com/onebox-faas/faas/pkg/state"
)

const creditInvoiceID = "in_product"

// creditStripe fakes the Stripe calls a credit note export makes. Its
// preview adds 10% tax to the credited line amount.
type creditStripe struct {
	mu         sync.Mutex
	invoice    map[string]any
	notes      []map[string]any
	creates    int
	loseCreate bool
	// refuseCreate answers the next create with a Stripe 400.
	refuseCreate bool
	forms        []map[string]string
}

func (f *creditStripe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/invoices/"+creditInvoiceID:
		reply(f.invoice)
	case r.Method == http.MethodGet && r.URL.Path == "/v1/invoiceitems":
		reply(map[string]any{"data": []map[string]any{{"id": "ii_0", "metadata": map[string]string{"gregale_line": "0"}}}})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/invoices/"+creditInvoiceID+"/lines":
		reply(map[string]any{"data": []map[string]any{{"id": "il_0", "invoice_item": "ii_0", "amount": 50}}})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/credit_notes":
		reply(map[string]any{"data": f.notes})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/credit_notes/preview":
		amount, _ := strconv.ParseInt(r.URL.Query().Get("lines[0][amount]"), 10, 64)
		reply(map[string]any{"id": "cn_preview", "invoice": creditInvoiceID, "total": amount + amount/10})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/credit_notes":
		_ = r.ParseForm()
		if f.refuseCreate {
			f.refuseCreate = false
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"The invoice cannot be credited."}}`))
			return
		}
		form := map[string]string{"Idempotency-Key": r.Header.Get("Idempotency-Key")}
		for k := range r.PostForm {
			form[k] = r.PostForm.Get(k)
		}
		f.forms = append(f.forms, form)
		f.creates++
		amount, _ := strconv.ParseInt(r.PostForm.Get("lines[0][amount]"), 10, 64)
		balance, _ := strconv.ParseInt(r.PostForm.Get("credit_amount"), 10, 64)
		note := map[string]any{"id": "cn_" + strconv.Itoa(f.creates), "invoice": creditInvoiceID, "status": "issued",
			"total": amount + amount/10, "metadata": map[string]string{"gregale_document_id": r.PostForm.Get("metadata[gregale_document_id]")}}
		if balance > 0 {
			note["customer_balance_transaction"] = map[string]any{"id": "cbtxn_" + strconv.Itoa(f.creates), "amount": -balance}
		}
		f.notes = append(f.notes, note)
		if f.loseCreate {
			f.loseCreate = false
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
				return
			}
		}
		reply(note)
	default:
		http.Error(w, "unexpected Stripe operation "+r.Method+" "+r.URL.Path, http.StatusBadRequest)
	}
}

func (f *creditStripe) set(status string, remaining int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invoice["status"], f.invoice["amount_remaining"] = status, remaining
}

type creditFixture struct {
	service   *Service
	store     *state.MemStore
	stripe    *creditStripe
	account   state.Account
	scope     state.ProductBillingScope
	statement api.ProductBillingDocument
	ops       []string
}

func newCreditFixture(t *testing.T) *creditFixture {
	t.Helper()
	ctx := context.Background()
	f := &creditFixture{store: state.NewMemStore()}
	account, err := f.store.CreateAccount(ctx, uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	f.account = account
	app, err := f.store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "credited", Type: state.AppTypeApp})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := f.store.PutProductCatalog(ctx, account.ID, app.ID, api.ProductCatalogSpec{Currency: "EUR",
		Features: map[string]api.ProductFeature{"export": {Label: "Export", Operation: &api.ProductOperationBinding{Name: "export", Scope: api.DefaultEnvScope}}},
		Plans:    map[string]api.ProductPlan{"starter": {Label: "Starter", Features: map[string]api.ProductFeatureGrant{"export": {MonthlyStarts: 10, UnitPriceMillicents: 25000}}}}})
	if err != nil {
		t.Fatal(err)
	}
	tenant, _, err := f.store.CreatePlatformTenant(ctx, account.ID, "cus", "cus", 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SetProductCustomer(ctx, account.ID, app.ID, api.ProductCustomer{TenantID: tenant.ID, Plan: "starter"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	f.scope = state.ProductBillingScope{AccountID: account.ID, AppID: app.ID, TenantID: tenant.ID, Period: month.Format("2006-01")}
	for range 2 {
		id := uuid.NewString()
		f.ops = append(f.ops, id)
		f.store.SeedProductOperationForTest(state.Operation{AccountID: account.ID, PlatformTenantID: tenant.ID, AppID: app.ID,
			OperationResponse: api.OperationResponse{ID: id, State: api.OperationSucceeded, UpdatedAt: month.Add(2 * time.Hour)},
			ProductControl: &api.ProductOperationReceipt{Revision: catalog.Revision, Feature: "export", Plan: "starter", Currency: "EUR",
				Period: f.scope.Period, UnitPriceMillicents: 25000, AdmittedAt: month.Add(time.Hour)}})
	}
	review, err := f.store.ReviewProductBilling(ctx, f.scope)
	if err != nil {
		t.Fatal(err)
	}
	if f.statement, err = f.store.FinalizeProductBilling(ctx, f.scope, review.ReviewHash); err != nil {
		t.Fatal(err)
	}
	f.stripe = &creditStripe{invoice: map[string]any{"id": creditInvoiceID, "status": "draft", "customer": "cus_PRODUCT", "currency": "eur",
		"livemode": false, "total": 50, "amount_due": 50, "amount_remaining": 50,
		"metadata": map[string]string{"gregale_statement_id": f.statement.ID, "gregale_source": state.StatementSourceProductControl}}}
	server := httptest.NewServer(f.stripe)
	t.Cleanup(server.Close)
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	t.Cleanup(transport.CloseIdleConnections)
	f.service = &Service{Host: issueHost{store: f.store, accountID: account.ID}, Now: time.Now,
		Stripe: &stripeinvoice.Client{BaseURL: server.URL, HTTP: &http.Client{Transport: transport}}}
	if _, err := f.store.PutBillingConnection(ctx, state.BillingConnection{AccountID: account.ID, Provider: "stripe",
		KeyLast4: "test", SealedSecret: []byte("rk_test_fixture")}); err != nil {
		t.Fatal(err)
	}
	export, _, err := f.store.BeginStatementInvoiceExport(ctx, state.StatementInvoiceExport{AccountID: account.ID,
		SourceKind: state.StatementSourceProductControl, StatementID: f.statement.ID, Provider: "stripe",
		Customer: "cus_PRODUCT", Currency: "EUR", AmountMinor: 50})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetStatementInvoiceExportInvoice(ctx, account.ID, export.ID, creditInvoiceID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CompleteStatementInvoiceExport(ctx, account.ID, export.ID); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *creditFixture) credit(t *testing.T, op int, millicents int64) api.ProductBillingDocument {
	t.Helper()
	doc, err := f.store.CreditProductReceipt(context.Background(), f.scope, api.ProductCreditRequest{ID: uuid.NewString(),
		TenantID: f.scope.TenantID, OperationID: f.ops[op], AmountMillicents: millicents, Reason: "service credit"})
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func (f *creditFixture) export(doc api.ProductBillingDocument) (api.ProductCreditNoteExport, *api.Problem) {
	out, _, problem := f.service.ExportProductCreditNote(context.Background(), f.account, f.scope, doc.ID)
	return out, problem
}

// adr: 20261215162338
func TestProductCreditNoteExport(t *testing.T) {
	ctx := context.Background()
	f := newCreditFixture(t)

	if _, _, problem := f.service.ExportProductCreditNote(ctx, f.account, f.scope, f.statement.ID); problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("statement exported as a credit note: %+v", problem)
	}
	open := f.credit(t, 0, 12345) // 12.345 cents: 12, 13 with tax
	if _, problem := f.export(open); problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("draft invoice: %+v", problem)
	}
	if _, err := f.store.GetProductCreditNoteExport(ctx, f.account.ID, open.ID); err == nil {
		t.Fatal("a refused export left a row")
	}

	// Open with 5 cents remaining: 5 of the 13 lower what is owed, 8 go to the
	// customer's balance. The create response is lost; a retry resumes it.
	f.stripe.set("open", 5)
	f.stripe.loseCreate = true
	if _, problem := f.export(open); problem == nil {
		t.Fatal("lost response reported success")
	}
	got, created, problem := f.service.ExportProductCreditNote(ctx, f.account, f.scope, open.ID)
	if problem != nil || !created {
		t.Fatalf("resume: %+v created=%v", problem, created)
	}
	if got.Status != state.ProductCreditNoteExportCompleted || got.CreditNoteID != "cn_1" || got.AmountMinor != 12 || got.TotalMinor != 13 ||
		got.CustomerBalanceMinor != 8 || got.InvoiceID != creditInvoiceID || got.DashboardURL == "" {
		t.Fatalf("export = %+v", got)
	}
	if again, created, problem := f.service.ExportProductCreditNote(ctx, f.account, f.scope, open.ID); problem != nil || created || again.CreditNoteID != "cn_1" {
		t.Fatalf("repeat = %+v created=%v %+v", again, created, problem)
	}
	if f.stripe.creates != 1 {
		t.Fatalf("stripe credit notes = %d, want 1", f.stripe.creates)
	}
	form := f.stripe.forms[0]
	if form["lines[0][invoice_line_item]"] != "il_0" || form["credit_amount"] != "8" || !strings.HasPrefix(form["Idempotency-Key"], "gregale-credit-note-"+open.ID+"-") ||
		form["refund_amount"] != "" || form["memo"] != "service credit" {
		t.Fatalf("create form = %v", form)
	}
	handoff, err := f.store.GetProductBillingHandoff(ctx, f.scope, open.ID)
	if err != nil || handoff.ExternalInvoiceID != "cn_1" {
		t.Fatalf("handoff = %+v %v", handoff, err)
	}
	listed, err := f.service.ProductCreditNote(ctx, f.account.ID, open.ID)
	if err != nil || listed == nil || listed.CreditNoteID != "cn_1" {
		t.Fatalf("document list credit note = %+v %v", listed, err)
	}
	read, problem := f.service.GetProductCreditNoteExport(ctx, f.account, f.scope, open.ID)
	if problem != nil || read.CreditNoteID != "cn_1" {
		t.Fatalf("status = %+v %+v", read, problem)
	}

	// Paid: all of it goes to the customer's balance.
	f.stripe.set("paid", 0)
	paid := f.credit(t, 1, 20000)
	got, problem = f.export(paid)
	if problem != nil || got.AmountMinor != 20 || got.TotalMinor != 22 || got.CustomerBalanceMinor != 22 {
		t.Fatalf("paid export = %+v %+v", got, problem)
	}

	tiny := f.credit(t, 1, 400)
	if _, problem := f.export(tiny); problem == nil || problem.Status != http.StatusUnprocessableEntity {
		t.Fatalf("zero-unit credit: %+v", problem)
	}

	manual := f.credit(t, 0, 1000)
	if _, err := f.store.HandoffProductBilling(ctx, f.scope, manual.ID, "CN-by-hand"); err != nil {
		t.Fatal(err)
	}
	if _, problem := f.export(manual); problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("handed-off credit exported: %+v", problem)
	}
	// A completed export whose handoff was lost records it on retry.
	if err := f.store.DeleteProductBillingHandoffForTest(f.scope, paid.ID); err != nil {
		t.Fatal(err)
	}
	if _, problem := f.export(paid); problem != nil {
		t.Fatalf("handoff repair: %+v", problem)
	}
	if handoff, err := f.store.GetProductBillingHandoff(ctx, f.scope, paid.ID); err != nil || handoff.ExternalInvoiceID != got.CreditNoteID {
		t.Fatalf("repaired handoff = %+v %v", handoff, err)
	}

	// Stripe refuses the create: the attempt is cleared, so the credit can be
	// handed off by hand, and a retry uses a fresh idempotency key.
	refused := f.credit(t, 1, 1000)
	f.stripe.refuseCreate = true
	if _, problem := f.export(refused); problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("refused create: %+v", problem)
	}
	if _, err := f.store.GetProductCreditNoteExport(ctx, f.account.ID, refused.ID); err == nil {
		t.Fatal("refused attempt left its row")
	}
	if retried, problem := f.export(refused); problem != nil || retried.CreditNoteID != "cn_3" {
		t.Fatalf("retry after refusal = %+v %+v", retried, problem)
	}

	f.stripe.set("void", 0)
	late := f.credit(t, 0, 1000)
	if _, problem := f.export(late); problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("void invoice: %+v", problem)
	}
	if f.stripe.creates != 3 {
		t.Fatalf("stripe credit notes = %d, want 3", f.stripe.creates)
	}
	if _, err := f.store.GetProductCreditNoteExport(ctx, f.account.ID, late.ID); err == nil {
		t.Fatal("a refused export left a row that blocks the manual handoff")
	}
}

// adr: 20261215162338
func TestCreditNoteCustomerBalance(t *testing.T) {
	for _, tc := range []struct {
		status           string
		remaining, total int64
		want             int64
	}{
		{"open", 50, 13, 0}, {"open", 5, 13, 8}, {"open", 0, 13, 13}, {"paid", 0, 13, 13}, {"paid", 40, 13, 13},
	} {
		if got := CreditNoteCustomerBalance(stripeinvoice.InvoiceState{Status: tc.status, AmountRemaining: tc.remaining}, tc.total); got != tc.want {
			t.Errorf("%s remaining %d total %d = %d, want %d", tc.status, tc.remaining, tc.total, got, tc.want)
		}
	}
}

// adr: 20261215162338
func TestCreditNoteLineKey(t *testing.T) {
	line := func(plan string, price, succeeded int64) api.ProductBillingLine {
		return api.ProductBillingLine{Feature: "export", Plan: plan, UnitPriceMillicents: price, Starts: succeeded, Succeeded: succeeded, AmountMillicents: price * succeeded}
	}
	statement := api.ProductBillingDocument{Kind: "statement", Currency: "EUR", AmountMillicents: 2*1500 + 9000, Snapshot: &api.ProductBillingReview{
		Lines: []api.ProductBillingLine{line("starter", 1500, 2), line("pro", 9000, 1)}}}
	unit, err := billing.StripeMinorUnit("EUR")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		plan  string
		price int64
		key   string
		found bool
	}{{"pro", 9000, "0", true}, {"starter", 1500, "1", true}, {"starter", 9000, "", false}, {"team", 1500, "", false}} {
		key, found, err := CreditNoteLineKey(statement, api.ProductOperationReceipt{Feature: "export", Plan: tc.plan, UnitPriceMillicents: tc.price}, tc.price, unit)
		if err != nil || key != tc.key || found != tc.found {
			t.Errorf("%s at %d = %q %v %v", tc.plan, tc.price, key, found, err)
		}
	}
}

// adr: 20261215162338
func TestCreditNoteFeeLineKey(t *testing.T) {
	unit, err := billing.StripeMinorUnit("EUR")
	if err != nil {
		t.Fatal(err)
	}
	run := api.ProductBillingLine{Feature: "export", Plan: "pro", UnitPriceMillicents: 1500, Starts: 2, Succeeded: 2, AmountMillicents: 3000}
	withFee := api.ProductBillingDocument{Kind: "statement", Currency: "EUR", AmountMillicents: 3000 + 2900000, Snapshot: &api.ProductBillingReview{
		Lines: []api.ProductBillingLine{run}, Fees: []api.ProductBillingFee{{Plan: "pro", MonthlyFeeMillicents: 2900000, AmountMillicents: 2900000}}}}
	key, found, err := CreditNoteFeeLineKey(withFee, unit)
	inv, invErr := billing.ProductControlStatementInvoice(withFee)
	if invErr != nil {
		t.Fatal(invErr)
	}
	// The key is the fee line's index among the exported lines.
	if err != nil || !found || inv.In(unit).Lines[mustAtoi(t, key)].Fee != state.StatementFeeBase {
		t.Fatalf("fee line = %q %v %v; lines %+v", key, found, err, inv.In(unit).Lines)
	}
	noFee := api.ProductBillingDocument{Kind: "statement", Currency: "EUR", AmountMillicents: 3000, Snapshot: &api.ProductBillingReview{Lines: []api.ProductBillingLine{run}}}
	if _, found, err := CreditNoteFeeLineKey(noFee, unit); err != nil || found {
		t.Fatalf("statement without a fee has a fee line: %v %v", found, err)
	}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// adr: 20261216100339 — a usage run's credit beyond its run price credits
// its units' line.
func TestCreditNoteLineKeyUsageUnits(t *testing.T) {
	line := api.ProductBillingLine{Feature: "export", Plan: "pro", UnitPriceMillicents: 1000, Starts: 1, Succeeded: 1, Unit: "row", UsagePriceMillicents: 10,
		Units: 500, IncludedUnits: 0, UsageAmountMillicents: 5000, AmountMillicents: 6000}
	statement := api.ProductBillingDocument{Kind: "statement", Currency: "EUR", AmountMillicents: 6000, Snapshot: &api.ProductBillingReview{Lines: []api.ProductBillingLine{line}}}
	unit, err := billing.StripeMinorUnit("EUR")
	if err != nil {
		t.Fatal(err)
	}
	receipt := api.ProductOperationReceipt{Feature: "export", Plan: "pro", UnitPriceMillicents: 1000, Unit: "row", UsagePriceMillicents: 10, Units: 500, UsageAmountMillicents: 5000}
	inv, err := billing.ProductControlStatementInvoice(statement)
	if err != nil {
		t.Fatal(err)
	}
	lines := inv.In(unit).Lines
	for _, tc := range []struct {
		credit int64
		label  string
	}{{1000, "successful export runs on plan pro"}, {5000, "row units of export on plan pro"}, {6000, "successful export runs on plan pro"}} {
		key, found, err := CreditNoteLineKey(statement, receipt, tc.credit, unit)
		if err != nil || !found || lines[mustAtoi(t, key)].Label != tc.label {
			t.Errorf("credit %d = %q %v %v", tc.credit, key, found, err)
		}
	}
}
