package statementinvoices

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/billing/stripeinvoice"
	"github.com/onebox-faas/faas/pkg/state"
)

// creditNoteIssue is everything one credit note export needs
// (ADR-20261215162338).
type creditNoteIssue struct {
	scope     state.ProductBillingScope
	doc       api.ProductBillingDocument
	statement state.StatementInvoiceExport
	documents state.ProductBillingStore
	notes     state.ProductCreditNoteExportStore
	client    *stripeinvoice.Client
	conn      connection
}

func creditNoteConflict(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Credit note export conflict", detail)
}

// ExportProductCreditNote issues a Product Control credit note as a Stripe
// credit note on the invoice its statement was exported to
// (ADR-20261215162338). It credits the run's invoice line; the part of the
// credit the customer already paid goes to their Stripe balance. A retry
// resumes the same credit note.
func (s *Service) ExportProductCreditNote(ctx context.Context, acct state.Account, scope state.ProductBillingScope,
	documentID string) (api.ProductCreditNoteExport, *api.Problem) {
	issue, done, problem := s.creditNoteIssueContext(ctx, acct, scope, documentID)
	if problem != nil || done != nil {
		return creditNoteResponse(done), problem
	}
	invoice, problem := issue.finalizedInvoice(ctx)
	if problem != nil {
		return api.ProductCreditNoteExport{}, problem
	}
	lineKey, amount, problem := issue.creditLine(ctx)
	if problem != nil {
		return api.ProductCreditNoteExport{}, problem
	}
	row, err := issue.notes.StartProductCreditNoteExport(ctx, state.ProductCreditNoteExport{DocumentID: issue.doc.ID, AccountID: acct.ID,
		AppID: scope.AppID, TenantID: scope.TenantID, Period: scope.Period, StatementID: issue.doc.StatementID, Provider: state.BillingProviderStripe,
		ProviderInvoiceID: issue.statement.ProviderInvoiceID, Livemode: issue.statement.Livemode, Currency: issue.doc.Currency})
	if err != nil {
		return api.ProductCreditNoteExport{}, api.ErrInternal("could not record the credit note export")
	}
	if row.Status == state.ProductCreditNoteExportCompleted {
		return creditNoteResponse(&row), nil
	}
	line, note, problem := issue.issue(ctx, invoice, lineKey, amount)
	if problem != nil {
		return api.ProductCreditNoteExport{}, problem
	}
	return issue.complete(ctx, row, line, note, amount)
}

// GetProductCreditNoteExport reads a credit note's Stripe export.
func (s *Service) GetProductCreditNoteExport(ctx context.Context, acct state.Account, scope state.ProductBillingScope,
	documentID string) (api.ProductCreditNoteExport, *api.Problem) {
	stores, problem := s.productStores()
	if problem != nil {
		return api.ProductCreditNoteExport{}, problem
	}
	notes, ok := s.Host.Store().(state.ProductCreditNoteExportStore)
	if !ok || scope.AccountID != acct.ID {
		return api.ProductCreditNoteExport{}, productDocumentProblem(state.ErrNotFound)
	}
	if _, err := stores.documents.GetProductBillingDocument(ctx, scope, documentID); err != nil {
		return api.ProductCreditNoteExport{}, productDocumentProblem(err)
	}
	row, err := notes.GetProductCreditNoteExport(ctx, acct.ID, documentID)
	if errors.Is(err, state.ErrNotFound) {
		return api.ProductCreditNoteExport{}, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "the credit note has not been issued in Stripe")
	}
	if err != nil {
		return api.ProductCreditNoteExport{}, api.ErrInternal("could not load the credit note export")
	}
	return creditNoteResponse(&row), nil
}

// ProductCreditNote returns a credit note's export for the owner's document
// list, or nil before one starts.
func (s *Service) ProductCreditNote(ctx context.Context, accountID, documentID string) (*api.ProductCreditNoteExport, error) {
	notes, ok := s.Host.Store().(state.ProductCreditNoteExportStore)
	if !ok {
		return nil, nil
	}
	row, err := notes.GetProductCreditNoteExport(ctx, accountID, documentID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load product credit note export: %w", err)
	}
	out := creditNoteResponse(&row)
	return &out, nil
}

