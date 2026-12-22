// adr: 20261218142233 §9 — the owner sees each grantee's month, open until
// finalized; a finalized statement exports to the owner's own billing
// provider as one invoice item per tool version and price, and the
// provider invoice becomes the statement's handoff.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/statementinvoices"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

var statementPeriod = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

func chargedStatement(id string) agentstore.SandboxToolStatement {
	st := agentstore.SandboxToolStatement{ID: id, AccountID: account, GranteeKind: api.SandboxToolGranteeAccount, GranteeID: grantee,
		GranteeLabel: granteeEmail, PeriodStart: statementPeriod, Currency: agentstore.SandboxToolStatementCurrency,
		Lines: []agentstore.SandboxToolStatementLine{
			{Tool: "analyze-report", Version: 1, PriceMillicents: 5000, Calls: 3, AmountMillicents: 15000},
			{Tool: "analyze-report", Version: 2, PriceMillicents: 2500, Calls: 2, AmountMillicents: 5000},
		}, TotalMillicents: 20000}
	if id != "" {
		at := statementPeriod.AddDate(0, 1, 1)
		st.FinalizedAt = &at
	}
	return st
}

// statementTools is a toolStore with one grantee's November.
type statementTools struct {
	*toolStore
	finalized []agentstore.SandboxToolStatement
	handoff   string
}

func (s *statementTools) SandboxToolChargeStatements(context.Context, string, time.Time) ([]agentstore.SandboxToolStatement, error) {
	return []agentstore.SandboxToolStatement{chargedStatement("")}, nil
}

func (s *statementTools) FinalizeSandboxToolStatements(_ context.Context, _ string, period, now time.Time) ([]agentstore.SandboxToolStatement, error) {
	if now.Before(period.AddDate(0, 1, 0)) {
		return nil, agentstore.ErrSandboxToolPeriodOpen
	}
	s.finalized = []agentstore.SandboxToolStatement{chargedStatement("st-1")}
	return s.finalized, nil
}

func (s *statementTools) SandboxToolStatements(context.Context, string, *time.Time) ([]agentstore.SandboxToolStatement, error) {
	return s.finalized, nil
}

func (s *statementTools) SandboxToolStatement(_ context.Context, accountID, id string) (agentstore.SandboxToolStatement, error) {
	for _, st := range s.finalized {
		if st.ID == id && accountID == account {
			return st, nil
		}
	}
	return agentstore.SandboxToolStatement{}, agentstore.ErrNotFound
}

func (s *statementTools) HandoffSandboxToolStatement(_ context.Context, _, _, invoiceID string) error {
	s.handoff = invoiceID
	return nil
}

// fakeExports records the statement it exports and hands it off.
type fakeExports struct {
	got      statementinvoices.ExternalStatement
	customer string
	exported *api.StatementInvoiceExportResponse
}

func (f *fakeExports) ExportExternalStatement(ctx context.Context, _ state.Account, st statementinvoices.ExternalStatement,
	provider, customer string) (api.StatementInvoiceExportResponse, *api.Problem) {
	f.got, f.customer = st, customer
	if err := st.Handoff(ctx, "in_123"); err != nil {
		return api.StatementInvoiceExportResponse{}, api.ErrInternal(err.Error())
	}
	f.exported = &api.StatementInvoiceExportResponse{StatementID: st.ID, Provider: provider, Status: state.StatementInvoiceExportCompleted,
		InvoiceID: "in_123"}
	return *f.exported, nil
}

func (f *fakeExports) ExternalStatementExport(context.Context, string, string, string) (*api.StatementInvoiceExportResponse, error) {
	return f.exported, nil
}

func statementRequest(t *testing.T, f *fixture, method, target, body string, serve func(*httptest.ResponseRecorder, *http.Request),
	out any) int {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if i := strings.Index(target, "/v1/sandbox-tool-statements/"); i >= 0 {
		r.SetPathValue("id", strings.Split(strings.TrimPrefix(target[i:], "/v1/sandbox-tool-statements/"), "/")[0])
	}
	w := httptest.NewRecorder()
	serve(w, r)
	_ = json.Unmarshal(w.Body.Bytes(), out)
	return w.Code
}

