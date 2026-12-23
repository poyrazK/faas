package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
)

// APIConsumerMemberRole is a team member's role (ADR-20261209184216 §1).
type APIConsumerMemberRole string

const (
	APIConsumerMemberOwner  APIConsumerMemberRole = "owner"
	APIConsumerMemberAdmin  APIConsumerMemberRole = "admin"
	APIConsumerMemberMember APIConsumerMemberRole = "member"
)

// APIConsumerMemberStatus is a team member's lifecycle state.
type APIConsumerMemberStatus string

const (
	APIConsumerMemberInvited APIConsumerMemberStatus = "invited"
	APIConsumerMemberActive  APIConsumerMemberStatus = "active"
	APIConsumerMemberRemoved APIConsumerMemberStatus = "removed"
)

// APIConsumerMember is one person sharing an API consumer. The consumer
// stays the unit of plan, quota and billing; a member carries role,
// attribution and an optional monthly unit cap (0 = none). Removed rows
// stay so past usage keeps its attribution.
type APIConsumerMember struct {
	ID              string
	AccountID       string
	AppID           string
	ConsumerID      string
	Role            APIConsumerMemberRole
	Status          APIConsumerMemberStatus
	Email           string
	IdentityID      string
	MonthlyUnitCap  int64
	InviteExpiresAt *time.Time
	InvitedBy       string
	CreatedAt       time.Time
	JoinedAt        *time.Time
	RemovedAt       *time.Time
}

// APIConsumerMemberInvite asks for a new invited member. TokenHash is the
// hash of the random join token the caller hands out; the store never sees
// the token itself.
type APIConsumerMemberInvite struct {
	AccountID  string
	ConsumerID string
	Email      string
	Role       APIConsumerMemberRole
	TokenHash  []byte
	InvitedBy  string
	Now        time.Time
}

// APIConsumerMemberUpdate changes a non-owner member. Nil fields stay.
type APIConsumerMemberUpdate struct {
	Role           *APIConsumerMemberRole
	MonthlyUnitCap *int64
}

// APIConsumerMemberUsageDay is one member's usage inside the team's shared
// pool on one UTC day. Attribution only: billing stays per consumer.
type APIConsumerMemberUsageDay struct {
	AccountID     string
	AppID         string
	ConsumerID    string
	MemberID      string
	Day           time.Time
	Requests      int64
	Errors        int64
	BillableUnits int64
}

// APIConsumerTeamCapError is an invite past the plan's seats. Active and
// unexpired invited members count.
type APIConsumerTeamCapError struct{ Limit, Observed int }

func (e *APIConsumerTeamCapError) Error() string {
	return fmt.Sprintf("state: consumer team has %d of %d seats", e.Observed, e.Limit)
}
func (e *APIConsumerTeamCapError) Unwrap() error { return ErrConflict }

// APIConsumerTeamInviteRateError is an invite past
// api.ConsumerTeamInvitesPerHour.
type APIConsumerTeamInviteRateError struct{ Limit, Observed int }

func (e *APIConsumerTeamInviteRateError) Error() string {
	return fmt.Sprintf("state: consumer team sent %d of %d invites this hour", e.Observed, e.Limit)
}

// APIConsumerTeamStore keeps consumer teams (ADR-20261209184216). Optional,
// like the other pricing stores.
type APIConsumerTeamStore interface {
	// EnsureAPIConsumerOwner returns the consumer's owner row, creating it
	// (active, with email) the first time a team action needs it.
	EnsureAPIConsumerOwner(ctx context.Context, accountID, consumerID, email string) (APIConsumerMember, error)
	// ListAPIConsumerMembers returns every member row, removed ones too,
	// oldest first.
	ListAPIConsumerMembers(ctx context.Context, accountID, consumerID string) ([]APIConsumerMember, error)
	GetAPIConsumerMember(ctx context.Context, accountID, memberID string) (APIConsumerMember, error)
	// InviteAPIConsumerMember creates an invited member under the current
	// plan's seats and the hourly invite rate. It creates the owner row if
	// needed and retires expired invites first. A second live row for one
	// email is ErrConflict.
	InviteAPIConsumerMember(ctx context.Context, in APIConsumerMemberInvite) (APIConsumerMember, error)
	// AcceptAPIConsumerInvite activates the unexpired invite with this token
	// hash, optionally bound to an OAuth identity. ErrNotFound otherwise.
	AcceptAPIConsumerInvite(ctx context.Context, tokenHash []byte, identityID string, now time.Time) (APIConsumerMember, error)
	// APIConsumerInviteByEmail returns the newest pending, unexpired invite
	// to email (case-folded) on any consumer of the app. ErrNotFound when
	// there is none.
	APIConsumerInviteByEmail(ctx context.Context, accountID, appID, email string, now time.Time) (APIConsumerMember, error)
	// APIConsumerInviteByToken returns the pending, unexpired invite whose
	// token hashes to tokenHash, without accepting it.
	APIConsumerInviteByToken(ctx context.Context, tokenHash []byte, now time.Time) (APIConsumerMember, error)
	// UpdateAPIConsumerMember changes a live non-owner member.
	UpdateAPIConsumerMember(ctx context.Context, accountID, memberID string, u APIConsumerMemberUpdate) (APIConsumerMember, error)
	// RemoveAPIConsumerMember removes a non-owner member (or withdraws an
	// invite), revokes the member's keys and unlinks the OAuth identity
	// bound to the member in the same transaction. It returns the number of
	// keys it revoked.
	RemoveAPIConsumerMember(ctx context.Context, accountID, memberID string, now time.Time) (APIConsumerMember, int, error)
	// TransferAPIConsumerOwnership makes an active member the owner; the old
	// owner becomes an admin.
	TransferAPIConsumerOwnership(ctx context.Context, accountID, consumerID, memberID string) error
	APIConsumerPlanMaxMembers(ctx context.Context, accountID, planID string) (int, error)
	SetAPIConsumerPlanMaxMembers(ctx context.Context, accountID, planID string, maxMembers int) error
	// SetConsumerKeyMember assigns a key to an active member of its
	// consumer; "" gives it back to the owner.
	SetConsumerKeyMember(ctx context.Context, accountID, keyID, memberID string) error
	// ConsumerKeyMemberID returns the member a key belongs to; "" is the
	// owner (every key issued before teams, and keys never given a member).
	ConsumerKeyMemberID(ctx context.Context, accountID, keyID string) (string, error)
	// APIConsumerIdentityMemberID returns the member an OAuth identity's
	// usage is attributed to: the active member bound to the identity, else
	// the consumer's owner, else "" (no team).
	APIConsumerIdentityMemberID(ctx context.Context, accountID, consumerID, identityID string) (string, error)
	// APIConsumerTeamSeatsInUse counts the seats a consumer holds at now:
	// active members plus unexpired invites, and at least 1 (the owner of a
	// consumer that never formed a team).
	APIConsumerTeamSeatsInUse(ctx context.Context, accountID, consumerID string, now time.Time) (int, error)
	// AddAPIConsumerMemberUsage adds counts to the member's UTC day. A set
	// ConsumerID must be the member's consumer; ErrNotFound otherwise.
	AddAPIConsumerMemberUsage(ctx context.Context, accountID string, u APIConsumerMemberUsageDay) error
	// ListAPIConsumerMemberUsage returns the consumer's member days in
	// [from, to] (UTC dates), by day then member.
	ListAPIConsumerMemberUsage(ctx context.Context, accountID, consumerID string, from, to time.Time) ([]APIConsumerMemberUsageDay, error)
	// DeleteAPIConsumerMemberUsage prunes days before the given day.
	DeleteAPIConsumerMemberUsage(ctx context.Context, before time.Time) (int, error)
}

