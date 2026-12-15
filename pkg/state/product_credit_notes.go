package state

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Credit note export states (ADR-20261215162338).
const (
	ProductCreditNoteExportPending   = "pending"
	ProductCreditNoteExportCompleted = "completed"
)

// ProductCreditNoteExport is a Product Control credit note issued as a Stripe
// credit note on its statement's exported invoice (ADR-20261215162338). The
// row exists before any Stripe call, so a retry resumes it.
type ProductCreditNoteExport struct {
	DocumentID, AccountID, AppID, TenantID, Period, StatementID string
	Provider, ProviderInvoiceID, Currency, Status               string
	ProviderCreditNoteID, InvoiceLineID                         string
	Livemode                                                    bool
	// AmountMinor is the credited line amount, excluding tax; TotalMinor the
	// credit note's total; CustomerBalanceMinor the part of TotalMinor that
	// went to the customer's Stripe balance because it was already paid.
	AmountMinor, TotalMinor, CustomerBalanceMinor int64
	CreatedAt                                     time.Time
	CompletedAt                                   *time.Time
}

// ProductCreditNoteExportStore records credit notes issued in the owner's
// Stripe and reads the receipt a credit note targets.
type ProductCreditNoteExportStore interface {
	// StartProductCreditNoteExport inserts the pending row, or returns the
	// document's existing row unchanged.
	StartProductCreditNoteExport(context.Context, ProductCreditNoteExport) (ProductCreditNoteExport, error)
	GetProductCreditNoteExport(ctx context.Context, accountID, documentID string) (ProductCreditNoteExport, error)
	// CompleteProductCreditNoteExport records the Stripe credit note on a
	// pending row; ErrConflict when the row is not pending.
	CompleteProductCreditNoteExport(context.Context, ProductCreditNoteExport) (ProductCreditNoteExport, error)
	// AbandonProductCreditNoteExport deletes a pending row after Stripe
	// refused the attempt, so the credit note can be retried or handed off
	// by hand. A completed row is kept.
	AbandonProductCreditNoteExport(ctx context.Context, accountID, documentID string) error
	GetProductBillingReceipt(ctx context.Context, scope ProductBillingScope, operationID string) (api.ProductReceiptEvidence, error)
}

func validProductCreditNoteExport(e ProductCreditNoteExport) bool {
	return validProductUUID(e.DocumentID) && validProductUUID(e.TenantID) && validProductUUID(e.StatementID) &&
		e.Provider == BillingProviderStripe && e.ProviderInvoiceID != "" && len(e.ProviderInvoiceID) <= 255 && len(e.Currency) == 3
}

func validProductCreditNoteCompletion(e ProductCreditNoteExport) bool {
	return e.ProviderCreditNoteID != "" && len(e.ProviderCreditNoteID) <= 255 && e.InvoiceLineID != "" && len(e.InvoiceLineID) <= 255 &&
		e.AmountMinor > 0 && e.TotalMinor >= 0 && e.CustomerBalanceMinor >= 0 && e.CustomerBalanceMinor <= e.TotalMinor
}

func (m *MemStore) StartProductCreditNoteExport(_ context.Context, e ProductCreditNoteExport) (ProductCreditNoteExport, error) {
	if !validProductCreditNoteExport(e) {
		return ProductCreditNoteExport{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.productLocked()
	if doc, ok := d.documents[e.DocumentID]; !ok || doc.account != e.AccountID {
		return ProductCreditNoteExport{}, ErrNotFound
	}
	if existing, ok := d.creditNoteExports[e.DocumentID]; ok {
		return existing, nil
	}
	if d.creditNoteExports == nil {
		d.creditNoteExports = map[string]ProductCreditNoteExport{}
	}
	e.Status, e.ProviderCreditNoteID, e.InvoiceLineID, e.CompletedAt = ProductCreditNoteExportPending, "", "", nil
	e.AmountMinor, e.TotalMinor, e.CustomerBalanceMinor = 0, 0, 0
	e.CreatedAt = time.Now().UTC()
	d.creditNoteExports[e.DocumentID] = e
	return e, nil
}

func (m *MemStore) GetProductCreditNoteExport(_ context.Context, accountID, documentID string) (ProductCreditNoteExport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.productLocked().creditNoteExports[documentID]
	if !ok || e.AccountID != accountID {
		return ProductCreditNoteExport{}, ErrNotFound
	}
	return e, nil
}

func (m *MemStore) CompleteProductCreditNoteExport(_ context.Context, done ProductCreditNoteExport) (ProductCreditNoteExport, error) {
	if !validProductCreditNoteCompletion(done) {
		return ProductCreditNoteExport{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.productLocked()
	e, ok := d.creditNoteExports[done.DocumentID]
	if !ok || e.AccountID != done.AccountID {
		return ProductCreditNoteExport{}, ErrNotFound
	}
	if e.Status != ProductCreditNoteExportPending {
		return ProductCreditNoteExport{}, ErrConflict
	}
	now := time.Now().UTC()
	e.Status, e.ProviderCreditNoteID, e.InvoiceLineID, e.CompletedAt = ProductCreditNoteExportCompleted, done.ProviderCreditNoteID, done.InvoiceLineID, &now
	e.AmountMinor, e.TotalMinor, e.CustomerBalanceMinor = done.AmountMinor, done.TotalMinor, done.CustomerBalanceMinor
	d.creditNoteExports[e.DocumentID] = e
	return e, nil
}

func (m *MemStore) AbandonProductCreditNoteExport(_ context.Context, accountID, documentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.productLocked()
	if e, ok := d.creditNoteExports[documentID]; ok && e.AccountID == accountID && e.Status == ProductCreditNoteExportPending {
		delete(d.creditNoteExports, documentID)
	}
	return nil
}

func (m *MemStore) GetProductBillingReceipt(_ context.Context, scope ProductBillingScope, operationID string) (api.ProductReceiptEvidence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.productBillingScopeLocked(scope); err != nil {
		return api.ProductReceiptEvidence{}, err
	}
	row, ok := m.productLocked().receipts[operationID]
	if !ok || !productMemoryReceiptInScope(row, scope) {
		return api.ProductReceiptEvidence{}, ErrNotFound
	}
	return productMemoryEvidence(operationID, row), nil
}
