// adr: 20261217133700
package state

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const (
	HostedApprovalJobRun         = "job_run"
	HostedApprovalWorkflowResume = "workflow_resume"
)

type HostedApprovalScope struct {
	AccountID, OrgID, KeyID, AppID, EndpointID, ThreadID string
	IssuedAt, ExpiresAt                                  time.Time
}

const agentCallbackThreadKeySQL = `hashtextextended('agent-callback-thread:' || $1::uuid::text || ':' || $2::text, 0)`

// LockAgentCallbackThread orders hosted write admission against callback
// revocation, including the first revocation of a thread with no row yet.
func LockAgentCallbackThread(ctx context.Context, tx pgx.Tx, endpoint, thread string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+agentCallbackThreadKeySQL+`)`, endpoint, thread)
	return err
}

func (s HostedApprovalScope) lockLiveCallback(ctx context.Context, tx pgx.Tx) error {
	if err := LockAgentCallbackThread(ctx, tx, s.EndpointID, s.ThreadID); err != nil {
		return err
	}
	// Read the cutoff after taking the thread lock so a revocation that
	// committed while waiting is visible to this transaction.
	var endpoint string
	err := tx.QueryRow(ctx, `WITH endpoint AS MATERIALIZED (
		SELECT id FROM managed_realtime_endpoints
		WHERE id=$1::uuid AND account_id=$2::uuid AND app_id=$3::uuid AND enabled
		FOR SHARE
	)
	SELECT id::text FROM endpoint
	WHERE $6::timestamptz > clock_timestamp()
	  AND NOT EXISTS (
		SELECT 1 FROM agent_callback_revocations
		WHERE endpoint_id=$1::uuid AND thread_id=$4::text AND revoked_at >= $5::timestamptz
	  )`, s.EndpointID, s.AccountID, s.AppID, s.ThreadID, s.IssuedAt, s.ExpiresAt).Scan(&endpoint)
	return mapErr(err)
}

// HostedApprovalDispatchAllowed checks a consumed write's current authority
// in one snapshot, immediately before sending work to an attached task.
func (s *PgStore) HostedApprovalDispatchAllowed(ctx context.Context, scope HostedApprovalScope) (bool, error) {
	allowed, err := sqlc.New().HostedApprovalDispatchAllowed(ctx, s.pool, sqlc.HostedApprovalDispatchAllowedParams{
		EndpointID: mustPgUUID(scope.EndpointID), AccountID: mustPgUUID(scope.AccountID),
		AppID: mustPgUUID(scope.AppID), KeyID: mustPgUUID(scope.KeyID), OrgID: mustPgUUID(scope.OrgID),
		ThreadID: scope.ThreadID, CallbackIssuedAt: pgTime(scope.IssuedAt), CallbackExpiresAt: pgTime(scope.ExpiresAt),
	})
	return allowed, mapErr(err)
}

func (s HostedApprovalScope) liveCallbackLocked(m *MemStore, now time.Time) bool {
	ep, ok := m.managedRealtimeEndpoints[s.EndpointID]
	return ok && ep.Enabled && ep.AccountID == s.AccountID && ep.AppID == s.AppID && now.Before(s.ExpiresAt)
}

func hostedWriteScope(a AgentApproval, appID, kind string) (HostedApprovalScope, bool) {
	if a.HostedOrigin == nil || a.HostedOrigin.Kind != kind {
		return HostedApprovalScope{}, false
	}
	s := a.HostedOrigin.Scope
	return s, s.AppID == appID && s.matchesApproval(a)
}

func (s HostedApprovalScope) matchesApproval(a AgentApproval) bool {
	return s.AccountID == a.AccountID && s.OrgID == a.OrgID && s.KeyID == a.KeyID && validUUID(s.AppID) &&
		validUUID(s.EndpointID) && s.ThreadID != "" && !s.IssuedAt.IsZero() && s.ExpiresAt.After(s.IssuedAt)
}

