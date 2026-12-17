// adr: 20261217133700
package state

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"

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
	ReserveHostedApprovalWatch(context.Context, HostedApprovalScope, string, string) (string, error)
	ActivateHostedApprovalWatch(context.Context, HostedApprovalScope, string, string, time.Time) error
	ReleaseHostedApprovalWatch(context.Context, HostedApprovalScope, string, string) error
	ClaimHostedApprovalWatches(context.Context, time.Time, int) ([]HostedApprovalNotice, error)
	FinishHostedApprovalWatch(context.Context, HostedApprovalNotice, time.Time) error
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

func (s *PgStore) ReserveHostedApprovalWatch(ctx context.Context, scope HostedApprovalScope, id, call string) (string, error) {
	got, err := sqlc.New().ReserveHostedApprovalWatch(ctx, s.pool, sqlc.ReserveHostedApprovalWatchParams{
		ScopeSha256: scope.digest(), ApprovalID: mustPgUUID(id), CallID: call,
	})
	return got, mapErr(err)
}

func (s *PgStore) ActivateHostedApprovalWatch(ctx context.Context, scope HostedApprovalScope, id, call string, now time.Time) error {
	n, err := sqlc.New().ActivateHostedApprovalWatch(ctx, s.pool, sqlc.ActivateHostedApprovalWatchParams{
		ScopeSha256: scope.digest(), ApprovalID: mustPgUUID(id), CallID: call, NowAt: pgTime(now),
	})
	if err != nil {
		return mapErr(err)
	}
	if n != 1 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) ReleaseHostedApprovalWatch(ctx context.Context, scope HostedApprovalScope, id, call string) error {
	return mapErr(sqlc.New().ReleaseHostedApprovalWatch(ctx, s.pool, sqlc.ReleaseHostedApprovalWatchParams{
		ScopeSha256: scope.digest(), ApprovalID: mustPgUUID(id), CallID: call,
	}))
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

func (s *PgStore) FinishHostedApprovalWatch(ctx context.Context, n HostedApprovalNotice, now time.Time) error {
	return mapErr(sqlc.New().FinishHostedApprovalWatch(ctx, s.pool, sqlc.FinishHostedApprovalWatchParams{
		ApprovalID: mustPgUUID(n.Receipt.ID), CallID: n.CallID, NowAt: pgTime(now),
	}))
}
