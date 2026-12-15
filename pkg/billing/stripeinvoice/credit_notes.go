package stripeinvoice

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// CreditNoteDocumentMetadataKey links a Stripe credit note to the Product
// Control credit note document it issues (ADR-20261215162338), so a retry
// after a lost response finds it instead of creating a second one.
const CreditNoteDocumentMetadataKey = "gregale_document_id"

// InvoiceLine is one line of a finalized invoice.
type InvoiceLine struct {
	ID          string
	InvoiceItem string
	AmountMinor int64
}

// CreditNote is a Stripe credit note.
type CreditNote struct {
	ID                string
	Invoice           string
	Status            string
	TotalMinor        int64
	CreditAmountMinor int64
	DocumentID        string
	Livemode          bool
}

type creditNoteResponse struct {
	ID       string            `json:"id"`
	Invoice  string            `json:"invoice"`
	Status   string            `json:"status"`
	Total    int64             `json:"total"`
	Livemode bool              `json:"livemode"`
	Metadata map[string]string `json:"metadata"`
	// CustomerBalanceTransaction is the expanded balance transaction, set
	// when part of the credit went to the customer's balance; its amount is
	// negative (a credit).
	CustomerBalanceTransaction json.RawMessage `json:"customer_balance_transaction"`
}

func (r creditNoteResponse) creditNote() CreditNote {
	note := CreditNote{ID: r.ID, Invoice: r.Invoice, Status: r.Status, TotalMinor: r.Total, DocumentID: r.Metadata[CreditNoteDocumentMetadataKey], Livemode: r.Livemode}
	var txn struct {
		Amount int64 `json:"amount"`
	}
	if len(r.CustomerBalanceTransaction) > 0 && r.CustomerBalanceTransaction[0] == '{' && json.Unmarshal(r.CustomerBalanceTransaction, &txn) == nil && txn.Amount < 0 {
		note.CreditAmountMinor = -txn.Amount
	}
	return note
}

// CreditNoteDashboardURL links to a credit note in the Stripe dashboard.
func CreditNoteDashboardURL(livemode bool, creditNoteID string) string {
	if livemode {
		return "https://dashboard.stripe.com/credit_notes/" + creditNoteID
	}
	return "https://dashboard.stripe.com/test/credit_notes/" + creditNoteID
}

// ExportedLineItem finds the invoice line an export created for one
// LineMetadataKey value: the invoice item carries the metadata, and the
// invoice line names that item.
func (c *Client) ExportedLineItem(ctx context.Context, key, invoiceID, line string) (InvoiceLine, bool, error) {
	item, found, err := c.exportedItem(ctx, key, invoiceID, line)
	if err != nil || !found {
		return InvoiceLine{}, false, err
	}
	after := ""
	for page := 0; page < 10; page++ {
		q := url.Values{"limit": {"100"}}
		if after != "" {
			q.Set("starting_after", after)
		}
		var out struct {
			Data []struct {
				ID          string `json:"id"`
				InvoiceItem string `json:"invoice_item"`
				Amount      int64  `json:"amount"`
			} `json:"data"`
			HasMore bool `json:"has_more"`
		}
		if err := c.do(ctx, key, http.MethodGet, "/v1/invoices/"+url.PathEscape(invoiceID)+"/lines?"+q.Encode(), "", nil, &out); err != nil {
			return InvoiceLine{}, false, err
		}
		for _, l := range out.Data {
			if l.InvoiceItem == item {
				return InvoiceLine{ID: l.ID, InvoiceItem: l.InvoiceItem, AmountMinor: l.Amount}, true, nil
			}
		}
		if !out.HasMore || len(out.Data) == 0 {
			return InvoiceLine{}, false, nil
		}
		after = out.Data[len(out.Data)-1].ID
	}
	return InvoiceLine{}, false, fmt.Errorf("stripe invoice %s has too many lines", invoiceID)
}

