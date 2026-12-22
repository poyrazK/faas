package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// StatementHandoffChecker reports whether ADR-238's overlap rules would
// reject a handoff of a statement, so an export or billing run can stop
// before it creates an invoice (ADR-1503). Invoice-ID reuse is not checked:
// the export chooses its own invoice ID.
type StatementHandoffChecker interface {
	StatementHandoffBlocked(ctx context.Context, accountID, sourceKind, statementID string) (bool, error)
}

// Statements counted as handed off: those with a handoff, and those whose
// invoice export reserved one before calling its provider
// (ADR-20261020211500), so two overlapping statements cannot both reach the
// provider.
const (
	consumerHandedOffSQL = `(select statement_id from api_consumer_usage_statement_handoffs
		union select statement_id from usage_statement_invoice_exports where source_kind = 'app_consumer' and handoff_reserved)`
	tenantHandedOffSQL = `(select statement_id from platform_tenant_statement_handoffs
		union select statement_id from usage_statement_invoice_exports where source_kind = 'platform_tenant' and handoff_reserved)`
)

// apiConsumerHandoffOverlapSQL is true when a handoff of another statement
// already covers part of an app consumer statement's usage. Parameters: $1
// app, $2 consumer, $3 period start, $4 period end.
const apiConsumerHandoffOverlapSQL = `exists (select 1 from ` + tenantHandedOffSQL + ` h
		  join platform_tenant_statements p on p.id = h.statement_id
		  join platform_tenant_statement_consumers c on c.statement_id = p.id
		 where c.app_id = $1::uuid and c.consumer_id = $2::uuid
		   and p.period_start < $4 and p.period_end > $3)
		or exists (select 1 from ` + consumerHandedOffSQL + ` h
		  join api_consumer_usage_statements a on a.id = h.statement_id
		 where a.app_id = $1::uuid and a.consumer_id = $2::uuid
		   and a.period_start < $4 and a.period_end > $3
		   -- Revisions of the same period are additive adjustments that
		   -- never repeat finalized units, so each may be handed off.
		   and not (a.period_start = $3 and a.period_end = $4))`

// tenantHandoffOverlapSQL is true when a handoff of another statement
// already covers a consumer, surface or JWT rule of a tenant statement in an
// overlapping window. Parameters: $1 statement, $2 period start, $3 period
// end, $4 tenant.
const tenantHandoffOverlapSQL = `exists (select 1 from ` + consumerHandedOffSQL + ` h
		  join api_consumer_usage_statements a on a.id = h.statement_id
		  join platform_tenant_statement_consumers c on c.app_id = a.app_id and c.consumer_id = a.consumer_id
		 where c.statement_id = $1::uuid and a.period_start < $3 and a.period_end > $2)
		or exists (select 1 from ` + tenantHandedOffSQL + ` h
		  join platform_tenant_statements p on p.id = h.statement_id
		  join platform_tenant_statement_consumers mine on mine.statement_id = $1::uuid
		  join platform_tenant_statement_consumers theirs on theirs.statement_id = p.id
		    and theirs.app_id = mine.app_id and theirs.consumer_id = mine.consumer_id
		 where p.period_start < $3 and p.period_end > $2
		   and not (p.platform_tenant_id = $4::uuid and p.period_start = $2 and p.period_end = $3))
		or exists (select 1 from ` + tenantHandedOffSQL + ` h
		  join platform_tenant_statements p on p.id = h.statement_id
		  join platform_tenant_statement_surfaces mine on mine.statement_id = $1::uuid
		  join platform_tenant_statement_surfaces theirs on theirs.statement_id = p.id
		    and theirs.app_id = mine.app_id and theirs.surface_id = mine.surface_id
		 where p.period_start < $3 and p.period_end > $2
		   and not (p.platform_tenant_id = $4::uuid and p.period_start = $2 and p.period_end = $3))
		or exists (select 1 from ` + tenantHandedOffSQL + ` h
		  join platform_tenant_statements p on p.id = h.statement_id
		  join platform_tenant_statement_jwt_rules mine on mine.statement_id = $1::uuid
		  join platform_tenant_statement_jwt_rules theirs on theirs.statement_id = p.id
		    and theirs.app_id = mine.app_id and theirs.authorization_rule_id = mine.authorization_rule_id
		 where p.period_start < $3 and p.period_end > $2
		   and not (p.platform_tenant_id = $4::uuid and p.period_start = $2 and p.period_end = $3))`

func (s *PgStore) StatementHandoffBlocked(ctx context.Context, accountID, sourceKind, statementID string) (bool, error) {
	return statementHandoffBlocked(ctx, s.pool, accountID, sourceKind, statementID)
}

