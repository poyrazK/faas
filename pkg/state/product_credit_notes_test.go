package state

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261215162338
func TestProductCreditNoteExportsMemory(t *testing.T) {
	s := NewMemStore()
	insert := func(op Operation) { s.mu.Lock(); defer s.mu.Unlock(); s.insertProductOperationLocked(op) }
	settle := func(op Operation) { s.mu.Lock(); defer s.mu.Unlock(); s.settleProductOperationLocked(op) }
	productCreditNoteExportContract(t, s, seedProductBilling(t, s, insert, settle))
}

// adr: 20261215162338
func TestProductCreditNoteExportsPostgres(t *testing.T) {
	s := newPgStore(t)
	productCreditNoteExportContract(t, s, productBillingPGFixture(t, s))
}

func productCreditNoteExportContract(t *testing.T, s productBillingTestStore, f productBillingFixture) {
	t.Helper()
	ctx := t.Context()
	notes, ok := s.(ProductCreditNoteExportStore)
	if !ok {
		t.Fatal("store does not record credit note exports")
	}
	scope, op := f.other, f.ops["bob"]
	review, err := s.ReviewProductBilling(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	statement, err := s.FinalizeProductBilling(ctx, scope, review.ReviewHash)
	if err != nil {
		t.Fatal(err)
	}
	credit, err := s.CreditProductReceipt(ctx, scope, api.ProductCreditRequest{ID: uuid.NewString(), TenantID: scope.TenantID,
		OperationID: op.ID, AmountMillicents: 4000, Reason: "service credit"})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := notes.GetProductBillingReceipt(ctx, scope, op.ID)
	if err != nil || receipt.Receipt.Feature != "export" || receipt.Receipt.Plan != "pro" || receipt.Receipt.UnitPriceMillicents != 10000 {
		t.Fatalf("receipt = %+v %v", receipt, err)
	}
	if _, err := notes.GetProductCreditNoteExport(ctx, scope.AccountID, credit.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("export before start: %v", err)
	}
	row := ProductCreditNoteExport{DocumentID: credit.ID, AccountID: scope.AccountID, AppID: scope.AppID, TenantID: scope.TenantID,
		Period: scope.Period, StatementID: statement.ID, Provider: BillingProviderStripe, ProviderInvoiceID: "in_1", Currency: "EUR"}
	foreign := row
	foreign.AccountID = uuid.NewString()
	if _, err := notes.StartProductCreditNoteExport(ctx, foreign); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign account started an export: %v", err)
	}
	bad := row
	bad.Provider = BillingProviderPaddle
	if _, err := notes.StartProductCreditNoteExport(ctx, bad); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("paddle export: %v", err)
	}
	started, err := notes.StartProductCreditNoteExport(ctx, row)
	if err != nil || started.Status != ProductCreditNoteExportPending || started.ProviderCreditNoteID != "" || started.CreatedAt.IsZero() {
		t.Fatalf("start = %+v %v", started, err)
	}
	again := row
	again.ProviderInvoiceID = "in_other"
	resumed, err := notes.StartProductCreditNoteExport(ctx, again)
	if err != nil || resumed.ProviderInvoiceID != "in_1" || resumed.Status != ProductCreditNoteExportPending {
		t.Fatalf("restart rewrote the row: %+v %v", resumed, err)
	}
	over := started
	over.ProviderCreditNoteID, over.InvoiceLineID, over.AmountMinor, over.TotalMinor, over.CustomerBalanceMinor = "cn_1", "il_1", 4, 4, 5
	if _, err := notes.CompleteProductCreditNoteExport(ctx, over); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("balance above total: %v", err)
	}
	done := started
	done.ProviderCreditNoteID, done.InvoiceLineID, done.AmountMinor, done.TotalMinor, done.CustomerBalanceMinor = "cn_1", "il_1", 4, 5, 2
	completed, err := notes.CompleteProductCreditNoteExport(ctx, done)
	if err != nil || completed.Status != ProductCreditNoteExportCompleted || completed.CompletedAt == nil || completed.ProviderCreditNoteID != "cn_1" ||
		completed.AmountMinor != 4 || completed.TotalMinor != 5 || completed.CustomerBalanceMinor != 2 {
		t.Fatalf("complete = %+v %v", completed, err)
	}
	if _, err := notes.CompleteProductCreditNoteExport(ctx, done); !errors.Is(err, ErrConflict) {
		t.Fatalf("second completion: %v", err)
	}
	got, err := notes.GetProductCreditNoteExport(ctx, scope.AccountID, credit.ID)
	if err != nil || got.Status != ProductCreditNoteExportCompleted || got.InvoiceLineID != "il_1" || got.StatementID != statement.ID {
		t.Fatalf("get = %+v %v", got, err)
	}
	if _, err := notes.GetProductCreditNoteExport(ctx, uuid.NewString(), credit.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign read: %v", err)
	}
	// Abandon keeps a completed row and deletes a pending one.
	if err := notes.AbandonProductCreditNoteExport(ctx, scope.AccountID, credit.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := notes.GetProductCreditNoteExport(ctx, scope.AccountID, credit.ID); err != nil || got.Status != ProductCreditNoteExportCompleted {
		t.Fatalf("abandon removed a completed export: %+v %v", got, err)
	}
	second, err := s.CreditProductReceipt(ctx, scope, api.ProductCreditRequest{ID: uuid.NewString(), TenantID: scope.TenantID,
		OperationID: op.ID, AmountMillicents: 1000, Reason: "service credit"})
	if err != nil {
		t.Fatal(err)
	}
	pending := row
	pending.DocumentID = second.ID
	if _, err := notes.StartProductCreditNoteExport(ctx, pending); err != nil {
		t.Fatal(err)
	}
	if err := notes.AbandonProductCreditNoteExport(ctx, uuid.NewString(), second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := notes.GetProductCreditNoteExport(ctx, scope.AccountID, second.ID); err != nil {
		t.Fatalf("foreign abandon removed the row: %v", err)
	}
	if err := notes.AbandonProductCreditNoteExport(ctx, scope.AccountID, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := notes.GetProductCreditNoteExport(ctx, scope.AccountID, second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pending export not abandoned: %v", err)
	}
}