func (c *Client) exportedItem(ctx context.Context, key, invoiceID, line string) (string, bool, error) {
	after := ""
	for page := 0; page < 10; page++ {
		q := url.Values{"invoice": {invoiceID}, "limit": {"100"}}
		if after != "" {
			q.Set("starting_after", after)
		}
		var out struct {
			Data []struct {
				ID       string            `json:"id"`
				Metadata map[string]string `json:"metadata"`
			} `json:"data"`
			HasMore bool `json:"has_more"`
		}
		if err := c.do(ctx, key, http.MethodGet, "/v1/invoiceitems?"+q.Encode(), "", nil, &out); err != nil {
			return "", false, err
		}
		for _, item := range out.Data {
			if item.Metadata[LineMetadataKey] == line {
				return item.ID, true, nil
			}
		}
		if !out.HasMore || len(out.Data) == 0 {
			return "", false, nil
		}
		after = out.Data[len(out.Data)-1].ID
	}
	return "", false, fmt.Errorf("stripe invoice %s has too many items", invoiceID)
}

// FindCreditNote returns the credit note on an invoice that issues a
// Product Control document, if one exists.
func (c *Client) FindCreditNote(ctx context.Context, key, invoiceID, documentID string) (CreditNote, bool, error) {
	after := ""
	for page := 0; page < 10; page++ {
		q := url.Values{"invoice": {invoiceID}, "limit": {"100"}, "expand[]": {"data.customer_balance_transaction"}}
		if after != "" {
			q.Set("starting_after", after)
		}
		var out struct {
			Data    []creditNoteResponse `json:"data"`
			HasMore bool                 `json:"has_more"`
		}
		if err := c.do(ctx, key, http.MethodGet, "/v1/credit_notes?"+q.Encode(), "", nil, &out); err != nil {
			return CreditNote{}, false, err
		}
		for _, note := range out.Data {
			if note.Metadata[CreditNoteDocumentMetadataKey] == documentID {
				return note.creditNote(), true, nil
			}
		}
		if !out.HasMore || len(out.Data) == 0 {
			return CreditNote{}, false, nil
		}
		after = out.Data[len(out.Data)-1].ID
	}
	return CreditNote{}, false, fmt.Errorf("stripe invoice %s has too many credit notes", invoiceID)
}

// CreditNoteParams credit one invoice line by AmountMinor (tax-exclusive
// under automatic tax). CreditAmountMinor is the part of the credit note's
// total that goes to the customer's balance: the part the customer has
// already paid. Gregale never refunds (ADR-20261215162338).
type CreditNoteParams struct {
	InvoiceID         string
	LineID            string
	AmountMinor       int64
	CreditAmountMinor int64
	Memo              string
	DocumentID        string
}

func (p CreditNoteParams) form(preview bool) url.Values {
	form := url.Values{}
	form.Set("invoice", p.InvoiceID)
	form.Set("lines[0][type]", "invoice_line_item")
	form.Set("lines[0][invoice_line_item]", p.LineID)
	form.Set("lines[0][amount]", strconv.FormatInt(p.AmountMinor, 10))
	if !preview {
		if p.CreditAmountMinor > 0 {
			form.Set("credit_amount", strconv.FormatInt(p.CreditAmountMinor, 10))
		}
		if p.Memo != "" {
			form.Set("memo", p.Memo)
		}
		form.Set("metadata["+CreditNoteDocumentMetadataKey+"]", p.DocumentID)
		form.Set("expand[]", "customer_balance_transaction")
	}
	return form
}

// PreviewCreditNote returns the credit note Stripe would create, without
// creating it: its total includes the line's tax.
func (c *Client) PreviewCreditNote(ctx context.Context, key string, p CreditNoteParams) (CreditNote, error) {
	var out creditNoteResponse
	err := c.do(ctx, key, http.MethodGet, "/v1/credit_notes/preview?"+p.form(true).Encode(), "", nil, &out)
	return out.creditNote(), err
}

// CreateCreditNote issues the credit note.
func (c *Client) CreateCreditNote(ctx context.Context, key, idempotencyKey string, p CreditNoteParams) (CreditNote, error) {
	var out creditNoteResponse
	err := c.do(ctx, key, http.MethodPost, "/v1/credit_notes", idempotencyKey, p.form(false), &out)
	return out.creditNote(), err
}
