package state

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AgentConnectionLimits are the caps a person set for one agent connection
// (ADR-20261213183141 §5). A nil cap keeps the plan default.
type AgentConnectionLimits struct {
	KeyID           string
	AccountID       string
	Sandboxes       *int
	RunSandboxes    *int
	WritesPerMinute *int
	UpdatedAt       time.Time
}

// Empty reports that every cap is the plan default.
func (l AgentConnectionLimits) Empty() bool {
	return l.Sandboxes == nil && l.RunSandboxes == nil && l.WritesPerMinute == nil
}

// AgentConnectionPause is an agent connection the failure breaker stopped
// (§4).
type AgentConnectionPause struct {
	KeyID       string
	AccountID   string
	PausedAt    time.Time
	PausedUntil time.Time
	Failures    int
	LastMethod  string
	LastPath    string
	LastStatus  int
}

// AgentPauseNotice is how a pause tells people (§4): an email row for
// meterd and an agent.connection.paused delivery per subscribed account
// webhook. Both are written only when the connection was not notified
// within NotifyCooldown.
type AgentPauseNotice struct {
	AgentName      string
	NotifyCooldown time.Duration
	EventID        string
	WebhookPayload []byte
}

// AgentGuardrailStore keeps agent connections' cap overrides and pauses.
type AgentGuardrailStore interface {
	// AgentConnectionLimits returns the key's overrides; false when it has none.
	AgentConnectionLimits(ctx context.Context, keyID string) (AgentConnectionLimits, bool, error)
	// SetAgentConnectionLimits replaces the key's overrides; an Empty value
	// removes them.
	SetAgentConnectionLimits(ctx context.Context, limits AgentConnectionLimits) error
	// AgentConnectionPause returns the key's pause; false when it has none
	// or it ended.
	AgentConnectionPause(ctx context.Context, keyID string) (AgentConnectionPause, bool, error)
	// PauseAgentConnection pauses the key, or extends its pause, and writes
	// the notice when it is due. It reports whether it wrote the notice.
	PauseAgentConnection(ctx context.Context, pause AgentConnectionPause, notice AgentPauseNotice) (bool, error)
	// EndAgentConnectionPause ends the key's pause now; false when it had none.
	EndAgentConnectionPause(ctx context.Context, keyID string) (bool, error)
	// AgentRunTokenIDs lists every run token of the keyless CI run the token
	// belongs to, the token included.
	AgentRunTokenIDs(ctx context.Context, tokenID string) ([]string, error)
}

// Agent pause notification states (§4).
const (
	AgentPauseNotificationPending = "pending"
	AgentPauseNotificationSent    = "sent"
	AgentPauseNotificationSkipped = "skipped"
	AgentPauseNotificationFailed  = "failed"
)

// AgentPauseNotification is one email about one pause; meterd sends it.
type AgentPauseNotification struct {
	ID          string
	KeyID       string
	AccountID   string
	AgentName   string
	PausedUntil time.Time
	Failures    int
	LastMethod  string
	LastPath    string
	LastStatus  int
	Attempts    int
}

// AgentPauseNotificationStore is meterd's side of the pause email outbox.
type AgentPauseNotificationStore interface {
	// ClaimAgentPauseNotifications leases up to limit due notifications.
	ClaimAgentPauseNotifications(ctx context.Context, limit int, lease time.Duration) ([]AgentPauseNotification, error)
	// FinishAgentPauseNotification records an attempt. A pending state
	// makes the row due again at retryAt.
	FinishAgentPauseNotification(ctx context.Context, id, state string, retryAt time.Time) error
}

// validPgUUID parses s; false when it is no UUID, which no stored row has.
func validPgUUID(s string) (pgtype.UUID, bool) {
	id, err := parsePgUUID(s)
	return id, err == nil
}

func optInt4(v *int) pgtype.Int4 {
	if v == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(*v), Valid: true}
}

func int4Ptr(v pgtype.Int4) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int32)
	return &n
}

