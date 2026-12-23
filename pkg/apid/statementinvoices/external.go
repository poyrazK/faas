package statementinvoices

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

// ExternalStatement is a finalized statement another apid package owns,
// such as a sandbox tool statement (ADR-20261218142233 §9), exported
// through the same provider export, handoff reservation and payment status
// as app consumer statements. Handoff records the provider invoice on the
// owner's statement; ExistingHandoff is the invoice it already names.
type ExternalStatement struct {
	Kind            string
	ID              string
	Start, End      time.Time
	ExternalRef     string
	Invoice         billing.StatementInvoice
	ExistingHandoff string
	Handoff         func(ctx context.Context, invoiceID string) error
}

// ExportExternalStatement exports st to the account's provider (default
// Stripe) for customer, or for st.ExternalRef when customer is empty.
func (s *Service) ExportExternalStatement(ctx context.Context, acct state.Account, st ExternalStatement,
	provider, customer string) (api.StatementInvoiceExportResponse, *api.Problem) {
	if provider == "" {
		provider = state.BillingProviderStripe
	}
	if !state.ValidBillingProvider(provider) {
		return api.StatementInvoiceExportResponse{}, providerProblem(http.StatusUnprocessableEntity, "Unknown billing provider",
			"provider must be stripe, paddle or lago")
	}
	exports, ok := s.Host.Store().(state.StatementInvoiceExportStore)
	if !ok {
		return api.StatementInvoiceExportResponse{}, api.ErrInternal("statement invoice exports are unavailable")
	}
	src := statementInvoiceSource{kind: st.Kind, statementID: st.ID, revision: 1, start: st.Start, end: st.End,
		requestedCustomer: customer, externalRef: st.ExternalRef, invoice: st.Invoice, existingHandoff: st.ExistingHandoff,
		handoff: st.Handoff}
	export, problem := s.exportStatementInvoice(ctx, acct, exports, src, provider)
	if problem != nil {
		return api.StatementInvoiceExportResponse{}, problem
	}
	return s.statementInvoiceExportResponse(export), nil
}

// ExternalStatementExport returns the export of statement id of kind, or
// nil before one starts.
func (s *Service) ExternalStatementExport(ctx context.Context, accountID, kind, id string) (*api.StatementInvoiceExportResponse, error) {
	exports, ok := s.Host.Store().(state.StatementInvoiceExportStore)
	if !ok {
		return nil, nil
	}
	export, err := exports.GetStatementInvoiceExport(ctx, accountID, kind, id)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load statement invoice: %w", err)
	}
	out := s.statementInvoiceExportResponse(export)
	return &out, nil
}

// StatementInvoiceProblem explains why a statement cannot become an
// invoice, as the built-in sources do.
func StatementInvoiceProblem(err error) *api.Problem { return statementInvoiceProblem(err) }