func (s HostedApprovalScope) digest() []byte {
	raw, _ := json.Marshal([]any{"hosted-approval-scope-v1", s.AccountID, s.OrgID, s.KeyID, s.AppID, s.EndpointID, s.ThreadID,
		s.IssuedAt.UTC(), s.ExpiresAt.UTC()})
	digest := sha256.Sum256(raw)
	return digest[:]
}

type HostedApprovalOrigin struct {
	Scope HostedApprovalScope
	Kind  string
}

type HostedApprovalReceipt struct {
	ID, Kind, Status                string
	CreatedAt, DecidedAt, ExpiresAt time.Time
}

func (r HostedApprovalReceipt) EffectiveStatus(now time.Time) string {
	return (AgentApproval{Status: r.Status, ExpiresAt: r.ExpiresAt}).EffectiveStatus(now)
}

type HostedApprovalNotice struct {
	Scope   HostedApprovalScope
	Receipt HostedApprovalReceipt
	CallID  string
}

type HostedApprovalInboxStore interface {
	BindHostedApproval(context.Context, AgentApproval) error
	ListHostedApprovalInbox(context.Context, HostedApprovalScope, int, int) ([]HostedApprovalReceipt, error)
	GetHostedApprovalInbox(context.Context, HostedApprovalScope, string) (HostedApprovalReceipt, error)
	RegisterHostedApprovalWatch(context.Context, pgx.Tx, HostedApprovalScope, string, string, time.Time) (string, error)
	ClaimHostedApprovalWatches(context.Context, time.Time, int) ([]HostedApprovalNotice, error)
	FinishHostedApprovalWatch(context.Context, pgx.Tx, HostedApprovalNotice, time.Time) error
}

func (s *PgStore) BindHostedApproval(ctx context.Context, a AgentApproval) error {
	return bindHostedApproval(ctx, s.pool, a)
}

func bindHostedApproval(ctx context.Context, db sqlc.DBTX, a AgentApproval) error {
	if a.HostedOrigin == nil {
		return ErrInvalidArgument
	}
	origin := *a.HostedOrigin
	sc := origin.Scope
	if !validUUID(a.ID) || !validUUID(sc.AccountID) || !validUUID(sc.OrgID) || !validUUID(sc.KeyID) ||
		!validUUID(sc.AppID) || !validUUID(sc.EndpointID) || sc.AccountID != a.AccountID || sc.OrgID != a.OrgID || sc.KeyID != a.KeyID ||
		sc.ThreadID == "" || sc.IssuedAt.IsZero() || !sc.ExpiresAt.After(sc.IssuedAt) || a.ExpiresAt.After(sc.ExpiresAt) ||
		a.Category != api.AgentApprovalProduction || a.Method != "POST" || len(a.BodySHA256) != sha256.Size ||
		(origin.Kind != HostedApprovalJobRun && origin.Kind != HostedApprovalWorkflowResume) {
		return ErrInvalidArgument
	}
	n, err := sqlc.New().TrackHostedApproval(ctx, db, sqlc.TrackHostedApprovalParams{
		ApprovalID: mustPgUUID(a.ID), AccountID: mustPgUUID(a.AccountID), OrgID: mustPgUUID(a.OrgID), KeyID: mustPgUUID(a.KeyID),
		AppID: mustPgUUID(sc.AppID), EndpointID: mustPgUUID(sc.EndpointID), ThreadID: sc.ThreadID,
		CallbackIssuedNs: sc.IssuedAt.UnixNano(), CallbackExpiresAt: pgTime(sc.ExpiresAt), ScopeSha256: sc.digest(),
		Method: a.Method, Path: a.Path, BodySha256: a.BodySHA256, Kind: origin.Kind,
	})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrNotFound
	}
	return nil
}

func hostedApprovalReceipt(id pgtype.UUID, kind, status string, created, decided, expires pgtype.Timestamptz) HostedApprovalReceipt {
	return HostedApprovalReceipt{ID: pgUUIDString(id), Kind: kind, Status: status, CreatedAt: created.Time, DecidedAt: decided.Time, ExpiresAt: expires.Time}
}