func (s *PgStore) AgentConnectionLimits(ctx context.Context, keyID string) (AgentConnectionLimits, bool, error) {
	id, ok := validPgUUID(keyID)
	if !ok {
		return AgentConnectionLimits{}, false, nil // no key has this id
	}
	row, err := sqlc.New().GetAgentConnectionLimits(ctx, s.pool, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentConnectionLimits{}, false, nil
	}
	if err != nil {
		return AgentConnectionLimits{}, false, mapErr(err)
	}
	return AgentConnectionLimits{
		KeyID: pgUUIDString(row.KeyID), AccountID: pgUUIDString(row.AccountID),
		Sandboxes: int4Ptr(row.Sandboxes), RunSandboxes: int4Ptr(row.RunSandboxes),
		WritesPerMinute: int4Ptr(row.WritesPerMinute), UpdatedAt: row.UpdatedAt.Time,
	}, true, nil
}

func (s *PgStore) SetAgentConnectionLimits(ctx context.Context, l AgentConnectionLimits) error {
	q := sqlc.New()
	if l.Empty() {
		return mapErr(q.DeleteAgentConnectionLimits(ctx, s.pool, mustPgUUID(l.KeyID)))
	}
	return mapErr(q.UpsertAgentConnectionLimits(ctx, s.pool, sqlc.UpsertAgentConnectionLimitsParams{
		KeyID: mustPgUUID(l.KeyID), AccountID: mustPgUUID(l.AccountID), Sandboxes: optInt4(l.Sandboxes),
		RunSandboxes: optInt4(l.RunSandboxes), WritesPerMinute: optInt4(l.WritesPerMinute),
	}))
}

func (s *PgStore) AgentConnectionPause(ctx context.Context, keyID string) (AgentConnectionPause, bool, error) {
	id, ok := validPgUUID(keyID)
	if !ok {
		return AgentConnectionPause{}, false, nil
	}
	row, err := sqlc.New().GetAgentConnectionPause(ctx, s.pool, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentConnectionPause{}, false, nil
	}
	if err != nil {
		return AgentConnectionPause{}, false, mapErr(err)
	}
	return AgentConnectionPause{
		KeyID: pgUUIDString(row.KeyID), AccountID: pgUUIDString(row.AccountID), PausedAt: row.PausedAt.Time,
		PausedUntil: row.PausedUntil.Time, Failures: int(row.Failures), LastMethod: row.LastMethod,
		LastPath: row.LastPath, LastStatus: int(row.LastStatus),
	}, true, nil
}