var (
	_ APIConsumerTeamStore = (*MemStore)(nil)
	_ APIConsumerTeamStore = (*PgStore)(nil)
)

func normalizeAPIConsumerMemberEmail(email string) (string, error) {
	email = strings.TrimSpace(email)
	if email == "" || len(email) > 320 {
		return "", ErrInvalidArgument
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return "", ErrInvalidArgument
	}
	return email, nil
}

func validInvitedRole(r APIConsumerMemberRole) bool {
	return r == APIConsumerMemberAdmin || r == APIConsumerMemberMember
}

func validateAPIConsumerMemberInvite(in *APIConsumerMemberInvite) error {
	email, err := normalizeAPIConsumerMemberEmail(in.Email)
	if err != nil || in.AccountID == "" || in.ConsumerID == "" || len(in.TokenHash) == 0 || !validInvitedRole(in.Role) {
		return ErrInvalidArgument
	}
	in.Email = email
	if in.Now.IsZero() {
		in.Now = time.Now()
	}
	in.Now = in.Now.UTC()
	return nil
}

func validateAPIConsumerMemberUpdate(u APIConsumerMemberUpdate) error {
	if u.Role != nil && !validInvitedRole(*u.Role) {
		return ErrInvalidArgument
	}
	if u.MonthlyUnitCap != nil && *u.MonthlyUnitCap < 0 {
		return ErrInvalidArgument
	}
	return nil
}

func validateAPIConsumerMemberUsage(u APIConsumerMemberUsageDay) error {
	if u.MemberID == "" || u.Day.IsZero() || u.Requests < 0 || u.Errors < 0 || u.Errors > u.Requests || u.BillableUnits < 0 {
		return ErrInvalidArgument
	}
	return nil
}

// ---- MemStore ----

type memAPIConsumerMember struct {
	APIConsumerMember
	tokenHash []byte
}

type apiConsumerMemberUsageKey struct {
	consumerID, memberID string
	day                  time.Time
}

func (m *MemStore) memberMapsLocked() {
	if m.apiConsumerMembers == nil {
		m.apiConsumerMembers = map[string]memAPIConsumerMember{}
	}
	if m.apiConsumerPlanMaxMembers == nil {
		m.apiConsumerPlanMaxMembers = map[string]int{}
	}
	if m.consumerKeyMembers == nil {
		m.consumerKeyMembers = map[string]string{}
	}
	if m.apiConsumerMemberUsage == nil {
		m.apiConsumerMemberUsage = map[apiConsumerMemberUsageKey]APIConsumerMemberUsageDay{}
	}
}

func (m *MemStore) ensureAPIConsumerOwnerLocked(accountID, consumerID, email string) (APIConsumerMember, error) {
	c, ok := m.apiConsumers[consumerID]
	if !ok || c.AccountID != accountID {
		return APIConsumerMember{}, ErrNotFound
	}
	m.memberMapsLocked()
	for _, mem := range m.apiConsumerMembers {
		if mem.ConsumerID == consumerID && mem.Role == APIConsumerMemberOwner {
			return mem.APIConsumerMember, nil
		}
	}
	now := time.Now().UTC()
	owner := APIConsumerMember{ID: uuid.NewString(), AccountID: accountID, AppID: c.AppID, ConsumerID: consumerID,
		Role: APIConsumerMemberOwner, Status: APIConsumerMemberActive, Email: strings.TrimSpace(email), CreatedAt: now, JoinedAt: &now}
	m.apiConsumerMembers[owner.ID] = memAPIConsumerMember{APIConsumerMember: owner}
	return owner, nil
}

