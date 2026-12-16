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
// resumes the same credit note. created reports whether this call completed
// the export, so the caller audits it once.
func (s *Service) ExportProductCreditNote(ctx context.Context, acct state.Account, scope state.ProductBillingScope,
	documentID string) (export api.ProductCreditNoteExport, created bool, problem *api.Problem) {
	issue, done, problem := s.creditNoteIssueContext(ctx, acct, scope, documentID)
	if problem != nil {
		return api.ProductCreditNoteExport{}, false, problem
	}
	if done != nil {
		// A completed export whose handoff was not recorded gets it now.
		if problem := issue.recordHandoff(ctx, done.ProviderCreditNoteID); problem != nil {
			return api.ProductCreditNoteExport{}, false, problem
		}
		return creditNoteResponse(done), false, nil
	}
	invoice, problem := issue.matchingInvoice(ctx)
	if problem != nil {
		return api.ProductCreditNoteExport{}, false, problem
	}
	lineKey, amount, problem := issue.creditLine(ctx)
	if problem != nil {
		return api.ProductCreditNoteExport{}, false, problem
	}
	line, found, err := issue.client.ExportedLineItem(ctx, issue.conn.key, invoice.ID, lineKey)
	if err != nil {
		return api.ProductCreditNoteExport{}, false, stripeCallProblem(err)
	}
	if !found {
		return api.ProductCreditNoteExport{}, false, creditNoteConflict("The credited line is no longer on the Stripe invoice. Check the invoice in Stripe.")
	}
	note, found, err := issue.client.FindCreditNote(ctx, issue.conn.key, invoice.ID, issue.doc.ID)
	if err != nil {
		return api.ProductCreditNoteExport{}, false, stripeCallProblem(err)
	}
	if found {
		// An earlier attempt created it and lost the response: record it.
		row, problem := issue.start(ctx, acct, scope, false)
		if problem != nil {
			return api.ProductCreditNoteExport{}, false, problem
		}
		out, problem := issue.complete(ctx, row, line, note, amount)
		return out, problem == nil, problem
	}
	params, problem := issue.prepare(ctx, invoice, line, amount)
	if problem != nil {
		// Stripe has no credit note for it, so an attempt whose response was
		// lost before Stripe saw it no longer blocks a manual handoff.
		if err := issue.notes.AbandonProductCreditNoteExport(ctx, acct.ID, issue.doc.ID); err != nil {
			return api.ProductCreditNoteExport{}, false, api.ErrInternal("could not clear the credit note export")
		}
		return api.ProductCreditNoteExport{}, false, problem
	}
	row, problem := issue.start(ctx, acct, scope, true)
	if problem != nil {
		return api.ProductCreditNoteExport{}, false, problem
	}
	note, problem = issue.create(ctx, row, params)
	if problem != nil {
		return api.ProductCreditNoteExport{}, false, problem
	}
	out, problem := issue.complete(ctx, row, line, note, amount)
	return out, problem == nil, problem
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
		return creditNoteIssue{scope: scope, doc: doc, documents: stores.documents, notes: notes}, &existing, nil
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

// matchingInvoice reads the statement's invoice and checks it is still the
// statement's. Its status is checked only before a new credit note, so a
// retry still finds one created before the invoice changed.
func (i creditNoteIssue) matchingInvoice(ctx context.Context) (stripeinvoice.InvoiceState, *api.Problem) {
	invoice, err := i.client.GetInvoice(ctx, i.conn.key, i.statement.ProviderInvoiceID)
	if err != nil {
		return invoice, stripeCallProblem(err)
	}
	if invoice.Deleted || invoice.ID != i.statement.ProviderInvoiceID || invoice.Customer != i.statement.Customer ||
		!strings.EqualFold(invoice.Currency, i.statement.Currency) || invoice.Livemode == nil || *invoice.Livemode != i.statement.Livemode ||
		invoice.SourceKind != state.StatementSourceProductControl || invoice.StatementID != i.statement.StatementID {
		return invoice, creditNoteConflict("The Stripe invoice no longer matches the credit note's statement. Check the invoice in Stripe.")
	}
	return invoice, nil
}

func invoiceTakesCreditNote(invoice stripeinvoice.InvoiceState) *api.Problem {
	switch invoice.Status {
	case "open", "paid":
		return nil
	case "draft":
		return creditNoteConflict("The statement's Stripe invoice is still a draft. Send or finalize it before issuing a credit note.")
	}
	return creditNoteConflict(fmt.Sprintf("The statement's Stripe invoice is %s and cannot take a credit note; hand the credit note off by hand instead.", invoice.Status))
}

// creditLine finds the export line the credited run belongs to and the
// credit in the currency's minor unit.
func (i creditNoteIssue) creditLine(ctx context.Context) (string, int64, *api.Problem) {
	statement, err := i.documents.GetProductBillingDocument(ctx, i.scope, i.doc.StatementID)
	if err != nil {
		return "", 0, productDocumentProblem(err)
	}
	unit, err := billing.StripeMinorUnit(i.statement.Currency)
	if err != nil {
		return "", 0, statementInvoiceProblem(err)
	}
	var key string
	var ok bool
	if i.doc.CreditTarget == api.ProductCreditTargetFee {
		// A fee credit credits the plan fee's line (amendment 1).
		key, ok, err = CreditNoteFeeLineKey(statement, unit)
	} else {
		receipt, receiptErr := i.notes.GetProductBillingReceipt(ctx, i.scope, i.doc.OperationID)
		if receiptErr != nil {
			return "", 0, api.ErrInternal("could not load the credited run's receipt")
		}
		key, ok, err = CreditNoteLineKey(statement, receipt.Receipt, -i.doc.AmountMillicents, unit)
	}
	if err != nil {
		return "", 0, statementInvoiceProblem(err)
	}
	if !ok {
		return "", 0, creditNoteConflict("The credited run or fee has no line on the statement's invoice.")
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
// feature, plan and admitted price. A credit of a usage run beyond its run
// price credits the line of its billed units instead (ADR-20261216100339),
// when that line can take it.
func CreditNoteLineKey(statement api.ProductBillingDocument, receipt api.ProductOperationReceipt, creditMillicents int64, unit billing.MinorUnit) (string, bool, error) {
	inv, err := billing.ProductControlStatementInvoice(statement)
	if err != nil {
		return "", false, err
	}
	runLabel := fmt.Sprintf("successful %s runs on plan %s", receipt.Feature, receipt.Plan)
	unitsLabel := fmt.Sprintf("%s units of %s on plan %s", receipt.Unit, receipt.Feature, receipt.Plan)
	run, units := -1, -1
	lines := inv.In(unit).Lines
	for i, line := range lines {
		switch {
		case line.Fee != "":
		case line.Label == runLabel && line.PriceMillicentsPerUnit == receipt.UnitPriceMillicents:
			run = i
		case receipt.UsageAmountMillicents > 0 && line.Label == unitsLabel && line.PriceMillicentsPerUnit == receipt.UsagePriceMillicents:
			units = i
		}
	}
	if units >= 0 && creditMillicents > receipt.UnitPriceMillicents && (run < 0 || creditMillicents <= lines[units].AmountMillicents) {
		return fmt.Sprint(units), true, nil
	}
	if run >= 0 {
		return fmt.Sprint(run), true, nil
	}
	return "", false, nil
}

// CreditNoteFeeLineKey is the export line key of the statement's plan fee
// line (ADR-20261215162338 amendment 1).
func CreditNoteFeeLineKey(statement api.ProductBillingDocument, unit billing.MinorUnit) (string, bool, error) {
	inv, err := billing.ProductControlStatementInvoice(statement)
	if err != nil {
		return "", false, err
	}
	for i, line := range inv.In(unit).Lines {
		if line.Fee == state.StatementFeeBase {
			return fmt.Sprint(i), true, nil
		}
	}
	return "", false, nil
}

// prepare checks a new credit note fits its line and invoice and previews
// it, before any row exists: a refusal here leaves nothing to clean up.
func (i creditNoteIssue) prepare(ctx context.Context, invoice stripeinvoice.InvoiceState, line stripeinvoice.InvoiceLine,
	amount int64) (stripeinvoice.CreditNoteParams, *api.Problem) {
	params := stripeinvoice.CreditNoteParams{InvoiceID: invoice.ID, LineID: line.ID, AmountMinor: amount, Memo: i.doc.Reason, DocumentID: i.doc.ID}
	if problem := invoiceTakesCreditNote(invoice); problem != nil {
		return params, problem
	}
	if amount > line.AmountMinor {
		return params, creditNoteConflict("The credit exceeds its line on the Stripe invoice; hand the credit note off by hand instead.")
	}
	preview, err := i.client.PreviewCreditNote(ctx, i.conn.key, params)
	if err != nil {
		return params, creditNoteCallProblem(err)
	}
	params.CreditAmountMinor = CreditNoteCustomerBalance(invoice, preview.TotalMinor)
	return params, nil
}

// start records the attempt before Stripe is called. Before a new credit
// note, a manual handoff that landed before the row existed refuses it; one
// after the row exists is refused by the handoff itself. A credit note Stripe
// already has is recorded regardless, and complete reports a manual handoff.
func (i creditNoteIssue) start(ctx context.Context, acct state.Account, scope state.ProductBillingScope,
	beforeCreate bool) (state.ProductCreditNoteExport, *api.Problem) {
	row, err := i.notes.StartProductCreditNoteExport(ctx, state.ProductCreditNoteExport{DocumentID: i.doc.ID, AccountID: acct.ID,
		AppID: scope.AppID, TenantID: scope.TenantID, Period: scope.Period, StatementID: i.doc.StatementID, Provider: state.BillingProviderStripe,
		ProviderInvoiceID: i.statement.ProviderInvoiceID, Livemode: i.statement.Livemode, Currency: i.doc.Currency})
	if err != nil {
		return row, api.ErrInternal("could not record the credit note export")
	}
	if !beforeCreate {
		return row, nil
	}
	handoff, err := i.documents.GetProductBillingHandoff(ctx, i.scope, i.doc.ID)
	switch {
	case err == nil && handoff.ExternalInvoiceID != row.ProviderCreditNoteID:
		_ = i.notes.AbandonProductCreditNoteExport(ctx, acct.ID, i.doc.ID)
		return row, creditNoteConflict("This credit note was handed off by hand; it is not issued in Stripe.")
	case err != nil && !errors.Is(err, state.ErrNotFound):
		return row, api.ErrInternal("could not load the credit note handoff")
	}
	return row, nil
}

// create issues the credit note. Its idempotency key names this attempt's
// row, so a lost response replays it, while an attempt Stripe refused is
// abandoned and the next one gets a fresh key.
func (i creditNoteIssue) create(ctx context.Context, row state.ProductCreditNoteExport, params stripeinvoice.CreditNoteParams) (stripeinvoice.CreditNote, *api.Problem) {
	key := fmt.Sprintf("gregale-credit-note-%s-%d", i.doc.ID, row.CreatedAt.UnixMicro())
	note, err := i.client.CreateCreditNote(ctx, i.conn.key, key, params)
	if err == nil {
		return note, nil
	}
	problem := creditNoteCallProblem(err)
	if creditNoteRefused(err) {
		if abandonErr := i.notes.AbandonProductCreditNoteExport(ctx, row.AccountID, row.DocumentID); abandonErr != nil {
			return note, api.ErrInternal("could not clear the refused credit note export")
		}
	}
	return note, problem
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

// creditNoteRefused reports a definite Stripe refusal: the request was
// rejected, so no credit note exists for it.
func creditNoteRefused(err error) bool {
	var stripeErr *stripeinvoice.Error
	return errors.As(err, &stripeErr) && stripeErr.Status >= 400 && stripeErr.Status < 500 &&
		stripeErr.Status != http.StatusTooManyRequests && stripeErr.Status != http.StatusConflict && !errors.Is(err, stripeinvoice.ErrKeyRejected)
}

func creditNoteCallProblem(err error) *api.Problem {
	var stripeErr *stripeinvoice.Error
	if creditNoteRefused(err) && errors.As(err, &stripeErr) {
		return creditNoteConflict("Stripe refused the credit note: " + stripeErr.Message + " Fix it in Stripe and retry, or hand the credit note off by hand.")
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
	if problem := i.recordHandoff(ctx, note.ID); problem != nil {
		return api.ProductCreditNoteExport{}, problem
	}
	return creditNoteResponse(&done), nil
}

// recordHandoff makes the Stripe credit note the document's handoff. A
// different handoff means the credit was also handed off by hand: both
// credits exist, and the owner must void one.
func (i creditNoteIssue) recordHandoff(ctx context.Context, creditNoteID string) *api.Problem {
	_, err := i.documents.HandoffProductBilling(ctx, i.scope, i.doc.ID, creditNoteID)
	if errors.Is(err, state.ErrConflict) {
		handoff, getErr := i.documents.GetProductBillingHandoff(ctx, i.scope, i.doc.ID)
		if getErr == nil && handoff.ExternalInvoiceID == creditNoteID {
			return nil
		}
		return creditNoteConflict(fmt.Sprintf("Stripe credit note %s was issued, but this credit note was also handed off by hand as %q. Void one of them.",
			creditNoteID, handoff.ExternalInvoiceID))
	}
	if err != nil {
		return api.ErrInternal("could not record the credit note handoff")
	}
	return nil
}