func (s *PgStore) PauseAgentConnection(ctx context.Context, p AgentConnectionPause, n AgentPauseNotice) (bool, error) {
	q := sqlc.New()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	key, account := mustPgUUID(p.KeyID), mustPgUUID(p.AccountID)
	notify, err := q.UpsertAgentConnectionPause(ctx, tx, sqlc.UpsertAgentConnectionPauseParams{
		KeyID: key, AccountID: account, PausedUntil: pgTime(p.PausedUntil), Failures: int32(p.Failures),
		LastMethod: p.LastMethod, LastPath: truncatePausePath(p.LastPath), LastStatus: int32(p.LastStatus),
		NotifyCooldownSeconds: int32(n.NotifyCooldown / time.Second),
	})
	if err != nil {
		return false, mapErr(err)
	}
	if notify {
		if err := q.InsertAgentPauseNotification(ctx, tx, sqlc.InsertAgentPauseNotificationParams{
			KeyID: key, AccountID: account, AgentName: truncatePauseAgentName(n.AgentName), PausedUntil: pgTime(p.PausedUntil),
			Failures: int32(p.Failures), LastMethod: p.LastMethod, LastPath: truncatePausePath(p.LastPath),
			LastStatus: int32(p.LastStatus),
		}); err != nil {
			return false, mapErr(err)
		}
		if len(n.WebhookPayload) > 0 {
			eventID := n.EventID
			if eventID == "" {
				eventID = uuid.NewString()
			}
			if _, err := q.InsertAgentPauseWebhookDeliveries(ctx, tx, sqlc.InsertAgentPauseWebhookDeliveriesParams{
				Payload: n.WebhookPayload, SourceEventID: mustPgUUID(eventID), AccountID: account,
			}); err != nil {
				return false, mapErr(err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, mapErr(err)
	}
	return notify, nil
}

func (s *PgStore) EndAgentConnectionPause(ctx context.Context, keyID string) (bool, error) {
	id, ok := validPgUUID(keyID)
	if !ok {
		return false, nil
	}
	n, err := sqlc.New().EndAgentConnectionPause(ctx, s.pool, id)
	return n > 0, mapErr(err)
}

func (s *PgStore) AgentRunTokenIDs(ctx context.Context, tokenID string) ([]string, error) {
	id, ok := validPgUUID(tokenID)
	if !ok {
		return nil, nil
	}
	ids, err := sqlc.New().ListAgentRunTokenIDs(ctx, s.pool, id)
	return ids, mapErr(err)
}

func (s *PgStore) ClaimAgentPauseNotifications(ctx context.Context, limit int, lease time.Duration) ([]AgentPauseNotification, error) {
	rows, err := sqlc.New().ClaimAgentPauseNotifications(ctx, s.pool, sqlc.ClaimAgentPauseNotificationsParams{
		LeaseSeconds: int32(lease / time.Second), MaxRows: int32(limit),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]AgentPauseNotification, 0, len(rows))
	for _, r := range rows {
		out = append(out, AgentPauseNotification{
			ID: pgUUIDString(r.ID), KeyID: pgUUIDString(r.KeyID), AccountID: pgUUIDString(r.AccountID),
			AgentName: r.AgentName, PausedUntil: r.PausedUntil.Time, Failures: int(r.Failures),
			LastMethod: r.LastMethod, LastPath: r.LastPath, LastStatus: int(r.LastStatus), Attempts: int(r.Attempts),
		})
	}
	return out, nil
}

func (s *PgStore) FinishAgentPauseNotification(ctx context.Context, id, state string, retryAt time.Time) error {
	if retryAt.IsZero() {
		retryAt = time.Now()
	}
	return mapErr(sqlc.New().FinishAgentPauseNotification(ctx, s.pool, sqlc.FinishAgentPauseNotificationParams{
		State: state, AvailableAt: pgTime(retryAt), ID: mustPgUUID(id),
	}))
}

func truncatePausePath(s string) string {
	if runes := []rune(s); len(runes) > 512 {
		return string(runes[:512])
	}
	return s
}

func truncatePauseAgentName(s string) string {
	if runes := []rune(s); len(runes) > 200 {
		return string(runes[:200])
	}
	return s
}

type memAgentConnectionPause struct {
	AgentConnectionPause
	NotifiedAt time.Time
}

type memAgentPauseNotification struct {
	AgentPauseNotification
	State       string
	AvailableAt time.Time
	LeaseUntil  time.Time
}

// memAgentGuardrails is MemStore's guardrail state, created lazily.
type memAgentGuardrails struct {
	limits        map[string]AgentConnectionLimits
	pauses        map[string]*memAgentConnectionPause
	notifications map[string]*memAgentPauseNotification
	// webhookEvents counts agent.connection.paused deliveries per account,
	// for tests.
	webhookEvents map[string]int
}

func (m *MemStore) guardrailsLocked() *memAgentGuardrails {
	if m.agentGuardrails == nil {
		m.agentGuardrails = &memAgentGuardrails{
			limits: map[string]AgentConnectionLimits{}, pauses: map[string]*memAgentConnectionPause{},
			notifications: map[string]*memAgentPauseNotification{}, webhookEvents: map[string]int{},
		}
	}
	return m.agentGuardrails
}

func (m *MemStore) AgentConnectionLimits(_ context.Context, keyID string) (AgentConnectionLimits, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g := m.guardrailsLocked()
	l, ok := g.limits[keyID]
	if ok && !m.hasKeyLocked(keyID) {
		delete(g.limits, keyID) // ON DELETE CASCADE
		return AgentConnectionLimits{}, false, nil
	}
	return l, ok, nil
}

func (m *MemStore) SetAgentConnectionLimits(_ context.Context, l AgentConnectionLimits) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	g := m.guardrailsLocked()
	if l.Empty() {
		delete(g.limits, l.KeyID)
		return nil
	}
	if !m.hasKeyLocked(l.KeyID) {
		return ErrNotFound // the FK to api_keys
	}
	l.UpdatedAt = time.Now()
	g.limits[l.KeyID] = l
	return nil
}

func (m *MemStore) AgentConnectionPause(_ context.Context, keyID string) (AgentConnectionPause, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.guardrailsLocked().pauses[keyID]
	if !ok || !p.PausedUntil.After(time.Now()) {
		return AgentConnectionPause{}, false, nil
	}
	return p.AgentConnectionPause, true, nil
}

func (m *MemStore) PauseAgentConnection(_ context.Context, p AgentConnectionPause, n AgentPauseNotice) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.hasKeyLocked(p.KeyID) {
		return false, ErrNotFound
	}
	g := m.guardrailsLocked()
	now := time.Now()
	p.PausedAt, p.LastPath = now, truncatePausePath(p.LastPath)
	row, ok := g.pauses[p.KeyID]
	notify := !ok || row.NotifiedAt.IsZero() || row.NotifiedAt.Before(now.Add(-n.NotifyCooldown))
	next := &memAgentConnectionPause{AgentConnectionPause: p}
	if ok {
		next.NotifiedAt = row.NotifiedAt
	}
	if notify {
		next.NotifiedAt = now
		id := uuid.NewString()
		g.notifications[id] = &memAgentPauseNotification{
			AgentPauseNotification: AgentPauseNotification{
				ID: id, KeyID: p.KeyID, AccountID: p.AccountID, AgentName: truncatePauseAgentName(n.AgentName),
				PausedUntil: p.PausedUntil, Failures: p.Failures, LastMethod: p.LastMethod, LastPath: p.LastPath,
				LastStatus: p.LastStatus,
			},
			State: AgentPauseNotificationPending, AvailableAt: now,
		}
		if len(n.WebhookPayload) > 0 {
			g.webhookEvents[p.AccountID]++
		}
	}
	g.pauses[p.KeyID] = next
	return notify, nil
}

func (m *MemStore) EndAgentConnectionPause(_ context.Context, keyID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.guardrailsLocked().pauses[keyID]
	if !ok || !p.PausedUntil.After(time.Now()) {
		return false, nil
	}
	p.PausedUntil = p.PausedAt.Add(time.Microsecond)
	return true, nil
}

func (m *MemStore) AgentRunTokenIDs(_ context.Context, tokenID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var me *OIDCExchangedToken
	for _, row := range m.oidcExchangedTokens {
		if row.ID == tokenID {
			r := row
			me = &r
			break
		}
	}
	if me == nil {
		return nil, nil
	}
	out := []string{me.ID}
	if me.AgentRun == nil {
		return out, nil
	}
	for _, row := range m.oidcExchangedTokens {
		if row.ID != me.ID && row.AgentKeyID == me.AgentKeyID && row.AgentRun != nil && row.AgentRun.RunID == me.AgentRun.RunID {
			out = append(out, row.ID)
		}
	}
	return out, nil
}

func (m *MemStore) ClaimAgentPauseNotifications(_ context.Context, limit int, lease time.Duration) ([]AgentPauseNotification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g := m.guardrailsLocked()
	now := time.Now()
	due := []*memAgentPauseNotification{}
	for id, n := range g.notifications {
		if !m.hasKeyLocked(n.KeyID) {
			delete(g.notifications, id) // ON DELETE CASCADE
			continue
		}
		if n.State == AgentPauseNotificationPending && !n.AvailableAt.After(now) && n.LeaseUntil.Before(now) {
			due = append(due, n)
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].AvailableAt.Before(due[j].AvailableAt) })
	if len(due) > limit {
		due = due[:limit]
	}
	out := make([]AgentPauseNotification, 0, len(due))
	for _, n := range due {
		n.LeaseUntil = now.Add(lease)
		out = append(out, n.AgentPauseNotification)
	}
	return out, nil
}

func (m *MemStore) FinishAgentPauseNotification(_ context.Context, id, state string, retryAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.guardrailsLocked().notifications[id]
	if !ok {
		return nil
	}
	if retryAt.IsZero() {
		retryAt = time.Now()
	}
	n.State, n.AvailableAt, n.LeaseUntil = state, retryAt, time.Time{}
	n.Attempts++
	return nil
}

// AgentPauseWebhookEventsForTest reports how many agent.connection.paused
// deliveries MemStore queued for the account.
func (m *MemStore) AgentPauseWebhookEventsForTest(accountID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.guardrailsLocked().webhookEvents[accountID]
}
