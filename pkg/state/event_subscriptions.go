package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventfilter"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// EventSubscription is the durable, tenant-scoped representation of an
// internal event subscription declared by an application manifest.
type EventSubscription struct {
	AcknowledgmentLeaseSeconds int
	SchemaVersions             []string
	RoutingRetryPolicy         *api.EventRoutingRetryPolicy
	ID                         string
	AccountID                  string
	AppID                      string
	Source                     string
	Type                       string
	Filter                     json.RawMessage
	Enabled                    bool
	// DeploymentScope is the project environment the subscription receives
	// events of; empty is the app's production scope. EnvironmentID is set
	// for any other environment (ADR-20261104120000).
	DeploymentScope string
	EnvironmentID   string
	// ClonePaused marks a copy a full environment clone made disabled from
	// an enabled source subscription; resuming the stage's automation enables
	// it, and any explicit enable or disable clears it.
	ClonePaused bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// EventSubscriptionScopeStore installs a subscription into one environment
// of its app (ADR-20261104120000). Production, by any of its names, is the
// empty scope every existing subscription has.
type EventSubscriptionScopeStore interface {
	UpsertEventSubscriptionInScope(ctx context.Context, accountID, appID, scope, source, typ string, filter json.RawMessage) (EventSubscription, bool, error)
}

// EventSubscriptionStore is optional on Store implementations so existing
// test doubles and external integrations do not need to grow immediately.
type EventSubscriptionStore interface {
	ListEventSubscriptionsForApp(context.Context, string) ([]EventSubscription, error)
	ListEnabledEventSubscriptionsForAccount(context.Context, string) ([]EventSubscription, error)
	UpsertEventSubscription(context.Context, string, string, string, string, json.RawMessage) (EventSubscription, bool, error)
	DeleteEventSubscription(context.Context, string, string, string) error
}

// EventSubscriptionMatcherStore exposes the bounded candidate lookup used by
// schedd fan-out. Implementations keep the legacy account-wide reader above
// for compatibility with older callers and test doubles.
type EventSubscriptionMatcherStore interface {
	ListMatchingEventSubscriptionsForAccount(context.Context, string, string, string, EventSubscriptionCursor, int) ([]EventSubscription, error)
}

// EventDeliveryStore exposes the bounded, app-scoped read used by the
// customer event-delivery inspection surface. Implementations only return
// original and replay invocations carrying the canonical event identity
// headers; ordinary invocations therefore stay out of this view. The optional
// source and ID filters select one identity, while an ID-only filter may match
// several sources.
type EventDeliveryStore interface {
	ListEventDeliveriesForApp(context.Context, string, int, string, string, string, string) ([]Invocation, error)
}

// EventSubscriptionCursor is the stable keyset cursor for candidate pages.
// A zero cursor requests the first page.
type EventSubscriptionCursor struct {
	CreatedAt time.Time
	ID        string
}

func normalizeEventSubscriptionFilter(filter json.RawMessage) ([]byte, error) {
	trimmed := bytes.TrimSpace(filter)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []byte("{}"), nil
	}
	// Decode numbers as json.Number: through float64 a filter on an integer
	// above 2^53 was stored rounded and matched the wrong events
	// (ADR-20261031130000).
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, errors.New("event subscription filter must be one JSON object")
	}
	if _, ok := value.(map[string]any); !ok {
		return nil, errors.New("event subscription filter must be a JSON object")
	}
	return json.Marshal(value)
}

// normalizeNewEventSubscriptionFilter is the store backstop for the
// subscription filter caps the manifest validator applies (events hunt #9):
// every recipient snapshot copies the filter, so an unbounded one amplified
// storage per event. A cap failure is an *eventfilter.BoundError.
func normalizeNewEventSubscriptionFilter(filter json.RawMessage) ([]byte, error) {
	if err := eventfilter.ValidateBoundedFilter(filter, api.EventSubscriptionFilterMaxBytes, api.EventSubscriptionFilterMaxDepth); err != nil {
		return nil, err
	}
	return normalizeEventSubscriptionFilter(filter)
}

func eventSubscriptionFromSQL(row sqlc.EventSubscription) EventSubscription {
	return EventSubscription{
		AcknowledgmentLeaseSeconds: int(row.AcknowledgmentLeaseSeconds), SchemaVersions: append([]string(nil), row.SchemaVersions...), RoutingRetryPolicy: decodeEventRoutingRetryPolicy(row.RoutingRetryPolicy),
		ID:        uuidFromPgtype(row.ID).String(),
		AccountID: uuidFromPgtype(row.AccountID).String(),
		AppID:     uuidFromPgtype(row.AppID).String(),
		Source:    row.Source,
		Type:      row.Type,
		Filter:    append(json.RawMessage(nil), row.Filter...),
		Enabled:   row.Enabled,
		CreatedAt: timeFromPgtype(row.CreatedAt),
		UpdatedAt: timeFromPgtype(row.UpdatedAt),

		DeploymentScope: row.DeploymentScope,
		EnvironmentID:   uuidString(row.EnvironmentID),
		ClonePaused:     row.ClonePaused,
	}
}