func creditNoteResponse(row *state.ProductCreditNoteExport) api.ProductCreditNoteExport {
	if row == nil {
		return api.ProductCreditNoteExport{}
	}
	out := api.ProductCreditNoteExport{DocumentID: row.DocumentID, StatementID: row.StatementID, Provider: row.Provider, InvoiceID: row.ProviderInvoiceID,
		CreditNoteID: row.ProviderCreditNoteID, Status: row.Status, Currency: row.Currency, AmountMinor: row.AmountMinor, TotalMinor: row.TotalMinor,
		CustomerBalanceMinor: row.CustomerBalanceMinor, CreatedAt: row.CreatedAt, CompletedAt: row.CompletedAt}
	if row.ProviderCreditNoteID != "" {
		out.DashboardURL = stripeinvoice.CreditNoteDashboardURL(row.Livemode, row.ProviderCreditNoteID)
	}
	return out
}

// creditNoteIssueContext loads the credit note, refuses one handed off by
// hand, returns a completed export as done, and opens the Stripe connection
// of the statement's completed Stripe export.
func (s *Service) creditNoteIssueContext(ctx context.Context, acct state.Account, scope state.ProductBillingScope,
	documentID string) (creditNoteIssue, *state.ProductCreditNoteExport, *api.Problem) {
	var issue creditNoteIssue
	stores, problem := s.productStores()
	if problem != nil {
		return issue, nil, problem
	}
	notes, ok := s.Host.Store().(state.ProductCreditNoteExportStore)
	if !ok {
		return issue, nil, api.ErrInternal("credit note exports are unavailable")
	}
	if scope.AccountID != acct.ID {
		return issue, nil, productDocumentProblem(state.ErrNotFound)
	}
	doc, err := stores.documents.GetProductBillingDocument(ctx, scope, documentID)
	if err != nil {
		return issue, nil, productDocumentProblem(err)
	}
	if doc.Kind != "credit_note" || doc.StatementID == "" {
		return issue, nil, creditNoteConflict("Only credit notes are issued this way; export statements with statements export.")
	}
	existing, err := notes.GetProductCreditNoteExport(ctx, acct.ID, doc.ID)
	switch {
	case err == nil && existing.Status == state.ProductCreditNoteExportCompleted:
		return issue, &existing, nil
	case err != nil && !errors.Is(err, state.ErrNotFound):
		return issue, nil, api.ErrInternal("could not load the credit note export")
	case errors.Is(err, state.ErrNotFound):
		if _, err := stores.documents.GetProductBillingHandoff(ctx, scope, doc.ID); err == nil {
			return issue, nil, creditNoteConflict("This credit note was handed off by hand; it is not issued in Stripe.")
		} else if !errors.Is(err, state.ErrNotFound) {
			return issue, nil, api.ErrInternal("could not load the credit note handoff")
		}
	}
	statement, err := stores.exports.GetStatementInvoiceExport(ctx, acct.ID, state.StatementSourceProductControl, doc.StatementID)
	if errors.Is(err, state.ErrNotFound) || (err == nil && (statement.Provider != state.BillingProviderStripe ||
		statement.Status != state.StatementInvoiceExportCompleted || statement.ProviderInvoiceID == "")) {
		return issue, nil, creditNoteConflict("The credit note's statement has no completed Stripe export. Hand the credit note off by hand instead.")
	}
	if err != nil {
		return issue, nil, api.ErrInternal("could not load the statement's invoice export")
	}
	client := s.stripeInvoiceClient()
	conn, problem := s.openConnection(ctx, stores.exports, acct.ID, state.BillingProviderStripe, stripeProvider{client: client})
	if problem != nil {
		return issue, nil, problem
	}
	if conn.livemode != statement.Livemode {
		return issue, nil, creditNoteConflict("Reconnect Stripe in the mode that created the statement's invoice.")
	}
	return creditNoteIssue{scope: scope, doc: doc, statement: statement, documents: stores.documents, notes: notes, client: client, conn: conn}, nil, nil
}

