package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Linking an OAuth identity to an existing consumer (ADR-20261124094745):
// a person who already holds a consumer key for an app and then signs in to
// its MCP server proves the key, and their sign-ins bill to that consumer.
// The consumer their first sign-in enrolled is revoked, and its external ref
// becomes linkedConsumerRef so the ref is free: after the owner unlinks the
// identity, its next sign-in enrolls a new consumer. (A consumer the owner
// revoked keeps its ref, so its sign-ins stay refused.) An identity linked
// to a key's consumer is moved again only after the owner unlinks it.

// linkedConsumerRef is the external ref of a consumer a link closed.
func linkedConsumerRef(consumerID string) string { return "linked:" + consumerID }

// ErrAPIConsumerKeyRejected reports a consumer key that is not a live key
// of one of the app's active consumers. Callers answer every such key the
// same way.
var ErrAPIConsumerKeyRejected = errors.New("consumer key rejected")

// APIConsumerIdentityLink points an issuer and subject at ConsumerID.
type APIConsumerIdentityLink struct {
	AccountID, AppID, Issuer, Subject, Email, ConsumerID string
	// EmailVerified is the issuer's email_verified claim.
	EmailVerified bool
	// InviteMemberID, when set, is a pending invite of ConsumerID that the
	// link accepts and binds to the identity in the same step (an OAuth
	// join on a verified email, ADR-20261209184216 §4). ErrNotFound when
	// the invite is gone or expired; nothing changes then.
	InviteMemberID string
}

// APIConsumerIdentityLinkStore links, lists and unlinks OAuth identities.
// Optional, like the other pricing stores.
type APIConsumerIdentityLinkStore interface {
	// LinkAPIConsumerIdentity points the identity at in.ConsumerID, creating
	// it when needed, and returns it with the ID of the consumer it was
	// enrolled as when that consumer was revoked ("" otherwise).
	// ErrNotFound when the consumer is not an active consumer of the app;
	// ErrConflict when the identity is linked to another key's consumer.
	LinkAPIConsumerIdentity(ctx context.Context, in APIConsumerIdentityLink) (APIConsumerIdentity, string, error)
	// ListAPIConsumerIdentities returns the app's identities, newest first.
	ListAPIConsumerIdentities(ctx context.Context, accountID, appID string) ([]APIConsumerIdentity, error)
	// DeleteAPIConsumerIdentity unlinks an identity; the person's next
	// sign-in enrolls again or links again. ErrNotFound when it is not the
	// app's.
	DeleteAPIConsumerIdentity(ctx context.Context, accountID, appID, identityID string) error
}

var (
	_ APIConsumerIdentityLinkStore = (*MemStore)(nil)
	_ APIConsumerIdentityLinkStore = (*PgStore)(nil)
)

func validateAPIConsumerIdentityLink(in APIConsumerIdentityLink) error {
	// A link creates no consumer, so it has no effective minute of its own.
	if err := validateAPIConsumerEnrollment(APIConsumerEnrollment{AccountID: in.AccountID, AppID: in.AppID, Issuer: in.Issuer,
		Subject: in.Subject, EffectiveFrom: time.Now().UTC().Truncate(time.Minute)}); err != nil {
		return err
	}
	if _, err := uuid.Parse(in.ConsumerID); err != nil {
		return fmt.Errorf("consumer identity link: consumer_id must be a UUID (%w): %w", err, ErrAPIConsumerIdentityInvalid)
	}
	if in.InviteMemberID != "" && !validUUIDs(in.InviteMemberID) {
		return fmt.Errorf("consumer identity link: invite_member_id must be a UUID: %w", ErrAPIConsumerIdentityInvalid)
	}
	return nil
}