func eventSubscriptionFromUpsert(row sqlc.UpsertEventSubscriptionRow) EventSubscription {
	return EventSubscription{
		AcknowledgmentLeaseSeconds: int(row.AcknowledgmentLeaseSeconds), SchemaVersions: append([]string(nil), row.SchemaVersions...), RoutingRetryPolicy: decodeEventRoutingRetryPolicy(row.RoutingRetryPolicy),
		ID:        uuidFromPgtype(row.ID).String(),
		AccountID: uuidFromPgtype(row.AccountID).String(),
		AppID:     uuidFromPgtype(row.AppID).String(),
		Source:    row.Source,
		Type:      row.Type,
		Filter:    append(json.RawMessage(nil), row.Filter...),
		Enabled:   row.Enabled,
		CreatedAt: timeFromPgtype(row.CreatedAt),
		UpdatedAt: timeFromPgtype(row.UpdatedAt),

		DeploymentScope: row.DeploymentScope,
		EnvironmentID:   uuidString(row.EnvironmentID),
	}
}

// ListEventSubscriptionsForApp returns subscriptions in stable creation order.
func (s *PgStore) ListEventSubscriptionsForApp(ctx context.Context, appID string) ([]EventSubscription, error) {
	rows, err := sqlc.New().ListEventSubscriptionsForApp(ctx, s.pool, mustPgUUID(appID))
	if err != nil {
		return nil, err
	}
	out := make([]EventSubscription, len(rows))
	for i, row := range rows {
		out[i] = eventSubscriptionFromSQL(row)
	}
	return out, nil
}

func (s *PgStore) ListEnabledEventSubscriptionsForAccount(ctx context.Context, accountID string) ([]EventSubscription, error) {
	rows, err := sqlc.New().ListEnabledEventSubscriptionsForAccount(ctx, s.pool, mustPgUUID(accountID))
	if err != nil {
		return nil, err
	}
	out := make([]EventSubscription, len(rows))
	for i, row := range rows {
		out[i] = eventSubscriptionFromSQL(row)
	}
	return out, nil
}

// ListMatchingEventSubscriptionsForAccount returns enabled subscriptions whose
// source/type patterns could match the supplied event. Filter JSON is still
// evaluated by the scheduler's authoritative matcher after this candidate
// lookup. Results are keyset paged in creation order.
func (s *PgStore) ListMatchingEventSubscriptionsForAccount(ctx context.Context, accountID, source, typ string, cursor EventSubscriptionCursor, limit int) ([]EventSubscription, error) {
	if limit <= 0 {
		limit = 256
	}
	if limit > 1000 {
		limit = 1000
	}
	rows, err := sqlc.New().ListMatchingEventSubscriptionsForAccount(ctx, s.pool, sqlc.ListMatchingEventSubscriptionsForAccountParams{
		AccountID:       mustPgUUID(accountID),
		Source:          source,
		Type:            typ,
		CursorCreatedAt: pgtype.Timestamptz{Time: cursor.CreatedAt, Valid: !cursor.CreatedAt.IsZero()},
		CursorID:        mustPgUUID(cursor.ID),
		Limit:           int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]EventSubscription, len(rows))
	for i, row := range rows {
		out[i] = eventSubscriptionFromSQL(row)
	}
	return out, nil
}

// UpsertEventSubscription installs a declaration idempotently. The boolean is
// true only when a new row was inserted, allowing deploy compensation to
// remove only rows created by the current operation.
func (s *PgStore) UpsertEventSubscription(ctx context.Context, accountID, appID, source, typ string, filter json.RawMessage) (EventSubscription, bool, error) {
	return s.UpsertEventSubscriptionInScope(ctx, accountID, appID, "", source, typ, filter)
}