// finalizedInvoice reads the statement's invoice and checks it is still the
// statement's and can take a credit note.
func (i creditNoteIssue) finalizedInvoice(ctx context.Context) (stripeinvoice.InvoiceState, *api.Problem) {
	invoice, err := i.client.GetInvoice(ctx, i.conn.key, i.statement.ProviderInvoiceID)
	if err != nil {
		return invoice, stripeCallProblem(err)
	}
	if invoice.Deleted || invoice.ID != i.statement.ProviderInvoiceID || invoice.Customer != i.statement.Customer ||
		!strings.EqualFold(invoice.Currency, i.statement.Currency) || invoice.Livemode == nil || *invoice.Livemode != i.statement.Livemode ||
		invoice.SourceKind != state.StatementSourceProductControl || invoice.StatementID != i.statement.StatementID {
		return invoice, creditNoteConflict("The Stripe invoice no longer matches the credit note's statement. Check the invoice in Stripe.")
	}
	switch invoice.Status {
	case "open", "paid":
		return invoice, nil
	case "draft":
		return invoice, creditNoteConflict("The statement's Stripe invoice is still a draft. Send or finalize it before issuing a credit note.")
	}
	return invoice, creditNoteConflict(fmt.Sprintf("The statement's Stripe invoice is %s and cannot take a credit note.", invoice.Status))
}

// creditLine finds the export line the credited run belongs to and the
// credit in the currency's minor unit.
func (i creditNoteIssue) creditLine(ctx context.Context) (string, int64, *api.Problem) {
	statement, err := i.documents.GetProductBillingDocument(ctx, i.scope, i.doc.StatementID)
	if err != nil {
		return "", 0, productDocumentProblem(err)
	}
	receipt, err := i.notes.GetProductBillingReceipt(ctx, i.scope, i.doc.OperationID)
	if err != nil {
		return "", 0, api.ErrInternal("could not load the credited run's receipt")
	}
	unit, err := billing.StripeMinorUnit(i.statement.Currency)
	if err != nil {
		return "", 0, statementInvoiceProblem(err)
	}
	key, ok, err := CreditNoteLineKey(statement, receipt.Receipt, unit)
	if err != nil {
		return "", 0, statementInvoiceProblem(err)
	}
	if !ok {
		return "", 0, creditNoteConflict("The credited run has no line on the statement's invoice.")
	}
	amount := unit.FromMillicents(-i.doc.AmountMillicents)
	if amount <= 0 {
		return "", 0, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Credit too small",
			"the credit rounds to zero in the currency's smallest unit; hand it off by hand instead")
	}
	return key, amount, nil
}

// CreditNoteLineKey is the export line key (its index among the invoice's
// items) of the line that charged a receipt: the line with the receipt's
// feature, plan and admitted price.
func CreditNoteLineKey(statement api.ProductBillingDocument, receipt api.ProductOperationReceipt, unit billing.MinorUnit) (string, bool, error) {
	inv, err := billing.ProductControlStatementInvoice(statement)
	if err != nil {
		return "", false, err
	}
	label := fmt.Sprintf("successful %s runs on plan %s", receipt.Feature, receipt.Plan)
	for i, line := range inv.In(unit).Lines {
		if line.Fee == "" && line.Label == label && line.PriceMillicentsPerUnit == receipt.UnitPriceMillicents {
			return fmt.Sprint(i), true, nil
		}
	}
	return "", false, nil
}