// LinkAPIConsumerIdentity implements APIConsumerIdentityLinkStore.
func (m *MemStore) LinkAPIConsumerIdentity(_ context.Context, in APIConsumerIdentityLink) (APIConsumerIdentity, string, error) {
	if err := validateAPIConsumerIdentityLink(in); err != nil {
		return APIConsumerIdentity{}, "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	target, ok := m.apiConsumers[in.ConsumerID]
	if !ok || target.AccountID != in.AccountID || target.AppID != in.AppID || !target.Active() || target.EnvironmentID != "" {
		return APIConsumerIdentity{}, "", ErrNotFound
	}
	now := time.Now().UTC()
	if in.InviteMemberID != "" {
		invite, ok := m.apiConsumerMembers[in.InviteMemberID]
		if !ok || invite.ConsumerID != target.ID || invite.Status != APIConsumerMemberInvited || !invite.InviteExpiresAt.After(now) {
			return APIConsumerIdentity{}, "", ErrNotFound
		}
	}
	if m.apiConsumerIdentities == nil {
		m.apiConsumerIdentities = map[string]APIConsumerIdentity{}
	}
	for key, id := range m.apiConsumerIdentities {
		if id.AppID != in.AppID || id.Issuer != in.Issuer || id.Subject != in.Subject {
			continue
		}
		if email, changed := apiConsumerIdentityEmailUpdate(id, in.Email, in.EmailVerified); changed {
			id.Email, id.EmailVerified, id.UpdatedAt = email, true, now
			m.apiConsumerIdentities[key] = id
		}
		if id.ConsumerID == target.ID {
			m.acceptLinkedInviteLocked(in.InviteMemberID, id.ID, now)
			return id, "", nil
		}
		previous, ok := m.apiConsumers[id.ConsumerID]
		if ok && previous.ExternalRef != apiConsumerIdentityRef(in.Issuer, in.Subject) {
			return APIConsumerIdentity{}, "", ErrConflict
		}
		revoked := ""
		if ok && previous.Active() {
			previous.Status, previous.RevokedAt, previous.UpdatedAt = APIConsumerStatusRevoked, &now, now
			revoked = previous.ID
		}
		if ok {
			previous.ExternalRef = linkedConsumerRef(previous.ID)
			m.apiConsumers[previous.ID] = previous
			m.cascadeConsumerRevocationLocked(previous)
		}
		id.ConsumerID, id.UpdatedAt = target.ID, now
		m.apiConsumerIdentities[key] = id
		m.acceptLinkedInviteLocked(in.InviteMemberID, id.ID, now)
		return id, revoked, nil
	}
	id := APIConsumerIdentity{ID: uuid.NewString(), AccountID: in.AccountID, AppID: in.AppID, ConsumerID: target.ID, Issuer: in.Issuer,
		Subject: in.Subject, Email: apiConsumerIdentityEmail(in.Email), CreatedAt: now, UpdatedAt: now}
	id.EmailVerified = in.EmailVerified && id.Email != ""
	m.apiConsumerIdentities[id.ID] = id
	m.acceptLinkedInviteLocked(in.InviteMemberID, id.ID, now)
	return id, "", nil
}

// acceptLinkedInviteLocked activates the invite a link checked, bound to
// the identity. Callers hold m.mu.
func (m *MemStore) acceptLinkedInviteLocked(memberID, identityID string, now time.Time) {
	if memberID == "" {
		return
	}
	mem := m.apiConsumerMembers[memberID]
	mem.Status, mem.JoinedAt, mem.InviteExpiresAt, mem.tokenHash, mem.IdentityID = APIConsumerMemberActive, &now, nil, nil, identityID
	m.apiConsumerMembers[memberID] = mem
	m.enqueueMemberWebhookLocked(AppWebhookEventConsumerMemberJoined, mem.APIConsumerMember, now)
}

// ListAPIConsumerIdentities implements APIConsumerIdentityLinkStore.
func (m *MemStore) ListAPIConsumerIdentities(_ context.Context, accountID, appID string) ([]APIConsumerIdentity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []APIConsumerIdentity{}
	for _, id := range m.apiConsumerIdentities {
		if id.AccountID == accountID && id.AppID == appID {
			out = append(out, id)
		}
	}
	sortAPIConsumerIdentities(out)
	return out, nil
}

func sortAPIConsumerIdentities(ids []APIConsumerIdentity) {
	for i := 1; i < len(ids); i++ {
		for j := i; j > 0 && (ids[j].CreatedAt.After(ids[j-1].CreatedAt) ||
			(ids[j].CreatedAt.Equal(ids[j-1].CreatedAt) && ids[j].ID > ids[j-1].ID)); j-- {
			ids[j], ids[j-1] = ids[j-1], ids[j]
		}
	}
}

// DeleteAPIConsumerIdentity implements APIConsumerIdentityLinkStore.
func (m *MemStore) DeleteAPIConsumerIdentity(_ context.Context, accountID, appID, identityID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.apiConsumerIdentities[identityID]
	if !ok || id.AccountID != accountID || id.AppID != appID {
		return ErrNotFound
	}
	delete(m.apiConsumerIdentities, identityID)
	return nil
}

// LinkAPIConsumerIdentity implements APIConsumerIdentityLinkStore.
func (s *PgStore) LinkAPIConsumerIdentity(ctx context.Context, in APIConsumerIdentityLink) (APIConsumerIdentity, string, error) {
	if err := validateAPIConsumerIdentityLink(in); err != nil {
		return APIConsumerIdentity{}, "", err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return APIConsumerIdentity{}, "", fmt.Errorf("link consumer identity: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The settings row serializes the app's enrollments; holding it here too
	// keeps a link from racing the same caller's first enrollment.
	var locked int
	err = tx.QueryRow(ctx, `select 1 from api_consumer_signup_settings where app_id = $1::uuid and account_id = $2::uuid for update`,
		in.AppID, in.AccountID).Scan(&locked)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return APIConsumerIdentity{}, "", fmt.Errorf("link consumer identity: lock settings: %w", err)
	}
	target, err := scanAPIConsumerRow(tx.QueryRow(ctx, `select `+apiConsumerSelectCols+` from api_consumers
		where id = $1::uuid and account_id = $2::uuid and app_id = $3::uuid and environment_id is null for update`, in.ConsumerID, in.AccountID, in.AppID))
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !target.Active()) {
		return APIConsumerIdentity{}, "", ErrNotFound
	}
	if err != nil {
		return APIConsumerIdentity{}, "", fmt.Errorf("link consumer identity: consumer: %w", err)
	}
	if in.InviteMemberID != "" {
		var invited int
		err := tx.QueryRow(ctx, `select 1 from api_consumer_members where id = $1::uuid and consumer_id = $2::uuid
			and status = 'invited' and invite_expires_at > now() for update`, in.InviteMemberID, target.ID).Scan(&invited)
		if errors.Is(err, pgx.ErrNoRows) {
			return APIConsumerIdentity{}, "", ErrNotFound
		}
		if err != nil {
			return APIConsumerIdentity{}, "", fmt.Errorf("link consumer identity: invite: %w", err)
		}
	}
	id, err := scanAPIConsumerIdentity(tx.QueryRow(ctx, `select `+apiConsumerIdentityCols+` from api_consumer_identities
		where app_id = $1::uuid and issuer = $2 and subject = $3 for update`, in.AppID, in.Issuer, in.Subject))
	switch {
	case errors.Is(err, ErrNotFound):
		id, err = scanAPIConsumerIdentity(tx.QueryRow(ctx, `insert into api_consumer_identities
			(account_id, app_id, consumer_id, issuer, subject, email, email_verified)
			values ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7 and $6 <> '')
			returning `+apiConsumerIdentityCols, in.AccountID, in.AppID, target.ID, in.Issuer, in.Subject, apiConsumerIdentityEmail(in.Email),
			in.EmailVerified))
		if err != nil {
			return APIConsumerIdentity{}, "", fmt.Errorf("link consumer identity: insert: %w", err)
		}
		if err := acceptLinkedInviteTx(ctx, tx, in.InviteMemberID, id.ID); err != nil {
			return APIConsumerIdentity{}, "", err
		}
		return id, "", tx.Commit(ctx)
	case err != nil:
		return APIConsumerIdentity{}, "", fmt.Errorf("link consumer identity: identity: %w", err)
	}
	if id, err = refreshAPIConsumerIdentityEmail(ctx, tx, id, in.Email, in.EmailVerified); err != nil {
		return APIConsumerIdentity{}, "", fmt.Errorf("link consumer identity: %w", err)
	}
	if id.ConsumerID == target.ID {
		if err := acceptLinkedInviteTx(ctx, tx, in.InviteMemberID, id.ID); err != nil {
			return APIConsumerIdentity{}, "", err
		}
		return id, "", tx.Commit(ctx)
	}
	previous, err := scanAPIConsumerRow(tx.QueryRow(ctx, `select `+apiConsumerSelectCols+` from api_consumers where id = $1::uuid for update`,
		id.ConsumerID))
	if err != nil {
		return APIConsumerIdentity{}, "", fmt.Errorf("link consumer identity: previous consumer: %w", err)
	}
	if previous.ExternalRef != apiConsumerIdentityRef(in.Issuer, in.Subject) {
		return APIConsumerIdentity{}, "", ErrConflict
	}
	revoked := ""
	if previous.Active() {
		revoked = previous.ID
	}
	if _, err := tx.Exec(ctx, `update api_consumers set status = 'revoked', revoked_at = coalesce(revoked_at, now()), updated_at = now(),
		external_ref = $2 where id = $1::uuid`, previous.ID, linkedConsumerRef(previous.ID)); err != nil {
		return APIConsumerIdentity{}, "", fmt.Errorf("link consumer identity: revoke: %w", err)
	}
	id, err = scanAPIConsumerIdentity(tx.QueryRow(ctx, `update api_consumer_identities set consumer_id = $2::uuid, updated_at = now()
		where id = $1::uuid returning `+apiConsumerIdentityCols, id.ID, target.ID))
	if err != nil {
		return APIConsumerIdentity{}, "", fmt.Errorf("link consumer identity: update: %w", err)
	}
	if err := acceptLinkedInviteTx(ctx, tx, in.InviteMemberID, id.ID); err != nil {
		return APIConsumerIdentity{}, "", err
	}
	return id, revoked, tx.Commit(ctx)
}

// acceptLinkedInviteTx activates the invite a link locked, bound to the
// identity, and points the identity at its member.
func acceptLinkedInviteTx(ctx context.Context, tx pgx.Tx, memberID, identityID string) error {
	if memberID == "" {
		return nil
	}
	mem, err := scanAPIConsumerMember(tx.QueryRow(ctx, `update api_consumer_members
		   set status = 'active', joined_at = now(), invite_token_hash = null, invite_expires_at = null, identity_id = $2::uuid
		 where id = $1::uuid returning `+apiConsumerMemberCols, memberID, identityID))
	if isUniqueViolation(err) {
		return ErrConflict
	}
	if err != nil {
		return fmt.Errorf("link consumer identity: accept invite: %w", err)
	}
	if err := enqueueMemberWebhookTx(ctx, tx, AppWebhookEventConsumerMemberJoined, mem, *mem.JoinedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `update api_consumer_identities set member_id = $2::uuid where id = $1::uuid`, identityID, memberID); err != nil {
		return fmt.Errorf("link consumer identity: member: %w", err)
	}
	return nil
}

// ListAPIConsumerIdentities implements APIConsumerIdentityLinkStore.
func (s *PgStore) ListAPIConsumerIdentities(ctx context.Context, accountID, appID string) ([]APIConsumerIdentity, error) {
	if _, err := uuid.Parse(accountID); err != nil {
		return nil, ErrNotFound
	}
	if _, err := uuid.Parse(appID); err != nil {
		return nil, ErrNotFound
	}
	rows, err := s.pool.Query(ctx, `select `+apiConsumerIdentityCols+` from api_consumer_identities
		where account_id = $1::uuid and app_id = $2::uuid order by created_at desc, id desc`, accountID, appID)
	if err != nil {
		return nil, fmt.Errorf("list consumer identities: %w", err)
	}
	defer rows.Close()
	out := []APIConsumerIdentity{}
	for rows.Next() {
		id, err := scanAPIConsumerIdentity(rows)
		if err != nil {
			return nil, fmt.Errorf("list consumer identities: scan: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// DeleteAPIConsumerIdentity implements APIConsumerIdentityLinkStore.
func (s *PgStore) DeleteAPIConsumerIdentity(ctx context.Context, accountID, appID, identityID string) error {
	if _, err := uuid.Parse(identityID); err != nil {
		return ErrNotFound
	}
	tag, err := s.pool.Exec(ctx, `delete from api_consumer_identities where id = $1::uuid and account_id = $2::uuid and app_id = $3::uuid`,
		identityID, accountID, appID)
	if err != nil {
		return fmt.Errorf("delete consumer identity: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
