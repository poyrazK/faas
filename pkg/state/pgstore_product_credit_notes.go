package state

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func productCreditNoteExportFromPG(r sqlc.ProductControlCreditNoteExport) ProductCreditNoteExport {
	return ProductCreditNoteExport{
		DocumentID: pgUUIDString(r.DocumentID), AccountID: pgUUIDString(r.AccountID), AppID: pgUUIDString(r.AppID),
		TenantID: pgUUIDString(r.TenantID), Period: r.Period, StatementID: pgUUIDString(r.StatementID), Provider: r.Provider,
		ProviderInvoiceID: r.ProviderInvoiceID, Currency: r.Currency, Status: r.Status, ProviderCreditNoteID: r.ProviderCreditNoteID,
		InvoiceLineID: r.InvoiceLineID, Livemode: r.Livemode, AmountMinor: r.AmountMinor, TotalMinor: r.TotalMinor,
		CustomerBalanceMinor: r.CustomerBalanceMinor, CreatedAt: r.CreatedAt.Time.UTC(), CompletedAt: pgTimePtr(r.CompletedAt),
	}
}

func productCreditNoteAccount(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed != uuid.Nil
}

func (s *PgStore) StartProductCreditNoteExport(ctx context.Context, e ProductCreditNoteExport) (ProductCreditNoteExport, error) {
	if !validProductCreditNoteExport(e) || !productCreditNoteAccount(e.AccountID) || !productCreditNoteAccount(e.AppID) || validateProductBillingScope(ProductBillingScope{AccountID: e.AccountID, AppID: e.AppID, TenantID: e.TenantID, Period: e.Period}) != nil {
		return ProductCreditNoteExport{}, ErrInvalidArgument
	}
	row, err := sqlc.New().ProductCreditNoteExportStart(ctx, s.pool, sqlc.ProductCreditNoteExportStartParams{
		DocumentID: mustPgUUID(e.DocumentID), AccountID: mustPgUUID(e.AccountID), AppID: mustPgUUID(e.AppID), TenantID: mustPgUUID(e.TenantID),
		Period: e.Period, StatementID: mustPgUUID(e.StatementID), Provider: e.Provider, ProviderInvoiceID: e.ProviderInvoiceID,
		Livemode: e.Livemode, Currency: e.Currency})
	if errors.Is(err, pgx.ErrNoRows) {
		return ProductCreditNoteExport{}, ErrNotFound
	}
	if err != nil {
		return ProductCreditNoteExport{}, mapErr(err)
	}
	out := productCreditNoteExportFromPG(row)
	if out.AccountID != pgUUIDString(mustPgUUID(e.AccountID)) {
		return ProductCreditNoteExport{}, ErrNotFound
	}
	return out, nil
}

func (s *PgStore) AbandonProductCreditNoteExport(ctx context.Context, accountID, documentID string) error {
	if !productCreditNoteAccount(accountID) || !validProductUUID(documentID) {
		return ErrNotFound
	}
	_, err := sqlc.New().ProductCreditNoteExportAbandon(ctx, s.pool, sqlc.ProductCreditNoteExportAbandonParams{AccountID: mustPgUUID(accountID), DocumentID: mustPgUUID(documentID)})
	return mapErr(err)
}

func (s *PgStore) GetProductCreditNoteExport(ctx context.Context, accountID, documentID string) (ProductCreditNoteExport, error) {
	if !productCreditNoteAccount(accountID) || !validProductUUID(documentID) {
		return ProductCreditNoteExport{}, ErrNotFound
	}
	row, err := sqlc.New().ProductCreditNoteExportGet(ctx, s.pool, sqlc.ProductCreditNoteExportGetParams{AccountID: mustPgUUID(accountID), DocumentID: mustPgUUID(documentID)})
	if err != nil {
		return ProductCreditNoteExport{}, mapErr(err)
	}
	return productCreditNoteExportFromPG(row), nil
}

func (s *PgStore) CompleteProductCreditNoteExport(ctx context.Context, done ProductCreditNoteExport) (ProductCreditNoteExport, error) {
	if !validProductCreditNoteCompletion(done) || !productCreditNoteAccount(done.AccountID) || !validProductUUID(done.DocumentID) {
		return ProductCreditNoteExport{}, ErrInvalidArgument
	}
	row, err := sqlc.New().ProductCreditNoteExportComplete(ctx, s.pool, sqlc.ProductCreditNoteExportCompleteParams{
		CreditNoteID: done.ProviderCreditNoteID, InvoiceLineID: done.InvoiceLineID, AmountMinor: done.AmountMinor, TotalMinor: done.TotalMinor,
		CustomerBalanceMinor: done.CustomerBalanceMinor, AccountID: mustPgUUID(done.AccountID), DocumentID: mustPgUUID(done.DocumentID)})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, getErr := s.GetProductCreditNoteExport(ctx, done.AccountID, done.DocumentID); getErr != nil {
			return ProductCreditNoteExport{}, getErr
		}
		return ProductCreditNoteExport{}, ErrConflict
	}
	if err != nil {
		return ProductCreditNoteExport{}, mapErr(err)
	}
	return productCreditNoteExportFromPG(row), nil
}

func (s *PgStore) GetProductBillingReceipt(ctx context.Context, scope ProductBillingScope, operationID string) (api.ProductReceiptEvidence, error) {
	if !validProductUUID(operationID) {
		return api.ProductReceiptEvidence{}, ErrNotFound
	}
	if err := productBillingScopePG(ctx, s.pool, scope); err != nil {
		return api.ProductReceiptEvidence{}, err
	}
	return productBillingPGReceipt(ctx, s.pool, scope, operationID, false)
}