// rowQuerier is a pool or a transaction.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func statementHandoffBlocked(ctx context.Context, q rowQuerier, accountID, sourceKind, statementID string) (bool, error) {
	var start, end time.Time
	var blocked bool
	switch sourceKind {
	case StatementSourceAppConsumer:
		var appID, consumerID string
		err := q.QueryRow(ctx, `select app_id::text, consumer_id::text, period_start, period_end
			from api_consumer_usage_statements where id = $1::uuid and account_id = $2::uuid`, statementID, accountID).
			Scan(&appID, &consumerID, &start, &end)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrNotFound
		}
		if err != nil {
			return false, fmt.Errorf("load app consumer statement: %w", err)
		}
		err = q.QueryRow(ctx, `select `+apiConsumerHandoffOverlapSQL, appID, consumerID, start, end).Scan(&blocked)
		if err != nil {
			return false, fmt.Errorf("check app consumer handoff overlap: %w", err)
		}
	case StatementSourcePlatformTenant:
		var tenantID string
		err := q.QueryRow(ctx, `select platform_tenant_id::text, period_start, period_end
			from platform_tenant_statements where id = $1::uuid and account_id = $2::uuid`, statementID, accountID).
			Scan(&tenantID, &start, &end)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrNotFound
		}
		if err != nil {
			return false, fmt.Errorf("load platform tenant statement: %w", err)
		}
		err = q.QueryRow(ctx, `select `+tenantHandoffOverlapSQL, statementID, start, end, tenantID).Scan(&blocked)
		if err != nil {
			return false, fmt.Errorf("check platform tenant handoff overlap: %w", err)
		}
	case StatementSourceProductControl:
		// These statements never overlap, but a manual handoff can win
		// while the export is being prepared. Recheck under reservation.
		var exists bool
		err := q.QueryRow(ctx, `select exists (select 1 from product_control_billing_documents
			where id = $1::uuid and account_id = $2::uuid and kind = 'statement'),
			exists (select 1 from product_control_invoice_handoffs h
			where h.document_id = $1::uuid and h.account_id = $2::uuid
			  and not exists (select 1 from usage_statement_invoice_exports e
			  where e.statement_id = h.document_id and e.account_id = h.account_id
			    and e.source_kind = 'product_control' and e.provider_invoice_id = h.external_invoice_id))`,
			statementID, accountID).Scan(&exists, &blocked)
		if err != nil {
			return false, fmt.Errorf("load product control statement: %w", err)
		}
		if !exists {
			return false, ErrNotFound
		}
	case StatementSourceSandboxTool:
		// A statement is handed off to one invoice only; one handed off to
		// an invoice no export of it made blocks the export.
		var exists bool
		err := q.QueryRow(ctx, `select exists (select 1 from sandbox_tool_statements
			where id = $1::uuid and account_id = $2::uuid),
			exists (select 1 from sandbox_tool_statements st
			where st.id = $1::uuid and st.account_id = $2::uuid and st.handoff_invoice_id is not null
			  and not exists (select 1 from usage_statement_invoice_exports e
			  where e.statement_id = st.id and e.account_id = st.account_id
			    and e.source_kind = 'sandbox_tool' and e.provider_invoice_id = st.handoff_invoice_id))`,
			statementID, accountID).Scan(&exists, &blocked)
		if err != nil {
			return false, fmt.Errorf("load sandbox tool statement: %w", err)
		}
		if !exists {
			return false, ErrNotFound
		}
	default:
		return false, ErrNotFound
	}
	return blocked, nil
}

func (m *MemStore) StatementHandoffBlocked(_ context.Context, accountID, sourceKind, statementID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch sourceKind {
	case StatementSourceAppConsumer:
		statement, ok := m.apiConsumerUsageStatements[statementID]
		if !ok || statement.AccountID != accountID {
			return false, ErrNotFound
		}
		return m.apiConsumerHandoffOverlapLocked(statement), nil
	case StatementSourcePlatformTenant:
		statement, ok := m.platformTenantStatements[statementID]
		if !ok || statement.AccountID != accountID {
			return false, ErrNotFound
		}
		return m.tenantHandoffOverlapLocked(statement), nil
	case StatementSourceProductControl:
		return m.productStatementHandoffBlockedLocked(accountID, statementID)
	case StatementSourceSandboxTool:
		return false, nil
	}
	return false, ErrNotFound
}

func (m *MemStore) productStatementExportLocked(accountID, statementID string) (StatementInvoiceExport, bool) {
	for _, e := range m.statementInvoiceExports {
		if e.AccountID == accountID && e.SourceKind == StatementSourceProductControl && e.StatementID == statementID {
			return e, true
		}
	}
	return StatementInvoiceExport{}, false
}

