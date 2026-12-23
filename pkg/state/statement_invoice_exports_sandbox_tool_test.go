package state_test

// adr: 20261218142233 §11 — a sandbox tool statement is handed to the
// owner's own billing provider through the statement invoice export.

import (
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestSandboxToolStatementInvoiceExportStarts(t *testing.T) {
	store := state.NewMemStore()
	export, existing, err := store.BeginStatementInvoiceExport(t.Context(), state.StatementInvoiceExport{
		AccountID: uuid.NewString(), SourceKind: state.StatementSourceSandboxTool, StatementID: uuid.NewString(),
		Provider: state.BillingProviderStripe, Customer: "cus_Grantee", Currency: "USD", AmountMinor: 125})
	if err != nil || existing || export.SourceKind != state.StatementSourceSandboxTool {
		t.Fatalf("sandbox tool export = %+v %v, %v", export, existing, err)
	}
}