func (s *PgStore) ListHostedApprovalInbox(ctx context.Context, scope HostedApprovalScope, limit, offset int) ([]HostedApprovalReceipt, error) {
	rows, err := sqlc.New().ListHostedApprovalInbox(ctx, s.pool, sqlc.ListHostedApprovalInboxParams{
		ScopeSha256: scope.digest(), PageLimit: int32(limit), PageOffset: int32(offset),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]HostedApprovalReceipt, 0, len(rows))
	for _, row := range rows {
		out = append(out, hostedApprovalReceipt(row.ID, row.Kind, row.Status, row.CreatedAt, row.DecidedAt, row.ExpiresAt))
	}
	return out, nil
}

func (s *PgStore) GetHostedApprovalInbox(ctx context.Context, scope HostedApprovalScope, id string) (HostedApprovalReceipt, error) {
	row, err := sqlc.New().GetHostedApprovalInbox(ctx, s.pool, sqlc.GetHostedApprovalInboxParams{
		ScopeSha256: scope.digest(), ApprovalID: mustPgUUID(id),
	})
	if err != nil {
		return HostedApprovalReceipt{}, mapErr(err)
	}
	return hostedApprovalReceipt(row.ID, row.Kind, row.Status, row.CreatedAt, row.DecidedAt, row.ExpiresAt), nil
}

func (s *PgStore) RegisterHostedApprovalWatch(ctx context.Context, tx pgx.Tx, scope HostedApprovalScope, id, call string, now time.Time) (string, error) {
	got, err := sqlc.New().RegisterHostedApprovalWatch(ctx, tx, sqlc.RegisterHostedApprovalWatchParams{
		ScopeSha256: scope.digest(), ApprovalID: mustPgUUID(id), CallID: call, NowAt: pgTime(now),
	})
	return got, mapErr(err)
}

func (s *PgStore) ClaimHostedApprovalWatches(ctx context.Context, now time.Time, limit int) ([]HostedApprovalNotice, error) {
	rows, err := sqlc.New().ClaimHostedApprovalWatches(ctx, s.pool, sqlc.ClaimHostedApprovalWatchesParams{
		NowAt: pgTime(now), LeaseUntil: pgTime(now.Add(45 * time.Second)), BatchLimit: int32(limit),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]HostedApprovalNotice, 0, len(rows))
	for _, r := range rows {
		out = append(out, HostedApprovalNotice{
			Scope: HostedApprovalScope{AccountID: pgUUIDString(r.AccountID), OrgID: pgUUIDString(r.OrgID), KeyID: pgUUIDString(r.KeyID),
				AppID: pgUUIDString(r.AppID), EndpointID: pgUUIDString(r.EndpointID), ThreadID: r.ThreadID,
				IssuedAt: time.Unix(0, r.CallbackIssuedNs).UTC(), ExpiresAt: r.CallbackExpiresAt.Time},
			Receipt: hostedApprovalReceipt(r.ID, r.Kind, r.NoticeStatus, r.CreatedAt, r.DecidedAt, r.ExpiresAt), CallID: r.CallID,
		})
	}
	return out, nil
}

// FinishHostedApprovalWatch closes a watch that can no longer deliver when
// tx is nil. A publishing transaction must settle the watch or roll back.
func (s *PgStore) FinishHostedApprovalWatch(ctx context.Context, tx pgx.Tx, n HostedApprovalNotice, now time.Time) error {
	var db sqlc.DBTX = s.pool
	if tx != nil {
		db = tx
	}
	rows, err := sqlc.New().FinishHostedApprovalWatch(ctx, db, sqlc.FinishHostedApprovalWatchParams{
		ApprovalID: mustPgUUID(n.Receipt.ID), CallID: n.CallID, NowAt: pgTime(now),
	})
	if err != nil {
		return mapErr(err)
	}
	if tx != nil && rows != 1 {
		return ErrConflict
	}
	return nil
}