func (m *MemStore) productStatementHandoffBlockedLocked(accountID, statementID string) (bool, error) {
	d := m.productLocked()
	row, ok := d.documents[statementID]
	if !ok || row.account != accountID || row.document.Kind != "statement" {
		return false, ErrNotFound
	}
	handoff, recorded := d.handoffs[statementID]
	export, _ := m.productStatementExportLocked(accountID, statementID)
	return recorded && handoff.ExternalInvoiceID != export.ProviderInvoiceID, nil
}

// externalInvoiceHandedOffLocked reports whether the account already used
// invoiceID for any statement handoff.
func (m *MemStore) externalInvoiceHandedOffLocked(accountID, invoiceID string) bool {
	for _, h := range m.apiConsumerUsageStatementHandoffs {
		if h.AccountID == accountID && h.ExternalInvoiceID == invoiceID {
			return true
		}
	}
	for _, h := range m.platformTenantStatementHandoffs {
		if h.AccountID == accountID && h.ExternalInvoiceID == invoiceID {
			return true
		}
	}
	return false
}

// handedOffStatementsLocked mirrors consumerHandedOffSQL and
// tenantHandedOffSQL: statements with a handoff or a reserved export.
func (m *MemStore) handedOffStatementsLocked(kind string) []string {
	var ids []string
	if kind == StatementSourceAppConsumer {
		for _, h := range m.apiConsumerUsageStatementHandoffs {
			ids = append(ids, h.StatementID)
		}
	} else {
		for _, h := range m.platformTenantStatementHandoffs {
			ids = append(ids, h.StatementID)
		}
	}
	for _, e := range m.statementInvoiceExports {
		if e.SourceKind == kind && e.HandoffReserved {
			ids = append(ids, e.StatementID)
		}
	}
	return ids
}

// apiConsumerHandoffOverlapLocked mirrors apiConsumerHandoffOverlapSQL.
func (m *MemStore) apiConsumerHandoffOverlapLocked(statement APIConsumerUsageStatement) bool {
	for _, id := range m.handedOffStatementsLocked(StatementSourceAppConsumer) {
		other := m.apiConsumerUsageStatements[id]
		samePeriod := other.PeriodStart.Equal(statement.PeriodStart) && other.PeriodEnd.Equal(statement.PeriodEnd)
		if other.AppID == statement.AppID && other.ConsumerID == statement.ConsumerID && !samePeriod &&
			windowsOverlap(statement.PeriodStart, statement.PeriodEnd, other.PeriodStart, other.PeriodEnd) {
			return true
		}
	}
	for _, id := range m.handedOffStatementsLocked(StatementSourcePlatformTenant) {
		other := m.platformTenantStatements[id]
		if other.AccountID == statement.AccountID &&
			windowsOverlap(statement.PeriodStart, statement.PeriodEnd, other.PeriodStart, other.PeriodEnd) &&
			tenantStatementIncludesConsumer(other, statement.AppID, statement.ConsumerID) {
			return true
		}
	}
	return false
}

// tenantHandoffOverlapLocked mirrors tenantHandoffOverlapSQL.
func (m *MemStore) tenantHandoffOverlapLocked(statement PlatformTenantStatement) bool {
	for _, id := range m.handedOffStatementsLocked(StatementSourceAppConsumer) {
		other := m.apiConsumerUsageStatements[id]
		if other.AccountID == statement.AccountID &&
			windowsOverlap(statement.PeriodStart, statement.PeriodEnd, other.PeriodStart, other.PeriodEnd) &&
			tenantStatementIncludesConsumer(statement, other.AppID, other.ConsumerID) {
			return true
		}
	}
	for _, id := range m.handedOffStatementsLocked(StatementSourcePlatformTenant) {
		other := m.platformTenantStatements[id]
		if other.AccountID != statement.AccountID ||
			(other.TenantID == statement.TenantID && other.PeriodStart.Equal(statement.PeriodStart) && other.PeriodEnd.Equal(statement.PeriodEnd)) ||
			!windowsOverlap(statement.PeriodStart, statement.PeriodEnd, other.PeriodStart, other.PeriodEnd) {
			continue
		}
		for _, line := range statement.Lines {
			if tenantStatementIncludesConsumer(other, line.AppID, line.ConsumerID) ||
				tenantStatementIncludesSurface(other, line.AppID, line.SurfaceID) ||
				tenantStatementIncludesJWTAuthorizationRule(other, line.AppID, line.JWTAuthorizationRuleID) {
				return true
			}
		}
	}
	return false
}
