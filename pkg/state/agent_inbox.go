package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentpayload"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Keep private RAP bodies out of history, consumer-group snapshots and
// trigger ledgers. Only the owning application can resolve the reference.
type AgentInboxGrant struct {
	AccountID, IssuerOrg, IssuerAccount string
	IssuerRevision                      int64
	IssuedAt                            time.Time
	Access                              AgentInboxAccess `json:",omitzero"`
}

// AgentInboxAccess preserves additional result authorization inside the sealed
// payload. Source IDs and credentials stay out of realtime history.
type AgentInboxAccess struct {
	Scope, AppID, BucketID, IssuerKeyID string
}

type agentInboxKey struct{}

func WithPrivateAgentInbox(ctx context.Context, grant AgentInboxGrant) context.Context {
	return context.WithValue(ctx, agentInboxKey{}, grant)
}

type agentInboxEventGuardKey struct{}

type agentInboxEventGuard struct {
	expiresAt time.Time
	approval  *HostedApprovalScope
}

// WithAgentInboxEventDeadline requires the private inbox append to verify the
// original callback's revocation and deadline in its publication transaction.
func WithAgentInboxEventDeadline(ctx context.Context, expiresAt time.Time) context.Context {
	return context.WithValue(ctx, agentInboxEventGuardKey{}, agentInboxEventGuard{expiresAt: expiresAt})
}

// WithHostedApprovalInboxEvent protects the originating key and completes the
// watch in the same transaction as its decision event.
func WithHostedApprovalInboxEvent(ctx context.Context, scope HostedApprovalScope, complete func(context.Context, pgx.Tx) error) context.Context {
	if complete != nil {
		ctx = context.WithValue(ctx, agentInboxCommitKey{}, complete)
	}
	return context.WithValue(ctx, agentInboxEventGuardKey{}, agentInboxEventGuard{expiresAt: scope.ExpiresAt, approval: &scope})
}

var errAgentInboxCallbackBusy = errors.New("agent inbox callback is busy")