// UpsertEventSubscriptionInScope installs a declaration into one environment
// of the app; guard_event_subscription_environment_scope resolves and pins
// its environment.
func (s *PgStore) UpsertEventSubscriptionInScope(ctx context.Context, accountID, appID, scope, source, typ string, filter json.RawMessage) (EventSubscription, bool, error) {
	scope = NormalizeCronDeploymentScope(scope)
	if !ValidCronDeploymentScope(scope) {
		return EventSubscription{}, false, ErrInvalidArgument
	}
	canonical, err := normalizeNewEventSubscriptionFilter(filter)
	if err != nil {
		return EventSubscription{}, false, err
	}
	var appOwned bool
	if err := s.pool.QueryRow(ctx,
		`select exists(select 1 from apps where id = $1 and account_id = $2 and status <> 'deleted')`,
		mustPgUUID(appID), mustPgUUID(accountID)).Scan(&appOwned); err != nil {
		return EventSubscription{}, false, err
	}
	if !appOwned {
		return EventSubscription{}, false, ErrNotFound
	}
	row, err := sqlc.New().UpsertEventSubscription(ctx, s.pool, sqlc.UpsertEventSubscriptionParams{
		AccountID: mustPgUUID(accountID),
		AppID:     mustPgUUID(appID),
		Source:    source,
		Type:      typ,
		Column5:   canonical,

		DeploymentScope: scope,
	})
	if err != nil {
		return EventSubscription{}, false, mapErr(err)
	}
	return eventSubscriptionFromUpsert(row), row.Inserted, nil
}

func (s *PgStore) DeleteEventSubscription(ctx context.Context, id, accountID, appID string) error {
	return sqlc.New().DeleteEventSubscription(ctx, s.pool, sqlc.DeleteEventSubscriptionParams{
		ID:        mustPgUUID(id),
		AccountID: mustPgUUID(accountID),
		AppID:     mustPgUUID(appID),
	})
}

func eventSubscriptionKey(source, typ string, filter json.RawMessage) (string, error) {
	canonical, err := normalizeEventSubscriptionFilter(filter)
	if err != nil {
		return "", err
	}
	return strings.Join([]string{source, typ, string(canonical)}, "\x00"), nil
}

