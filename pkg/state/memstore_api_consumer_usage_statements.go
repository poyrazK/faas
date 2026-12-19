package state

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
)

// apiConsumerUsageStatementRevisionsLocked returns one exact period's
// revisions, oldest first. Callers hold m.mu.
func (m *MemStore) apiConsumerUsageStatementRevisionsLocked(accountID, appID, consumerID string, start, end time.Time) []APIConsumerUsageStatement {
	var out []APIConsumerUsageStatement
	for _, statement := range m.apiConsumerUsageStatements {
		if statement.AccountID == accountID && statement.AppID == appID && statement.ConsumerID == consumerID &&
			statement.PeriodStart.Equal(start) && statement.PeriodEnd.Equal(end) {
			out = append(out, statement)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Revision < out[j].Revision })
	return out
}

func (m *MemStore) ListAPIConsumerUsageStatementRevisions(_ context.Context, accountID, appID, consumerID string, start, end time.Time) ([]APIConsumerUsageStatement, error) {
	if accountID == "" || appID == "" || consumerID == "" {
		return nil, ErrNotFound
	}
	if !end.After(start) {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	revisions := m.apiConsumerUsageStatementRevisionsLocked(accountID, appID, consumerID, start.UTC(), end.UTC())
	out := make([]APIConsumerUsageStatement, 0, len(revisions))
	for _, statement := range revisions {
		out = append(out, cloneAPIConsumerUsageStatement(statement))
	}
	return out, nil
}

func (m *MemStore) CreateAPIConsumerUsageStatement(_ context.Context, input APIConsumerUsageStatementInput) (APIConsumerUsageStatement, bool, error) {
	input.Currency = normalizeStatementCurrency(input.Currency)
	input.PeriodStart = input.PeriodStart.UTC()
	input.PeriodEnd = input.PeriodEnd.UTC()
	input.AsOf = input.AsOf.UTC()
	if err := validateAPIConsumerUsageStatementInput(input); err != nil {
		return APIConsumerUsageStatement{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	revisions := m.apiConsumerUsageStatementRevisionsLocked(input.AccountID, input.AppID, input.ConsumerID, input.PeriodStart, input.PeriodEnd)
	if input.Revision <= len(revisions) {
		// A retry of an already-persisted plan replays that exact revision.
		return cloneAPIConsumerUsageStatement(revisions[input.Revision-1]), false, nil
	}
	if input.Revision != len(revisions)+1 {
		return APIConsumerUsageStatement{}, false, ErrConflict
	}
	if len(revisions) > 0 {
		latest := revisions[len(revisions)-1]
		if latest.Status != input.PriorStatus {
			return APIConsumerUsageStatement{}, false, ErrConflict
		}
		if err := checkAPIConsumerWaiverPlan(latest, input); err != nil {
			return APIConsumerUsageStatement{}, false, err
		}
		if err := m.checkWaiverPeriodLocked(input); err != nil {
			return APIConsumerUsageStatement{}, false, err
		}
		if latest.Status == APIConsumerUsageStatementDraft {
			if sameAPIConsumerUsageStatementSnapshot(latest, input) {
				return cloneAPIConsumerUsageStatement(latest), false, nil
			}
			latest.Status = APIConsumerUsageStatementSuperseded
			m.apiConsumerUsageStatements[latest.ID] = latest
		}
	}
	now := time.Now().UTC()
	statement := APIConsumerUsageStatement{
		ID: uuid.NewString(), AccountID: input.AccountID, AppID: input.AppID, ConsumerID: input.ConsumerID,
		PeriodStart: input.PeriodStart, PeriodEnd: input.PeriodEnd, Revision: input.Revision, Status: APIConsumerUsageStatementDraft,
		Currency: input.Currency, BillableUnits: input.BillableUnits, UnpricedUnits: input.UnpricedUnits,
		AmountMillicents: input.AmountMillicents, Priced: input.Priced,
		Buckets: append([]APIConsumerUsageStatementBucket(nil), input.Buckets...), AsOf: input.AsOf, CreatedAt: now,
		Fees: slices.Clone(input.Fees), AgentTasks: slices.Clone(input.AgentTasks), Waiver: cloneAPIConsumerUsageWaiver(input.Waiver),
	}
	m.apiConsumerUsageStatements[statement.ID] = statement
	return cloneAPIConsumerUsageStatement(statement), true, nil
}

func (m *MemStore) GetAPIConsumerUsageStatement(_ context.Context, accountID, appID, consumerID, statementID string) (APIConsumerUsageStatement, error) {
	if accountID == "" || appID == "" || consumerID == "" || statementID == "" {
		return APIConsumerUsageStatement{}, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	statement, ok := m.apiConsumerUsageStatements[statementID]
	if !ok || statement.AccountID != accountID || statement.AppID != appID || statement.ConsumerID != consumerID {
		return APIConsumerUsageStatement{}, ErrNotFound
	}
	return cloneAPIConsumerUsageStatement(statement), nil
}

func (m *MemStore) ListAPIConsumerUsageStatements(_ context.Context, accountID, appID, consumerID string) ([]APIConsumerUsageStatement, error) {
	if accountID == "" || appID == "" || consumerID == "" {
		return nil, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []APIConsumerUsageStatement
	for _, statement := range m.apiConsumerUsageStatements {
		if statement.AccountID == accountID && statement.AppID == appID && statement.ConsumerID == consumerID {
			out = append(out, cloneAPIConsumerUsageStatement(statement))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PeriodStart.Equal(out[j].PeriodStart) {
			if out[i].Revision != out[j].Revision {
				return out[i].Revision > out[j].Revision
			}
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].PeriodStart.After(out[j].PeriodStart)
	})
	return out, nil
}

func (m *MemStore) FinalizeAPIConsumerUsageStatement(_ context.Context, accountID, appID, consumerID, statementID string) (APIConsumerUsageStatement, bool, error) {
	return m.finalizeAPIConsumerUsageStatement(accountID, appID, consumerID, statementID, nil)
}

func (m *MemStore) FinalizeReviewedAPIConsumerUsageStatement(_ context.Context, accountID, appID, consumerID, statementID string, due int64) (APIConsumerUsageStatement, bool, error) {
	return m.finalizeAPIConsumerUsageStatement(accountID, appID, consumerID, statementID, &due)
}

func (m *MemStore) finalizeAPIConsumerUsageStatement(accountID, appID, consumerID, statementID string, expectedDue *int64) (APIConsumerUsageStatement, bool, error) {
	if accountID == "" || appID == "" || consumerID == "" || statementID == "" {
		return APIConsumerUsageStatement{}, false, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	statement, ok := m.apiConsumerUsageStatements[statementID]
	if !ok || statement.AccountID != accountID || statement.AppID != appID || statement.ConsumerID != consumerID {
		return APIConsumerUsageStatement{}, false, ErrNotFound
	}
	if statement.Status == APIConsumerUsageStatementFinalized {
		if expectedDue != nil && statement.AmountDueMillicents() != *expectedDue {
			return APIConsumerUsageStatement{}, false, ErrConflict
		}
		return cloneAPIConsumerUsageStatement(statement), false, nil
	}
	if statement.Status != APIConsumerUsageStatementDraft || statement.UnpricedUnits > 0 {
		return APIConsumerUsageStatement{}, false, ErrConflict
	}
	now := time.Now().UTC()
	statement.Status = APIConsumerUsageStatementFinalized
	statement.FinalizedAt = &now
	credit, applications := m.planAPIConsumerCreditsLocked(statement, now)
	statement.CreditAppliedMillicents = credit
	if expectedDue != nil && statement.AmountDueMillicents() != *expectedDue {
		return APIConsumerUsageStatement{}, false, ErrConflict
	}
	var recipients []string
	for _, hook := range m.appWebhooks {
		if hook.Scope == AppWebhookScopeApp && hook.AppID == appID && hook.AccountID == accountID && hook.Enabled &&
			(len(hook.EventFilter) == 0 || slices.Contains(hook.EventFilter, string(AppWebhookEventUsageStatementFinalized))) {
			recipients = append(recipients, hook.ID)
		}
	}
	if len(recipients) > 0 {
		payload, err := usageStatementFinalizedWebhookPayload(statement)
		if err != nil {
			return APIConsumerUsageStatement{}, false, err
		}
		sort.Strings(recipients)
		if m.appWebhookEventOutbox == nil {
			m.appWebhookEventOutbox = make(map[string]appWebhookOutboxEvent)
		}
		id := uuid.NewString()
		m.appWebhookEventOutbox[id] = appWebhookOutboxEvent{
			ID: id, AccountID: accountID, AppID: appID, Event: AppWebhookEventUsageStatementFinalized,
			SourceID: statement.ID, Payload: payload, RecipientWebhookIDs: recipients, CreatedAt: now,
		}
	}
	for _, application := range applications {
		grant := m.apiConsumerCreditGrants[application.GrantID]
		grant.RemainingMillicents -= application.AmountMillicents
		m.apiConsumerCreditGrants[grant.ID] = grant
	}
	m.apiConsumerCreditApplications = append(m.apiConsumerCreditApplications, applications...)
	m.apiConsumerUsageStatements[statement.ID] = statement
	return cloneAPIConsumerUsageStatement(statement), true, nil
}

func (m *MemStore) CreateAPIConsumerUsageStatementHandoff(_ context.Context, input APIConsumerUsageStatementHandoffInput) (APIConsumerUsageStatementHandoff, bool, error) {
	if err := validateAPIConsumerUsageStatementHandoffInput(input); err != nil {
		return APIConsumerUsageStatementHandoff{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	statement, ok := m.apiConsumerUsageStatements[input.StatementID]
	if !ok || statement.AccountID != input.AccountID || statement.AppID != input.AppID || statement.ConsumerID != input.ConsumerID {
		return APIConsumerUsageStatementHandoff{}, false, ErrNotFound
	}
	if statement.Status != APIConsumerUsageStatementFinalized {
		return APIConsumerUsageStatementHandoff{}, false, ErrConflict
	}
	if existing, ok := m.apiConsumerUsageStatementHandoffs[input.StatementID]; ok {
		if existing.ExternalInvoiceID != input.ExternalInvoiceID {
			return APIConsumerUsageStatementHandoff{}, false, ErrConflict
		}
		return cloneAPIConsumerUsageStatementHandoff(existing), false, nil
	}
	if m.externalInvoiceHandedOffLocked(input.AccountID, input.ExternalInvoiceID) || m.apiConsumerHandoffOverlapLocked(statement) {
		return APIConsumerUsageStatementHandoff{}, false, ErrConflict
	}
	handoff := APIConsumerUsageStatementHandoff{
		ID: uuid.NewString(), AccountID: input.AccountID, AppID: input.AppID,
		ConsumerID: input.ConsumerID, StatementID: input.StatementID,
		ExternalInvoiceID: input.ExternalInvoiceID, Currency: statement.Currency,
		AmountMillicents: statement.AmountMillicents, CreatedAt: time.Now().UTC(),
	}
	m.apiConsumerUsageStatementHandoffs[input.StatementID] = handoff
	return cloneAPIConsumerUsageStatementHandoff(handoff), true, nil
}

func (m *MemStore) GetAPIConsumerUsageStatementHandoff(_ context.Context, accountID, appID, consumerID, statementID string) (APIConsumerUsageStatementHandoff, error) {
	if accountID == "" || appID == "" || consumerID == "" || statementID == "" {
		return APIConsumerUsageStatementHandoff{}, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	handoff, ok := m.apiConsumerUsageStatementHandoffs[statementID]
	if !ok || handoff.AccountID != accountID || handoff.AppID != appID || handoff.ConsumerID != consumerID {
		return APIConsumerUsageStatementHandoff{}, ErrNotFound
	}
	return cloneAPIConsumerUsageStatementHandoff(handoff), nil
}