// issue resumes the document's credit note or creates it. The idempotency key
// is the document's alone, so concurrent attempts cannot create two; a lost
// response is found again by the credit note's metadata.
func (i creditNoteIssue) issue(ctx context.Context, invoice stripeinvoice.InvoiceState, lineKey string,
	amount int64) (stripeinvoice.InvoiceLine, stripeinvoice.CreditNote, *api.Problem) {
	line, found, err := i.client.ExportedLineItem(ctx, i.conn.key, invoice.ID, lineKey)
	if err != nil {
		return line, stripeinvoice.CreditNote{}, stripeCallProblem(err)
	}
	if !found {
		return line, stripeinvoice.CreditNote{}, creditNoteConflict("The credited line is no longer on the Stripe invoice. Check the invoice in Stripe.")
	}
	note, found, err := i.client.FindCreditNote(ctx, i.conn.key, invoice.ID, i.doc.ID)
	if err != nil {
		return line, note, stripeCallProblem(err)
	}
	if found {
		return line, note, nil
	}
	if amount > line.AmountMinor {
		return line, note, creditNoteConflict("The credit exceeds its line on the Stripe invoice.")
	}
	params := stripeinvoice.CreditNoteParams{InvoiceID: invoice.ID, LineID: line.ID, AmountMinor: amount, Memo: i.doc.Reason, DocumentID: i.doc.ID}
	preview, err := i.client.PreviewCreditNote(ctx, i.conn.key, params)
	if err != nil {
		return line, note, creditNoteCallProblem(err)
	}
	params.CreditAmountMinor = CreditNoteCustomerBalance(invoice, preview.TotalMinor)
	note, err = i.client.CreateCreditNote(ctx, i.conn.key, "gregale-credit-note-"+i.doc.ID, params)
	if err != nil {
		return line, note, creditNoteCallProblem(err)
	}
	return line, note, nil
}

// CreditNoteCustomerBalance is the part of a credit note's total that goes to
// the customer's balance: what exceeds the invoice's amount remaining, all of
// it once the invoice is paid (ADR-20261215162338).
func CreditNoteCustomerBalance(invoice stripeinvoice.InvoiceState, total int64) int64 {
	if invoice.Status == "paid" {
		return total
	}
	if over := total - invoice.AmountRemaining; over > 0 {
		return over
	}
	return 0
}

func creditNoteCallProblem(err error) *api.Problem {
	var stripeErr *stripeinvoice.Error
	if errors.As(err, &stripeErr) && stripeErr.Status >= 400 && stripeErr.Status < 500 &&
		stripeErr.Status != http.StatusTooManyRequests && !errors.Is(err, stripeinvoice.ErrKeyRejected) {
		return creditNoteConflict("Stripe refused the credit note: " + stripeErr.Message + " Retry to resume it.")
	}
	return stripeCallProblem(err)
}

func (i creditNoteIssue) complete(ctx context.Context, row state.ProductCreditNoteExport, line stripeinvoice.InvoiceLine,
	note stripeinvoice.CreditNote, amount int64) (api.ProductCreditNoteExport, *api.Problem) {
	if note.ID == "" || note.DocumentID != i.doc.ID || note.CreditAmountMinor > note.TotalMinor {
		return api.ProductCreditNoteExport{}, creditNoteConflict("The Stripe credit note does not match this credit note. Check it in Stripe.")
	}
	row.ProviderCreditNoteID, row.InvoiceLineID, row.AmountMinor, row.TotalMinor, row.CustomerBalanceMinor = note.ID, line.ID, amount, note.TotalMinor, note.CreditAmountMinor
	done, err := i.notes.CompleteProductCreditNoteExport(ctx, row)
	if errors.Is(err, state.ErrConflict) {
		done, err = i.notes.GetProductCreditNoteExport(ctx, row.AccountID, row.DocumentID)
	}
	if err != nil {
		return api.ProductCreditNoteExport{}, api.ErrInternal("could not record the Stripe credit note")
	}
	if _, err := i.documents.HandoffProductBilling(ctx, i.scope, i.doc.ID, note.ID); err != nil && !errors.Is(err, state.ErrConflict) {
		return api.ProductCreditNoteExport{}, api.ErrInternal("could not record the credit note handoff")
	}
	return creditNoteResponse(&done), nil
}