func (m *MemStore) ListEventSubscriptionsForApp(_ context.Context, appID string) ([]EventSubscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	canonicalAppID := canonicalMemUUID(appID)
	out := make([]EventSubscription, 0)
	for _, subscription := range m.eventSubscriptions {
		if subscription.AppID == canonicalAppID {
			out = append(out, cloneEventSubscription(subscription))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (m *MemStore) ListEnabledEventSubscriptionsForAccount(_ context.Context, accountID string) ([]EventSubscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	canonicalAccountID := canonicalMemUUID(accountID)
	out := make([]EventSubscription, 0)
	for _, subscription := range m.eventSubscriptions {
		app, appExists := m.eventSubscriptionAppLocked(subscription.AppID)
		if subscription.AccountID == canonicalAccountID && subscription.Enabled && appExists && app.Status != AppDeleted {
			out = append(out, cloneEventSubscription(subscription))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func eventSubscriptionPatternMatches(pattern, value string) bool {
	if pattern == "*" {
		return true
	}
	leading, trailing := strings.HasPrefix(pattern, "*"), strings.HasSuffix(pattern, "*")
	core := strings.Trim(pattern, "*")
	switch {
	case leading && trailing:
		return strings.Contains(value, core)
	case leading:
		return strings.HasSuffix(value, core)
	case trailing:
		return strings.HasPrefix(value, core)
	default:
		return value == pattern
	}
}

// ListMatchingEventSubscriptionsForAccount mirrors the SQL candidate lookup
// in memory, preserving stable keyset ordering and bounded pages.
func (m *MemStore) ListMatchingEventSubscriptionsForAccount(_ context.Context, accountID, source, typ string, cursor EventSubscriptionCursor, limit int) ([]EventSubscription, error) {
	if limit <= 0 {
		limit = 256
	}
	if limit > 1000 {
		limit = 1000
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	canonicalAccountID := canonicalMemUUID(accountID)
	out := make([]EventSubscription, 0, limit)
	for _, subscription := range m.eventSubscriptions {
		app, appExists := m.eventSubscriptionAppLocked(subscription.AppID)
		if subscription.AccountID != canonicalAccountID || !subscription.Enabled || !appExists || app.Status == AppDeleted {
			continue
		}
		if !eventSubscriptionPatternMatches(subscription.Source, source) || !eventSubscriptionPatternMatches(subscription.Type, typ) {
			continue
		}
		if !cursor.CreatedAt.IsZero() && (subscription.CreatedAt.Before(cursor.CreatedAt) || (subscription.CreatedAt.Equal(cursor.CreatedAt) && subscription.ID <= cursor.ID)) {
			continue
		}
		out = append(out, cloneEventSubscription(subscription))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// eventSubscriptionAppLocked resolves both the compact UUID spelling used by
// MemStore-generated rows and the canonical spelling stored on subscriptions.
// Callers hold m.mu.
func (m *MemStore) eventSubscriptionAppLocked(appID string) (App, bool) {
	if app, ok := m.apps[appID]; ok {
		return app, true
	}
	canonical := canonicalMemUUID(appID)
	if app, ok := m.apps[canonical]; ok {
		return app, true
	}
	compact := strings.ReplaceAll(canonical, "-", "")
	app, ok := m.apps[compact]
	return app, ok
}

func (m *MemStore) UpsertEventSubscription(ctx context.Context, accountID, appID, source, typ string, filter json.RawMessage) (EventSubscription, bool, error) {
	return m.UpsertEventSubscriptionInScope(ctx, accountID, appID, "", source, typ, filter)
}

// UpsertEventSubscriptionInScope mirrors guard_event_subscription_environment_scope:
// a named scope must be a project environment of the app.
func (m *MemStore) UpsertEventSubscriptionInScope(_ context.Context, accountID, appID, scope, source, typ string, filter json.RawMessage) (EventSubscription, bool, error) {
	scope = NormalizeCronDeploymentScope(scope)
	if !ValidCronDeploymentScope(scope) {
		return EventSubscription{}, false, ErrInvalidArgument
	}
	canonical, err := normalizeNewEventSubscriptionFilter(filter)
	if err != nil {
		return EventSubscription{}, false, err
	}
	key, err := eventSubscriptionKey(source, typ, canonical)
	if err != nil {
		return EventSubscription{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.upsertEventSubscriptionLocked(accountID, appID, scope, source, typ, key, canonical)
}

func (m *MemStore) upsertEventSubscriptionLocked(accountID, appID, scope, source, typ, key string, canonical []byte) (EventSubscription, bool, error) {
	app, appExists := m.apps[appID]
	if !appExists {
		app, appExists = m.apps[canonicalMemUUID(appID)]
	}
	if !appExists || !sameMemUUID(app.AccountID, accountID) {
		return EventSubscription{}, false, ErrNotFound
	}
	environmentID := ""
	if scope != "" {
		for _, env := range m.projectEnvironments {
			if env.ProjectID == app.ProjectID && app.ProjectID != "" && env.Slug == scope {
				environmentID = env.ID
				break
			}
		}
		if environmentID == "" {
			return EventSubscription{}, false, ErrConflict
		}
	}
	if m.eventSubscriptions == nil {
		m.eventSubscriptions = make(map[string]EventSubscription)
	}
	mapKey := canonicalMemUUID(appID) + "\x00" + key
	if scope != "" {
		mapKey += "\x00" + scope
	}
	if existing, ok := m.eventSubscriptions[mapKey]; ok {
		if !existing.Enabled {
			existing.Enabled, existing.ClonePaused = true, false
			existing.UpdatedAt = time.Now().UTC()
			m.putEventSubscriptionLocked(mapKey, existing)
		}
		return cloneEventSubscription(existing), false, nil
	}
	now := time.Now().UTC()
	subscription := EventSubscription{
		ID:        uuid.NewString(),
		AccountID: canonicalMemUUID(accountID),
		AppID:     canonicalMemUUID(appID),
		Source:    source,
		Type:      typ,
		Filter:    append(json.RawMessage(nil), canonical...),
		Enabled:   true,
		CreatedAt: now,
		UpdatedAt: now,

		DeploymentScope: scope,
		EnvironmentID:   environmentID,
	}
	// Include the app id in the map key so two apps can declare the same
	// source/type/filter without colliding in the in-memory implementation.
	m.putEventSubscriptionLocked(mapKey, subscription)
	if m.eventExecutionCoverage == nil {
		m.eventExecutionCoverage = map[string]executionCoverage{}
	}
	m.eventExecutionCoverage[subscription.ID] = executionCoverage{app: subscription.AppID, started: now, baseline: true, ledgerStarted: now, ledgerBaseline: true}
	return subscription, true, nil
}

func sameMemUUID(left, right string) bool {
	if left == right {
		return true
	}
	leftID, rightID := parseSubjectID(left), parseSubjectID(right)
	if leftID != nil && rightID != nil {
		return *leftID == *rightID
	}
	return canonicalMemUUID(left) == canonicalMemUUID(right)
}

func (m *MemStore) DeleteEventSubscription(_ context.Context, id, accountID, appID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, subscription := range m.eventSubscriptions {
		if subscription.ID != id {
			continue
		}
		if subscription.AccountID != canonicalMemUUID(accountID) || subscription.AppID != canonicalMemUUID(appID) {
			return ErrNotFound
		}
		delete(m.eventSubscriptions, key)
		if subscription.Enabled && subscription.DeploymentScope == "" {
			m.invalidateCanaryEventLossLocked(subscription.AppID)
		}
		delete(m.eventWorkBindings, id)
		return nil
	}
	return ErrNotFound
}

func cloneEventSubscription(s EventSubscription) EventSubscription {
	s.Filter = append(json.RawMessage(nil), s.Filter...)
	s.SchemaVersions = append([]string(nil), s.SchemaVersions...)
	s.RoutingRetryPolicy = cloneEventRoutingRetryPolicy(s.RoutingRetryPolicy)
	return s
}