func (m *MemStore) EnsureAPIConsumerOwner(_ context.Context, accountID, consumerID, email string) (APIConsumerMember, error) {
	if len(strings.TrimSpace(email)) > 320 {
		return APIConsumerMember{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ensureAPIConsumerOwnerLocked(accountID, consumerID, email)
}

func (m *MemStore) ListAPIConsumerMembers(_ context.Context, accountID, consumerID string) ([]APIConsumerMember, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []APIConsumerMember{}
	for _, mem := range m.apiConsumerMembers {
		if mem.AccountID == accountID && mem.ConsumerID == consumerID {
			out = append(out, mem.APIConsumerMember)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *MemStore) GetAPIConsumerMember(_ context.Context, accountID, memberID string) (APIConsumerMember, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mem, ok := m.apiConsumerMembers[memberID]
	if !ok || mem.AccountID != accountID {
		return APIConsumerMember{}, ErrNotFound
	}
	return mem.APIConsumerMember, nil
}

func (m *MemStore) apiConsumerSeatsLocked(accountID, appID, consumerID string, at time.Time) int {
	planID := ""
	for _, a := range m.planAssignmentsLocked(accountID, appID, consumerID) {
		if !a.EffectiveFrom.After(at) {
			planID = a.PlanID
		}
	}
	if n, ok := m.apiConsumerPlanMaxMembers[planID]; ok && planID != "" {
		return n
	}
	return 1
}

func (m *MemStore) InviteAPIConsumerMember(_ context.Context, in APIConsumerMemberInvite) (APIConsumerMember, error) {
	if err := validateAPIConsumerMemberInvite(&in); err != nil {
		return APIConsumerMember{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	owner, err := m.ensureAPIConsumerOwnerLocked(in.AccountID, in.ConsumerID, "")
	if err != nil {
		return APIConsumerMember{}, err
	}
	used, recent := 0, 0
	for id, mem := range m.apiConsumerMembers {
		if mem.ConsumerID != in.ConsumerID {
			continue
		}
		if mem.Status == APIConsumerMemberInvited && !mem.InviteExpiresAt.After(in.Now) {
			mem.Status, mem.RemovedAt, mem.tokenHash = APIConsumerMemberRemoved, &in.Now, nil
			m.apiConsumerMembers[id] = mem
		}
		if mem.Status != APIConsumerMemberRemoved {
			used++
		}
		if mem.Role != APIConsumerMemberOwner && mem.CreatedAt.After(in.Now.Add(-time.Hour)) {
			recent++
		}
	}
	if recent >= api.ConsumerTeamInvitesPerHour {
		return APIConsumerMember{}, &APIConsumerTeamInviteRateError{Limit: api.ConsumerTeamInvitesPerHour, Observed: recent}
	}
	if seats := m.apiConsumerSeatsLocked(in.AccountID, owner.AppID, in.ConsumerID, in.Now); used >= seats {
		return APIConsumerMember{}, &APIConsumerTeamCapError{Limit: seats, Observed: used}
	}
	for _, mem := range m.apiConsumerMembers {
		if mem.Status == APIConsumerMemberRemoved {
			continue
		}
		if (mem.ConsumerID == in.ConsumerID && strings.EqualFold(mem.Email, in.Email)) || bytes.Equal(mem.tokenHash, in.TokenHash) {
			return APIConsumerMember{}, ErrConflict
		}
	}
	expires := in.Now.Add(api.ConsumerTeamInviteTTL)
	out := APIConsumerMember{ID: uuid.NewString(), AccountID: in.AccountID, AppID: owner.AppID, ConsumerID: in.ConsumerID,
		Role: in.Role, Status: APIConsumerMemberInvited, Email: in.Email, InviteExpiresAt: &expires, InvitedBy: in.InvitedBy, CreatedAt: in.Now}
	m.apiConsumerMembers[out.ID] = memAPIConsumerMember{APIConsumerMember: out, tokenHash: append([]byte(nil), in.TokenHash...)}
	return out, nil
}

func (m *MemStore) AcceptAPIConsumerInvite(_ context.Context, tokenHash []byte, identityID string, now time.Time) (APIConsumerMember, error) {
	if len(tokenHash) == 0 {
		return APIConsumerMember{}, ErrNotFound
	}
	now = now.UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, mem := range m.apiConsumerMembers {
		if mem.Status != APIConsumerMemberInvited || !bytes.Equal(mem.tokenHash, tokenHash) || !mem.InviteExpiresAt.After(now) {
			continue
		}
		if identityID != "" {
			for _, other := range m.apiConsumerMembers {
				if other.ConsumerID == mem.ConsumerID && other.Status != APIConsumerMemberRemoved && other.IdentityID == identityID {
					return APIConsumerMember{}, ErrConflict
				}
			}
		}
		mem.Status, mem.JoinedAt, mem.InviteExpiresAt, mem.tokenHash, mem.IdentityID = APIConsumerMemberActive, &now, nil, nil, identityID
		m.apiConsumerMembers[id] = mem
		m.enqueueMemberWebhookLocked(AppWebhookEventConsumerMemberJoined, mem.APIConsumerMember, now)
		return mem.APIConsumerMember, nil
	}
	return APIConsumerMember{}, ErrNotFound
}

func (m *MemStore) UpdateAPIConsumerMember(_ context.Context, accountID, memberID string, u APIConsumerMemberUpdate) (APIConsumerMember, error) {
	if err := validateAPIConsumerMemberUpdate(u); err != nil {
		return APIConsumerMember{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	mem, ok := m.apiConsumerMembers[memberID]
	if !ok || mem.AccountID != accountID {
		return APIConsumerMember{}, ErrNotFound
	}
	if mem.Role == APIConsumerMemberOwner {
		return APIConsumerMember{}, ErrInvalidArgument
	}
	if mem.Status == APIConsumerMemberRemoved {
		return APIConsumerMember{}, ErrConflict
	}
	if u.Role != nil {
		mem.Role = *u.Role
	}
	if u.MonthlyUnitCap != nil {
		mem.MonthlyUnitCap = *u.MonthlyUnitCap
	}
	m.apiConsumerMembers[memberID] = mem
	return mem.APIConsumerMember, nil
}

func (m *MemStore) RemoveAPIConsumerMember(_ context.Context, accountID, memberID string, now time.Time) (APIConsumerMember, int, error) {
	now = now.UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	mem, ok := m.apiConsumerMembers[memberID]
	if !ok || mem.AccountID != accountID {
		return APIConsumerMember{}, 0, ErrNotFound
	}
	if mem.Role == APIConsumerMemberOwner {
		return APIConsumerMember{}, 0, ErrInvalidArgument
	}
	if mem.Status == APIConsumerMemberRemoved {
		return mem.APIConsumerMember, 0, nil
	}
	mem.Status, mem.RemovedAt, mem.tokenHash = APIConsumerMemberRemoved, &now, nil
	m.apiConsumerMembers[memberID] = mem
	revoked := 0
	for keyID, owner := range m.consumerKeyMembers {
		k, ok := m.consumerKeys[keyID]
		if owner != memberID || !ok || k.ConsumerID != mem.ConsumerID || k.RevokedAt != nil {
			continue
		}
		at := now
		k.RevokedAt = &at
		m.consumerKeys[keyID] = k
		m.cascadeConsumerKeyRevocationLocked(k)
		revoked++
	}
	if id, ok := m.apiConsumerIdentities[mem.IdentityID]; ok && id.ConsumerID == mem.ConsumerID {
		delete(m.apiConsumerIdentities, mem.IdentityID)
	}
	if mem.JoinedAt != nil {
		m.enqueueMemberWebhookLocked(AppWebhookEventConsumerMemberRemoved, mem.APIConsumerMember, now)
	}
	return mem.APIConsumerMember, revoked, nil
}

func (m *MemStore) TransferAPIConsumerOwnership(_ context.Context, accountID, consumerID, memberID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	target, ok := m.apiConsumerMembers[memberID]
	if !ok || target.AccountID != accountID || target.ConsumerID != consumerID {
		return ErrNotFound
	}
	if target.Role == APIConsumerMemberOwner {
		return nil
	}
	if target.Status != APIConsumerMemberActive {
		return ErrConflict
	}
	m.memberMapsLocked()
	for id, mem := range m.apiConsumerMembers {
		if mem.ConsumerID == consumerID && mem.Role == APIConsumerMemberOwner {
			// Keys without a member follow the owner; pin them to the
			// outgoing one so they do not move to the new owner.
			for keyID, k := range m.consumerKeys {
				if _, pinned := m.consumerKeyMembers[keyID]; !pinned && k.ConsumerID == consumerID {
					m.consumerKeyMembers[keyID] = id
				}
			}
			mem.Role = APIConsumerMemberAdmin
			m.apiConsumerMembers[id] = mem
		}
	}
	target.Role = APIConsumerMemberOwner
	m.apiConsumerMembers[memberID] = target
	return nil
}

func (m *MemStore) APIConsumerPlanMaxMembers(_ context.Context, accountID, planID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	plan, ok := m.apiConsumerPlans[planID]
	if !ok || plan.AccountID != accountID {
		return 0, ErrNotFound
	}
	if n, ok := m.apiConsumerPlanMaxMembers[planID]; ok {
		return n, nil
	}
	return 1, nil
}

func (m *MemStore) SetAPIConsumerPlanMaxMembers(_ context.Context, accountID, planID string, maxMembers int) error {
	if maxMembers < 1 || maxMembers > api.ConsumerTeamMembersMax {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	plan, ok := m.apiConsumerPlans[planID]
	if !ok || plan.AccountID != accountID {
		return ErrNotFound
	}
	m.memberMapsLocked()
	m.apiConsumerPlanMaxMembers[planID] = maxMembers
	return nil
}

func (m *MemStore) SetConsumerKeyMember(_ context.Context, accountID, keyID, memberID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.consumerKeys[keyID]
	if !ok || k.AccountID != accountID {
		return ErrNotFound
	}
	m.memberMapsLocked()
	if memberID == "" {
		delete(m.consumerKeyMembers, keyID)
		return nil
	}
	mem, ok := m.apiConsumerMembers[memberID]
	if !ok || mem.ConsumerID != k.ConsumerID || mem.Status != APIConsumerMemberActive {
		return ErrNotFound
	}
	m.consumerKeyMembers[keyID] = memberID
	return nil
}

func (m *MemStore) AddAPIConsumerMemberUsage(_ context.Context, accountID string, u APIConsumerMemberUsageDay) error {
	if err := validateAPIConsumerMemberUsage(u); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	mem, ok := m.apiConsumerMembers[u.MemberID]
	if !ok || mem.AccountID != accountID || (u.ConsumerID != "" && mem.ConsumerID != u.ConsumerID) {
		return ErrNotFound
	}
	m.memberMapsLocked()
	key := apiConsumerMemberUsageKey{consumerID: mem.ConsumerID, memberID: mem.ID, day: utcDay(u.Day)}
	row := m.apiConsumerMemberUsage[key]
	row.AccountID, row.AppID, row.ConsumerID, row.MemberID, row.Day = mem.AccountID, mem.AppID, mem.ConsumerID, mem.ID, key.day
	row.Requests += u.Requests
	row.Errors += u.Errors
	row.BillableUnits += u.BillableUnits
	m.apiConsumerMemberUsage[key] = row
	return nil
}

func (m *MemStore) ListAPIConsumerMemberUsage(_ context.Context, accountID, consumerID string, from, to time.Time) ([]APIConsumerMemberUsageDay, error) {
	from, to = utcDay(from), utcDay(to)
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []APIConsumerMemberUsageDay{}
	for key, row := range m.apiConsumerMemberUsage {
		if row.AccountID == accountID && key.consumerID == consumerID && !key.day.Before(from) && !key.day.After(to) {
			out = append(out, row)
		}
	}
	sortAPIConsumerMemberUsage(out)
	return out, nil
}

func sortAPIConsumerMemberUsage(out []APIConsumerMemberUsageDay) {
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Day.Equal(out[j].Day) {
			return out[i].Day.Before(out[j].Day)
		}
		return out[i].MemberID < out[j].MemberID
	})
}

func (m *MemStore) DeleteAPIConsumerMemberUsage(_ context.Context, before time.Time) (int, error) {
	before = utcDay(before)
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for key := range m.apiConsumerMemberUsage {
		if key.day.Before(before) {
			delete(m.apiConsumerMemberUsage, key)
			n++
		}
	}
	return n, nil
}

// ---- PgStore ----

const apiConsumerMemberCols = `id::text, account_id::text, app_id::text, consumer_id::text, role, status, email,
	coalesce(identity_id::text, ''), monthly_unit_cap, invite_expires_at, coalesce(invited_by::text, ''),
	created_at, joined_at, removed_at`

func scanAPIConsumerMember(row pgx.Row) (APIConsumerMember, error) {
	var out APIConsumerMember
	var role, status string
	err := row.Scan(&out.ID, &out.AccountID, &out.AppID, &out.ConsumerID, &role, &status, &out.Email,
		&out.IdentityID, &out.MonthlyUnitCap, &out.InviteExpiresAt, &out.InvitedBy, &out.CreatedAt, &out.JoinedAt, &out.RemovedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return APIConsumerMember{}, ErrNotFound
	}
	out.Role, out.Status = APIConsumerMemberRole(role), APIConsumerMemberStatus(status)
	return out, err
}

func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// apiConsumerMemberQuerier is the pool or a transaction.
type apiConsumerMemberQuerier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func pgEnsureAPIConsumerOwner(ctx context.Context, q apiConsumerMemberQuerier, accountID, consumerID, email string) (APIConsumerMember, error) {
	if _, err := q.Exec(ctx, `insert into api_consumer_members (account_id, app_id, consumer_id, role, status, email, joined_at)
		select c.account_id, c.app_id, c.id, 'owner', 'active', $3, now()
		  from api_consumers c where c.id = $2::uuid and c.account_id = $1::uuid
		on conflict (consumer_id) where role = 'owner' do nothing`, accountID, consumerID, strings.TrimSpace(email)); err != nil {
		return APIConsumerMember{}, fmt.Errorf("ensure consumer owner: %w", err)
	}
	return scanAPIConsumerMember(q.QueryRow(ctx, `select `+apiConsumerMemberCols+` from api_consumer_members
		where consumer_id = $2::uuid and account_id = $1::uuid and role = 'owner'`, accountID, consumerID))
}

func (s *PgStore) EnsureAPIConsumerOwner(ctx context.Context, accountID, consumerID, email string) (APIConsumerMember, error) {
	if len(strings.TrimSpace(email)) > 320 {
		return APIConsumerMember{}, ErrInvalidArgument
	}
	if !validUUIDs(accountID, consumerID) {
		return APIConsumerMember{}, ErrNotFound
	}
	return pgEnsureAPIConsumerOwner(ctx, s.pool, accountID, consumerID, email)
}

func (s *PgStore) ListAPIConsumerMembers(ctx context.Context, accountID, consumerID string) ([]APIConsumerMember, error) {
	out := []APIConsumerMember{}
	if !validUUIDs(accountID, consumerID) {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `select `+apiConsumerMemberCols+` from api_consumer_members
		where account_id = $1::uuid and consumer_id = $2::uuid order by created_at, id`, accountID, consumerID)
	if err != nil {
		return nil, fmt.Errorf("list consumer members: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		mem, err := scanAPIConsumerMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, mem)
	}
	return out, rows.Err()
}

func (s *PgStore) GetAPIConsumerMember(ctx context.Context, accountID, memberID string) (APIConsumerMember, error) {
	if !validUUIDs(accountID, memberID) {
		return APIConsumerMember{}, ErrNotFound
	}
	return scanAPIConsumerMember(s.pool.QueryRow(ctx, `select `+apiConsumerMemberCols+` from api_consumer_members
		where id = $2::uuid and account_id = $1::uuid`, accountID, memberID))
}

func (s *PgStore) InviteAPIConsumerMember(ctx context.Context, in APIConsumerMemberInvite) (APIConsumerMember, error) {
	if err := validateAPIConsumerMemberInvite(&in); err != nil {
		return APIConsumerMember{}, err
	}
	if !validUUIDs(in.AccountID, in.ConsumerID) || (in.InvitedBy != "" && !validUUIDs(in.InvitedBy)) {
		return APIConsumerMember{}, ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return APIConsumerMember{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var appID string
	if err := tx.QueryRow(ctx, `select app_id::text from api_consumers where id = $1::uuid and account_id = $2::uuid for update`,
		in.ConsumerID, in.AccountID).Scan(&appID); errors.Is(err, pgx.ErrNoRows) {
		return APIConsumerMember{}, ErrNotFound
	} else if err != nil {
		return APIConsumerMember{}, fmt.Errorf("lock consumer: %w", err)
	}
	if _, err := pgEnsureAPIConsumerOwner(ctx, tx, in.AccountID, in.ConsumerID, ""); err != nil {
		return APIConsumerMember{}, err
	}
	if _, err := tx.Exec(ctx, `update api_consumer_members
		   set status = 'removed', removed_at = $2, invite_token_hash = null
		 where consumer_id = $1::uuid and status = 'invited' and invite_expires_at <= $2`, in.ConsumerID, in.Now); err != nil {
		return APIConsumerMember{}, fmt.Errorf("retire expired invites: %w", err)
	}
	var used, recent, seats int
	if err := tx.QueryRow(ctx, `select
		  count(*) filter (where status <> 'removed'),
		  count(*) filter (where role <> 'owner' and created_at > $2::timestamptz - interval '1 hour'),
		  coalesce((select coalesce(p.max_members, 1)
		              from (select plan_id from api_consumer_plan_assignments
		                     where consumer_id = $1::uuid and effective_from <= $2::timestamptz
		                     order by effective_from desc limit 1) a
		              left join api_consumer_plans p on p.id = a.plan_id), 1)
		  from api_consumer_members where consumer_id = $1::uuid`, in.ConsumerID, in.Now).Scan(&used, &recent, &seats); err != nil {
		return APIConsumerMember{}, fmt.Errorf("count consumer seats: %w", err)
	}
	if recent >= api.ConsumerTeamInvitesPerHour {
		return APIConsumerMember{}, &APIConsumerTeamInviteRateError{Limit: api.ConsumerTeamInvitesPerHour, Observed: recent}
	}
	if used >= seats {
		return APIConsumerMember{}, &APIConsumerTeamCapError{Limit: seats, Observed: used}
	}
	out, err := scanAPIConsumerMember(tx.QueryRow(ctx, `insert into api_consumer_members
		(account_id, app_id, consumer_id, role, status, email, invite_token_hash, invite_expires_at, invited_by, created_at)
		values ($1::uuid, $2::uuid, $3::uuid, $4, 'invited', $5, $6, $7, nullif($8, '')::uuid, $9)
		returning `+apiConsumerMemberCols,
		in.AccountID, appID, in.ConsumerID, string(in.Role), in.Email, in.TokenHash, in.Now.Add(api.ConsumerTeamInviteTTL), in.InvitedBy, in.Now))
	if isUniqueViolation(err) {
		return APIConsumerMember{}, ErrConflict
	}
	if err != nil {
		return APIConsumerMember{}, fmt.Errorf("insert consumer invite: %w", err)
	}
	return out, tx.Commit(ctx)
}

func (s *PgStore) AcceptAPIConsumerInvite(ctx context.Context, tokenHash []byte, identityID string, now time.Time) (APIConsumerMember, error) {
	if len(tokenHash) == 0 || (identityID != "" && !validUUIDs(identityID)) {
		return APIConsumerMember{}, ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return APIConsumerMember{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	out, err := scanAPIConsumerMember(tx.QueryRow(ctx, `update api_consumer_members
		   set status = 'active', joined_at = $2, invite_token_hash = null, invite_expires_at = null,
		       identity_id = nullif($3, '')::uuid
		 where invite_token_hash = $1 and status = 'invited' and invite_expires_at > $2
		 returning `+apiConsumerMemberCols, tokenHash, now.UTC(), identityID))
	if isUniqueViolation(err) {
		return APIConsumerMember{}, ErrConflict
	}
	if err != nil {
		return APIConsumerMember{}, err
	}
	if err := enqueueMemberWebhookTx(ctx, tx, AppWebhookEventConsumerMemberJoined, out, now); err != nil {
		return APIConsumerMember{}, err
	}
	return out, tx.Commit(ctx)
}

func (s *PgStore) UpdateAPIConsumerMember(ctx context.Context, accountID, memberID string, u APIConsumerMemberUpdate) (APIConsumerMember, error) {
	if err := validateAPIConsumerMemberUpdate(u); err != nil {
		return APIConsumerMember{}, err
	}
	current, err := s.GetAPIConsumerMember(ctx, accountID, memberID)
	if err != nil {
		return APIConsumerMember{}, err
	}
	if current.Role == APIConsumerMemberOwner {
		return APIConsumerMember{}, ErrInvalidArgument
	}
	var role *string
	if u.Role != nil {
		r := string(*u.Role)
		role = &r
	}
	out, err := scanAPIConsumerMember(s.pool.QueryRow(ctx, `update api_consumer_members
		   set role = coalesce($3, role), monthly_unit_cap = coalesce($4, monthly_unit_cap)
		 where id = $2::uuid and account_id = $1::uuid and role <> 'owner' and status <> 'removed'
		 returning `+apiConsumerMemberCols, accountID, memberID, role, u.MonthlyUnitCap))
	if errors.Is(err, ErrNotFound) {
		return APIConsumerMember{}, ErrConflict // removed, or became owner meanwhile
	}
	return out, err
}

func (s *PgStore) RemoveAPIConsumerMember(ctx context.Context, accountID, memberID string, now time.Time) (APIConsumerMember, int, error) {
	if !validUUIDs(accountID, memberID) {
		return APIConsumerMember{}, 0, ErrNotFound
	}
	now = now.UTC()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return APIConsumerMember{}, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	mem, err := scanAPIConsumerMember(tx.QueryRow(ctx, `select `+apiConsumerMemberCols+` from api_consumer_members
		where id = $2::uuid and account_id = $1::uuid for update`, accountID, memberID))
	if err != nil {
		return APIConsumerMember{}, 0, err
	}
	if mem.Role == APIConsumerMemberOwner {
		return APIConsumerMember{}, 0, ErrInvalidArgument
	}
	if mem.Status == APIConsumerMemberRemoved {
		return mem, 0, nil
	}
	mem, err = scanAPIConsumerMember(tx.QueryRow(ctx, `update api_consumer_members
		   set status = 'removed', removed_at = $2, invite_token_hash = null
		 where id = $1::uuid returning `+apiConsumerMemberCols, memberID, now))
	if err != nil {
		return APIConsumerMember{}, 0, fmt.Errorf("remove consumer member: %w", err)
	}
	tag, err := tx.Exec(ctx, `update consumer_keys set revoked_at = greatest($3::timestamptz, created_at)
		 where member_id = $1::uuid and consumer_id = $2::uuid and revoked_at is null`, memberID, mem.ConsumerID, now)
	if err != nil {
		return APIConsumerMember{}, 0, fmt.Errorf("revoke member keys: %w", err)
	}
	// An OAuth member's identity leaves with them: their next sign-in
	// enrolls on their own instead of reaching the team.
	if mem.IdentityID != "" {
		if _, err := tx.Exec(ctx, `delete from api_consumer_identities where id = $1::uuid and consumer_id = $2::uuid`,
			mem.IdentityID, mem.ConsumerID); err != nil {
			return APIConsumerMember{}, 0, fmt.Errorf("unlink member identity: %w", err)
		}
	}
	// A withdrawn invite never joined, so no one hears it left.
	if mem.JoinedAt != nil {
		if err := enqueueMemberWebhookTx(ctx, tx, AppWebhookEventConsumerMemberRemoved, mem, now); err != nil {
			return APIConsumerMember{}, 0, err
		}
	}
	return mem, int(tag.RowsAffected()), tx.Commit(ctx)
}

func (s *PgStore) TransferAPIConsumerOwnership(ctx context.Context, accountID, consumerID, memberID string) error {
	if !validUUIDs(accountID, consumerID, memberID) {
		return ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	target, err := scanAPIConsumerMember(tx.QueryRow(ctx, `select `+apiConsumerMemberCols+` from api_consumer_members
		where id = $3::uuid and account_id = $1::uuid and consumer_id = $2::uuid for update`, accountID, consumerID, memberID))
	if err != nil {
		return err
	}
	if target.Role == APIConsumerMemberOwner {
		return nil
	}
	if target.Status != APIConsumerMemberActive {
		return ErrConflict
	}
	// Keys without a member follow the owner; pin them to the outgoing one
	// so they do not move to the new owner.
	if _, err := tx.Exec(ctx, `update consumer_keys set member_id = (select id from api_consumer_members
		     where consumer_id = $1::uuid and role = 'owner')
		 where consumer_id = $1::uuid and member_id is null`, consumerID); err != nil {
		return fmt.Errorf("pin owner keys: %w", err)
	}
	if _, err := tx.Exec(ctx, `update api_consumer_members set role = 'admin'
		 where consumer_id = $1::uuid and role = 'owner'`, consumerID); err != nil {
		return fmt.Errorf("demote consumer owner: %w", err)
	}
	if _, err := tx.Exec(ctx, `update api_consumer_members set role = 'owner' where id = $1::uuid`, memberID); err != nil {
		return fmt.Errorf("promote consumer owner: %w", err)
	}
	return tx.Commit(ctx)
}

func (s *PgStore) APIConsumerPlanMaxMembers(ctx context.Context, accountID, planID string) (int, error) {
	if !validUUIDs(accountID, planID) {
		return 0, ErrNotFound
	}
	var n int
	err := s.pool.QueryRow(ctx, `select max_members from api_consumer_plans where id = $2::uuid and account_id = $1::uuid`,
		accountID, planID).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return n, err
}

func (s *PgStore) SetAPIConsumerPlanMaxMembers(ctx context.Context, accountID, planID string, maxMembers int) error {
	if maxMembers < 1 || maxMembers > api.ConsumerTeamMembersMax {
		return ErrInvalidArgument
	}
	if !validUUIDs(accountID, planID) {
		return ErrNotFound
	}
	tag, err := s.pool.Exec(ctx, `update api_consumer_plans set max_members = $3, updated_at = now()
		 where id = $2::uuid and account_id = $1::uuid`, accountID, planID, maxMembers)
	if err != nil {
		return fmt.Errorf("set plan max members: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) SetConsumerKeyMember(ctx context.Context, accountID, keyID, memberID string) error {
	if !validUUIDs(accountID, keyID) || (memberID != "" && !validUUIDs(memberID)) {
		return ErrNotFound
	}
	tag, err := s.pool.Exec(ctx, `update consumer_keys k set member_id = nullif($3, '')::uuid
		 where k.id = $2::uuid and k.account_id = $1::uuid
		   and ($3 = '' or exists (select 1 from api_consumer_members m
		         where m.id = nullif($3, '')::uuid and m.consumer_id = k.consumer_id and m.status = 'active'))`,
		accountID, keyID, memberID)
	if err != nil {
		return fmt.Errorf("set consumer key member: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) AddAPIConsumerMemberUsage(ctx context.Context, accountID string, u APIConsumerMemberUsageDay) error {
	if err := validateAPIConsumerMemberUsage(u); err != nil {
		return err
	}
	if !validUUIDs(accountID, u.MemberID) || (u.ConsumerID != "" && !validUUIDs(u.ConsumerID)) {
		return ErrNotFound
	}
	tag, err := s.pool.Exec(ctx, `insert into api_consumer_member_usage_days AS t
		(consumer_id, member_id, day, account_id, app_id, requests, errors, billable_units)
		select m.consumer_id, m.id, $3::date, m.account_id, m.app_id, $4, $5, $6
		  from api_consumer_members m where m.id = $2::uuid and m.account_id = $1::uuid
		   and ($7 = '' or m.consumer_id = nullif($7, '')::uuid)
		on conflict (consumer_id, member_id, day) do update
		   set requests = t.requests + excluded.requests, errors = t.errors + excluded.errors,
		       billable_units = t.billable_units + excluded.billable_units, updated_at = now()`,
		accountID, u.MemberID, utcDay(u.Day), u.Requests, u.Errors, u.BillableUnits, u.ConsumerID)
	if isForeignKeyViolation(err) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("add member usage: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) ListAPIConsumerMemberUsage(ctx context.Context, accountID, consumerID string, from, to time.Time) ([]APIConsumerMemberUsageDay, error) {
	out := []APIConsumerMemberUsageDay{}
	if !validUUIDs(accountID, consumerID) {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `select account_id::text, app_id::text, consumer_id::text, member_id::text, day,
		       requests, errors, billable_units
		  from api_consumer_member_usage_days
		 where account_id = $1::uuid and consumer_id = $2::uuid and day between $3::date and $4::date
		 order by day, member_id::text`, accountID, consumerID, utcDay(from), utcDay(to))
	if err != nil {
		return nil, fmt.Errorf("list member usage: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row APIConsumerMemberUsageDay
		if err := rows.Scan(&row.AccountID, &row.AppID, &row.ConsumerID, &row.MemberID, &row.Day,
			&row.Requests, &row.Errors, &row.BillableUnits); err != nil {
			return nil, err
		}
		row.Day = utcDay(row.Day)
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *PgStore) DeleteAPIConsumerMemberUsage(ctx context.Context, before time.Time) (int, error) {
	tag, err := s.pool.Exec(ctx, `delete from api_consumer_member_usage_days where day < $1::date`, utcDay(before))
	if err != nil {
		return 0, fmt.Errorf("prune member usage: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// keyMemberLocked is the member a key's usage is attributed to, as the Pg
// key reads return it: the key's member, else the consumer's owner.
func (m *MemStore) keyMemberLocked(k ConsumerKey) string {
	if id := m.consumerKeyMembers[k.ID]; id != "" {
		return id
	}
	for _, mem := range m.apiConsumerMembers {
		if k.ConsumerID != "" && mem.ConsumerID == k.ConsumerID && mem.Role == APIConsumerMemberOwner {
			return mem.ID
		}
	}
	return ""
}

func (m *MemStore) ConsumerKeyMemberID(_ context.Context, accountID, keyID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.consumerKeys[keyID]
	if !ok || k.AccountID != accountID {
		return "", ErrNotFound
	}
	return m.consumerKeyMembers[keyID], nil
}

func (m *MemStore) APIConsumerInviteByEmail(_ context.Context, accountID, appID, email string, now time.Time) (APIConsumerMember, error) {
	email = strings.TrimSpace(email)
	m.mu.Lock()
	defer m.mu.Unlock()
	var out APIConsumerMember
	for _, mem := range m.apiConsumerMembers {
		if mem.AccountID != accountID || mem.AppID != appID || mem.Status != APIConsumerMemberInvited || email == "" ||
			!strings.EqualFold(mem.Email, email) || !mem.InviteExpiresAt.After(now) {
			continue
		}
		if out.ID == "" || mem.CreatedAt.After(out.CreatedAt) {
			out = mem.APIConsumerMember
		}
	}
	if out.ID == "" {
		return APIConsumerMember{}, ErrNotFound
	}
	return out, nil
}

func (m *MemStore) APIConsumerIdentityMemberID(_ context.Context, accountID, consumerID, identityID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	owner := ""
	for _, mem := range m.apiConsumerMembers {
		if mem.AccountID != accountID || mem.ConsumerID != consumerID {
			continue
		}
		if identityID != "" && mem.IdentityID == identityID && mem.Status == APIConsumerMemberActive {
			return mem.ID, nil
		}
		if mem.Role == APIConsumerMemberOwner {
			owner = mem.ID
		}
	}
	return owner, nil
}

func (m *MemStore) APIConsumerTeamSeatsInUse(_ context.Context, accountID, consumerID string, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.apiConsumers[consumerID]; !ok || c.AccountID != accountID {
		return 0, ErrNotFound
	}
	used := 0
	for _, mem := range m.apiConsumerMembers {
		if mem.ConsumerID == consumerID && memberHoldsSeat(mem.APIConsumerMember, now) {
			used++
		}
	}
	return max(used, 1), nil
}

// memberHoldsSeat reports whether a member row counts against the plan's
// seats at now.
func memberHoldsSeat(mem APIConsumerMember, now time.Time) bool {
	switch mem.Status {
	case APIConsumerMemberActive:
		return true
	case APIConsumerMemberInvited:
		return mem.InviteExpiresAt != nil && mem.InviteExpiresAt.After(now)
	}
	return false
}

func (s *PgStore) ConsumerKeyMemberID(ctx context.Context, accountID, keyID string) (string, error) {
	if !validUUIDs(accountID, keyID) {
		return "", ErrNotFound
	}
	var memberID string
	err := s.pool.QueryRow(ctx, `select coalesce(member_id::text, '') from consumer_keys
		 where id = $2::uuid and account_id = $1::uuid`, accountID, keyID).Scan(&memberID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read consumer key member: %w", err)
	}
	return memberID, nil
}

func (s *PgStore) APIConsumerInviteByEmail(ctx context.Context, accountID, appID, email string, now time.Time) (APIConsumerMember, error) {
	email = strings.TrimSpace(email)
	if !validUUIDs(accountID, appID) || email == "" {
		return APIConsumerMember{}, ErrNotFound
	}
	return scanAPIConsumerMember(s.pool.QueryRow(ctx, `select `+apiConsumerMemberCols+` from api_consumer_members
		 where app_id = $2::uuid and account_id = $1::uuid and status = 'invited' and lower(email) = lower($3)
		   and invite_expires_at > $4
		 order by created_at desc limit 1`, accountID, appID, email, now.UTC()))
}

func (s *PgStore) APIConsumerIdentityMemberID(ctx context.Context, accountID, consumerID, identityID string) (string, error) {
	if !validUUIDs(accountID, consumerID) || (identityID != "" && !validUUIDs(identityID)) {
		return "", nil
	}
	var memberID string
	err := s.pool.QueryRow(ctx, `select id::text from api_consumer_members
		 where consumer_id = $2::uuid and account_id = $1::uuid
		   and ((identity_id = nullif($3, '')::uuid and status = 'active') or role = 'owner')
		 order by (role = 'owner') limit 1`, accountID, consumerID, identityID).Scan(&memberID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read consumer identity member: %w", err)
	}
	return memberID, nil
}

func (s *PgStore) APIConsumerTeamSeatsInUse(ctx context.Context, accountID, consumerID string, now time.Time) (int, error) {
	if !validUUIDs(accountID, consumerID) {
		return 0, ErrNotFound
	}
	var found bool
	var used int
	err := s.pool.QueryRow(ctx, `select exists (select 1 from api_consumers where id = $2::uuid and account_id = $1::uuid),
		  (select count(*) from api_consumer_members
		    where consumer_id = $2::uuid and account_id = $1::uuid
		      and (status = 'active' or (status = 'invited' and invite_expires_at > $3::timestamptz)))`,
		accountID, consumerID, now).Scan(&found, &used)
	if err != nil {
		return 0, fmt.Errorf("count consumer team seats: %w", err)
	}
	if !found {
		return 0, ErrNotFound
	}
	return max(used, 1), nil
}

func (m *MemStore) APIConsumerInviteByToken(_ context.Context, tokenHash []byte, now time.Time) (APIConsumerMember, error) {
	if len(tokenHash) == 0 {
		return APIConsumerMember{}, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, mem := range m.apiConsumerMembers {
		if mem.Status == APIConsumerMemberInvited && bytes.Equal(mem.tokenHash, tokenHash) && mem.InviteExpiresAt.After(now) {
			return mem.APIConsumerMember, nil
		}
	}
	return APIConsumerMember{}, ErrNotFound
}

func (s *PgStore) APIConsumerInviteByToken(ctx context.Context, tokenHash []byte, now time.Time) (APIConsumerMember, error) {
	if len(tokenHash) == 0 {
		return APIConsumerMember{}, ErrNotFound
	}
	return scanAPIConsumerMember(s.pool.QueryRow(ctx, `select `+apiConsumerMemberCols+` from api_consumer_members
		where invite_token_hash = $1 and status = 'invited' and invite_expires_at > $2::timestamptz`, tokenHash, now))
}

// memberWebhookPayload is the consumer.member_joined and
// consumer.member_removed payload (ADR-20261209184216 §6).
func memberWebhookPayload(mem APIConsumerMember, externalRef string, at time.Time) (json.RawMessage, error) {
	return json.Marshal(api.APIConsumerMemberWebhookPayload{AppID: mem.AppID, ConsumerID: mem.ConsumerID, ExternalRef: externalRef,
		MemberID: mem.ID, Email: mem.Email, Role: string(mem.Role), OccurredAt: at.UTC()})
}

// enqueueMemberWebhookLocked queues a member event for the app's webhooks.
// Callers hold m.mu.
func (m *MemStore) enqueueMemberWebhookLocked(event AppWebhookEvent, mem APIConsumerMember, at time.Time) {
	payload, err := memberWebhookPayload(mem, m.apiConsumers[mem.ConsumerID].ExternalRef, at)
	if err != nil {
		return
	}
	m.enqueueAppWebhookEventLocked(mem.AccountID, mem.AppID, event, mem.ID, payload, at)
}

// enqueueMemberWebhookTx queues a member event in the transaction that
// changed the member, keyed by the member so it is sent once.
func enqueueMemberWebhookTx(ctx context.Context, tx pgx.Tx, event AppWebhookEvent, mem APIConsumerMember, at time.Time) error {
	var externalRef string
	if err := tx.QueryRow(ctx, `select external_ref from api_consumers where id = $1::uuid`, mem.ConsumerID).Scan(&externalRef); err != nil {
		return fmt.Errorf("read consumer for member webhook: %w", err)
	}
	payload, err := memberWebhookPayload(mem, externalRef, at)
	if err != nil {
		return err
	}
	return enqueueAppWebhookEventTx(ctx, tx, mem.AccountID, mem.AppID, event, mem.ID, payload)
}