func checkAgentInboxEventCallback(ctx context.Context, tx pgx.Tx, a AgentInboxAddress, issuedAt time.Time, guard agentInboxEventGuard) error {
	var keyID, orgID any
	if scope := guard.approval; scope != nil {
		if scope.AccountID != a.AccountID || scope.AppID != a.AppID || scope.EndpointID != a.EndpointID ||
			scope.ThreadID != a.ThreadID || !scope.IssuedAt.Equal(issuedAt) ||
			!canonicalStateUUID(scope.KeyID) || !canonicalStateUUID(scope.OrgID) {
			return ErrNotFound
		}
		keyID, orgID = scope.KeyID, scope.OrgID
	}
	// Publication already holds the channel lock. Retry if a revocation or
	// another writer holds the callback lock, avoiding a lock-order cycle.
	var locked bool
	err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(`+agentCallbackThreadKeySQL+`)`, a.EndpointID, a.ThreadID).Scan(&locked)
	if err != nil {
		return mapErr(err)
	}
	if !locked {
		return errAgentInboxCallbackBusy
	}
	// Start a new statement so a revocation committed before acquiring the
	// lock is visible. The lock stays held through publication.
	var live bool
	// Pin the enabled endpoint and watch key through publication. Use
	// NOWAIT while holding the channel and callback locks so writers can retry.
	err = tx.QueryRow(ctx, `WITH live_endpoint AS MATERIALIZED (
		SELECT id FROM managed_realtime_endpoints
		WHERE id=$1::uuid AND account_id=$2::uuid AND app_id=$3::uuid AND enabled
		FOR SHARE NOWAIT
	), watch_key AS MATERIALIZED (
		SELECT status, revoked_at, expires_at FROM api_keys
		WHERE id=$7::uuid AND account_id=$2::uuid AND (org_id IS NULL OR org_id=$8::uuid)
		FOR SHARE NOWAIT
	)
	SELECT $6::timestamptz > clock_timestamp()
		AND EXISTS (SELECT 1 FROM live_endpoint)
		AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations
			WHERE endpoint_id=$1::uuid AND thread_id=$4::text AND revoked_at >= $5::timestamptz)
		AND ($7::uuid IS NULL OR EXISTS (
			SELECT 1 FROM watch_key
			WHERE status IN ('active','grace') AND revoked_at IS NULL
				AND (expires_at IS NULL OR expires_at > clock_timestamp())
		))`,
		a.EndpointID, a.AccountID, a.AppID, a.ThreadID, issuedAt, guard.expiresAt, keyID, orgID).Scan(&live)
	if err != nil {
		return mapErr(err)
	}
	if !live {
		return ErrNotFound
	}
	return nil
}

type AgentInboxPayload struct {
	Grant AgentInboxGrant
	Data  []byte
}

type inboxReference struct {
	ID string `json:"gregale_inbox_payload"`
}

type AgentInboxAddress struct {
	AccountID, AppID, EndpointID, ThreadID, MessageID, Kind string
}

func (a AgentInboxAddress) scope(id string) []string {
	return []string{a.AccountID, a.AppID, a.EndpointID, a.ThreadID, a.MessageID, a.Kind, id}
}

// Bind both the routing metadata and the original issuer to this message.
// A changed app or ownership transfer cannot inherit old references.
func (s *PgStore) AgentInboxPayload(ctx context.Context, a AgentInboxAddress, id string) (AgentInboxPayload, error) {
	return s.readAgentInboxPayload(ctx, s.pool, a, id)
}

func (s *PgStore) readAgentInboxPayload(ctx context.Context, db sqlc.DBTX, a AgentInboxAddress, id string) (AgentInboxPayload, error) {
	var payload AgentInboxPayload
	if !canonicalStateUUID(id) || !canonicalStateUUID(a.AccountID) || !canonicalStateUUID(a.EndpointID) || !canonicalStateUUID(a.AppID) {
		return payload, ErrNotFound
	}
	body, err := sqlc.New().ReadAgentInboxPayload(ctx, db, sqlc.ReadAgentInboxPayloadParams{
		ID: mustPgUUID(id), AccountID: mustPgUUID(a.AccountID), AppID: mustPgUUID(a.AppID), EndpointID: mustPgUUID(a.EndpointID)})
	if err != nil {
		return payload, mapErr(err)
	}
	raw, err := s.agentPayloads.Open(ctx, "inbox", body, a.scope(id)...)
	if errors.Is(err, agentpayload.ErrIdentity) {
		return payload, ErrNotFound
	}
	if err != nil {
		return payload, err
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Grant.AccountID != a.AccountID || len(payload.Data) == 0 {
		return AgentInboxPayload{}, ErrNotFound
	}
	return payload, nil
}

func (s *PgStore) saveAgentInboxPayload(ctx context.Context, tx pgx.Tx, a AgentInboxAddress, grant AgentInboxGrant, data []byte) ([]byte, error) {
	id := uuid.NewString()
	raw, err := json.Marshal(AgentInboxPayload{Grant: grant, Data: data})
	if err != nil {
		return nil, err
	}
	// Base64 encoding keeps every byte of the original 4 KiB reply intact.
	body, err := s.agentPayloads.Seal("inbox", raw, 6656, a.scope(id)...)
	if err != nil {
		return nil, err
	}
	_, err = sqlc.New().SaveAgentInboxPayload(ctx, tx, sqlc.SaveAgentInboxPayloadParams{
		ID: mustPgUUID(id), AccountID: mustPgUUID(a.AccountID), AppID: mustPgUUID(a.AppID), EndpointID: mustPgUUID(a.EndpointID), Body: body})
	if err != nil {
		return nil, mapErr(err)
	}
	return json.Marshal(inboxReference{ID: id})
}

// age encryption is randomized. On retry compare the original body under
// the channel lock, leaving both the reference and sequence unchanged.
func (s *PgStore) matchAgentInboxPayload(ctx context.Context, tx pgx.Tx, a AgentInboxAddress, grant AgentInboxGrant, existing, data []byte) error {
	var ref inboxReference
	if json.Unmarshal(existing, &ref) != nil || ref.ID == "" {
		return ErrConflict
	}
	old, err := s.readAgentInboxPayload(ctx, tx, a, ref.ID)
	if errors.Is(err, ErrNotFound) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if old.Grant.IssuerOrg != grant.IssuerOrg || old.Grant.IssuerAccount != grant.IssuerAccount || old.Grant.IssuerRevision != grant.IssuerRevision ||
		old.Grant.Access != grant.Access || !bytes.Equal(old.Data, data) {
		return ErrConflict
	}
	return nil
}

func (s *PgStore) privateInboxAddress(ctx context.Context, grant AgentInboxGrant, endpointID, channel string, metadata map[string]string) (AgentInboxAddress, error) {
	if channel != api.AgentInboxChannel || metadata["thread_id"] == "" || metadata["message_id"] == "" || metadata["kind"] == "" || grant.IssuedAt.IsZero() {
		return AgentInboxAddress{}, ErrInvalidArgument
	}
	ep, err := s.ManagedRealtimeEndpointByID(ctx, endpointID)
	if err != nil {
		return AgentInboxAddress{}, err
	}
	if ep.AccountID != grant.AccountID || !canonicalStateUUID(ep.AppID) {
		return AgentInboxAddress{}, ErrNotFound
	}
	return AgentInboxAddress{AccountID: ep.AccountID, AppID: ep.AppID, EndpointID: endpointID, ThreadID: metadata["thread_id"], MessageID: metadata["message_id"], Kind: metadata["kind"]}, nil
}