func TestToolStatementsFinalizeAndInvoice(t *testing.T) {
	f, ts := readyTool(t, &guest{stdout: `{"score":0.9}`})
	st := &statementTools{toolStore: ts}
	f.h.Store = st
	exports := &fakeExports{}
	f.h.ToolStatementExports = exports
	serve := func(h func(http.ResponseWriter, *http.Request, state.Account)) func(*httptest.ResponseRecorder, *http.Request) {
		return func(w *httptest.ResponseRecorder, r *http.Request) { h(w, r, pro()) }
	}

	var list api.ListSandboxToolStatementsResponse
	if code := statementRequest(t, f, http.MethodGet, "/v1/sandbox-tool-statements?period=2026-11", "", serve(f.h.ListToolStatements), &list); code != http.StatusOK ||
		len(list.Statements) != 1 || list.Statements[0].Status != api.SandboxToolStatementOpen || list.Statements[0].TotalMillicents != 20000 ||
		list.Statements[0].Grantee.Label != granteeEmail {
		t.Fatalf("open list = %d %+v", code, list)
	}
	var p api.Problem
	if statementRequest(t, f, http.MethodGet, "/v1/sandbox-tool-statements?period=11-2026", "", serve(f.h.ListToolStatements), &p); p.Code != api.CodeValidation {
		t.Fatalf("bad period = %+v", p)
	}
	p = api.Problem{}
	if statementRequest(t, f, http.MethodPost, "/v1/sandbox-tool-statements/finalize", `{"period":"2099-01"}`,
		serve(f.h.FinalizeToolStatements), &p); p.Code != api.CodeSandboxToolPeriodOpen {
		t.Fatalf("finalizing this month = %+v", p)
	}
	if code := statementRequest(t, f, http.MethodPost, "/v1/sandbox-tool-statements/finalize", `{"period":"2026-11"}`,
		serve(f.h.FinalizeToolStatements), &list); code != http.StatusOK || len(list.Statements) != 1 ||
		list.Statements[0].Status != api.SandboxToolStatementFinalized || list.Statements[0].ID != "st-1" {
		t.Fatalf("finalize = %d %+v", code, list)
	}
	// Once finalized, the open statement of the same grantee is not listed.
	if statementRequest(t, f, http.MethodGet, "/v1/sandbox-tool-statements?period=2026-11", "", serve(f.h.ListToolStatements), &list); len(list.Statements) != 1 ||
		list.Statements[0].ID != "st-1" {
		t.Fatalf("list after finalize = %+v", list)
	}

	var out api.SandboxToolStatement
	if code := statementRequest(t, f, http.MethodPost, "/v1/sandbox-tool-statements/st-1/invoice", `{"customer":"cus_42"}`,
		serve(f.h.InvoiceToolStatement), &out); code != http.StatusOK || out.Invoice == nil || out.Invoice.InvoiceID != "in_123" {
		t.Fatalf("invoice = %d %+v", code, out)
	}
	got := exports.got
	if got.Kind != state.StatementSourceSandboxTool || got.ID != "st-1" || exports.customer != "cus_42" || !got.Start.Equal(statementPeriod) ||
		!got.End.Equal(statementPeriod.AddDate(0, 1, 0)) || got.Invoice.TotalMillicents != 20000 || len(got.Invoice.Lines) != 2 ||
		got.Invoice.Currency != "USD" || st.handoff != "in_123" {
		t.Fatalf("exported %+v to %q, handoff %q", got, exports.customer, st.handoff)
	}
	for _, line := range got.Invoice.Lines {
		if !strings.HasPrefix(line.Label, "Succeeded calls of analyze-report version ") || line.Units*line.PriceMillicentsPerUnit != line.AmountMillicents {
			t.Errorf("invoice line %+v", line)
		}
	}
	p = api.Problem{}
	if statementRequest(t, f, http.MethodPost, "/v1/sandbox-tool-statements/nope/invoice", `{"customer":"cus_42"}`,
		serve(f.h.InvoiceToolStatement), &p); p.Code != api.CodeNotFound {
		t.Fatalf("unknown statement = %+v", p)
	}
}
