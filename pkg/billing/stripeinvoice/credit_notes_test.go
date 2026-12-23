package stripeinvoice

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCreditNoteRequests(t *testing.T) {
	var created url.Values
	var idem string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/invoiceitems":
			if r.URL.Query().Get("invoice") != "in_1" {
				t.Errorf("invoiceitems query = %s", r.URL.RawQuery)
			}
			if r.URL.Query().Get("starting_after") == "" {
				_, _ = io.WriteString(w, `{"data":[{"id":"ii_0","metadata":{"gregale_line":"0"}}],"has_more":true}`)
				return
			}
			_, _ = io.WriteString(w, `{"data":[{"id":"ii_1","metadata":{"gregale_line":"1"}}],"has_more":false}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/invoices/in_1/lines":
			_, _ = io.WriteString(w, `{"data":[{"id":"il_0","invoice_item":"ii_0","amount":500},{"id":"il_1","invoice_item":"ii_1","amount":1200}],"has_more":false}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/credit_notes":
			if r.URL.Query().Get("expand[]") != "data.customer_balance_transaction" {
				t.Errorf("credit_notes query = %s", r.URL.RawQuery)
			}
			_, _ = io.WriteString(w, `{"data":[{"id":"cn_other","invoice":"in_1","metadata":{"gregale_document_id":"doc-other"}},{"id":"cn_1","invoice":"in_1","status":"issued","total":330,"livemode":true,"metadata":{"gregale_document_id":"doc-1"},"customer_balance_transaction":{"id":"cbtxn_1","amount":-130}}],"has_more":false}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/credit_notes/preview":
			q := r.URL.Query()
			if q.Get("lines[0][type]") != "invoice_line_item" || q.Get("lines[0][invoice_line_item]") != "il_1" || q.Get("lines[0][amount]") != "300" || q.Get("credit_amount") != "" || q.Get("metadata[gregale_document_id]") != "" {
				t.Errorf("preview query = %s", r.URL.RawQuery)
			}
			_, _ = io.WriteString(w, `{"id":"cn_preview","invoice":"in_1","total":330,"customer_balance_transaction":null}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/credit_notes":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			created, idem = r.PostForm, r.Header.Get("Idempotency-Key")
			_, _ = io.WriteString(w, `{"id":"cn_2","invoice":"in_1","status":"issued","total":330,"metadata":{"gregale_document_id":"doc-2"},"customer_balance_transaction":"cbtxn_2"}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	ctx := context.Background()

	line, found, err := c.ExportedLineItem(ctx, "sk_test", "in_1", "1")
	if err != nil || !found || line != (InvoiceLine{ID: "il_1", InvoiceItem: "ii_1", AmountMinor: 1200}) {
		t.Fatalf("ExportedLineItem = %+v %v %v", line, found, err)
	}
	if _, found, err := c.ExportedLineItem(ctx, "sk_test", "in_1", "7"); err != nil || found {
		t.Fatalf("missing line found=%v err=%v", found, err)
	}

	note, found, err := c.FindCreditNote(ctx, "sk_test", "in_1", "doc-1")
	if err != nil || !found {
		t.Fatalf("FindCreditNote = %v %v", found, err)
	}
	if note != (CreditNote{ID: "cn_1", Invoice: "in_1", Status: "issued", TotalMinor: 330, CreditAmountMinor: 130, DocumentID: "doc-1", Livemode: true}) {
		t.Fatalf("note = %+v", note)
	}
	if _, found, err := c.FindCreditNote(ctx, "sk_test", "in_1", "doc-none"); err != nil || found {
		t.Fatalf("absent note found=%v err=%v", found, err)
	}

	params := CreditNoteParams{InvoiceID: "in_1", LineID: "il_1", AmountMinor: 300, CreditAmountMinor: 130, Memo: "Service credit", DocumentID: "doc-2"}
	preview, err := c.PreviewCreditNote(ctx, "sk_test", params)
	if err != nil || preview.TotalMinor != 330 || preview.CreditAmountMinor != 0 {
		t.Fatalf("preview = %+v %v", preview, err)
	}
	made, err := c.CreateCreditNote(ctx, "sk_test", "gregale-credit-note-doc-2", params)
	if err != nil || made.ID != "cn_2" || made.DocumentID != "doc-2" || made.CreditAmountMinor != 0 {
		t.Fatalf("created = %+v %v", made, err)
	}
	if idem != "gregale-credit-note-doc-2" {
		t.Fatalf("idempotency key = %q", idem)
	}
	for k, want := range map[string]string{"invoice": "in_1", "lines[0][invoice_line_item]": "il_1", "lines[0][amount]": "300", "credit_amount": "130", "memo": "Service credit", "metadata[gregale_document_id]": "doc-2", "expand[]": "customer_balance_transaction"} {
		if got := created.Get(k); got != want {
			t.Errorf("create %s = %q, want %q", k, got, want)
		}
	}
	if created.Has("refund_amount") || created.Has("out_of_band_amount") {
		t.Fatalf("credit note must never refund: %v", created)
	}

	params.CreditAmountMinor = 0
	if f := params.form(false); f.Has("credit_amount") {
		t.Fatalf("zero credit_amount sent: %v", f)
	}
	if !strings.HasSuffix(CreditNoteDashboardURL(false, "cn_1"), "/test/credit_notes/cn_1") || strings.Contains(CreditNoteDashboardURL(true, "cn_1"), "/test/") {
		t.Fatal("dashboard URL mode")
	}
}
