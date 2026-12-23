// adr: 20261217102300
package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

const PostgresExportName = "postgres-export.csv"

var ErrPostgresExportPending = errors.New("PostgreSQL export is in progress")
var ErrPostgresExportGone = errors.New("PostgreSQL export artifact is gone")

type PostgresExportRequest struct {
	Owner    EventOwner
	IssuedAt time.Time
	AppID    string
	CallID   string
	Digest   []byte
}

type PostgresExportReceipt struct {
	api.AgentArtifactReceipt
	RowCount  int  `json:"row_count"`
	Truncated bool `json:"truncated"`
}

type PostgresExport struct {
	PostgresExportReceipt
	ID        string    `json:"artifact_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ExportPostgresArtifact indexes the call before executing the query. A
// successful receipt is reusable until the artifact expires or is removed.
func (s *Store) ExportPostgresArtifact(ctx context.Context, in PostgresExportRequest, stage func(context.Context, string) (PostgresExportReceipt, error)) (PostgresExport, error) {
	id := uuid.NewString()
	prior, err := s.reservePostgresExport(ctx, in, id)
	if err != nil || prior.ID != "" {
		return prior, err
	}

	receipt, err := stage(ctx, id)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		// The original expiry bounds cleanup if the database is unavailable.
		_ = s.q.CancelPendingPostgresExport(cleanup, s.pool, eventID(id))
		return PostgresExport{}, err
	}
	return s.finishPostgresExport(ctx, in, id, receipt)
}

func (s *Store) reservePostgresExport(ctx context.Context, in PostgresExportRequest, id string) (PostgresExport, error) {
	var prior PostgresExport
	err := s.withExportRoute(ctx, in, func(tx pgx.Tx, route sqlc.AgentLockRoute) error {
		o := in.Owner
		found, err := s.q.FindPostgresExport(ctx, tx, sqlc.FindPostgresExportParams{
			EndpointID: route.EndpointID, AccountID: route.AccountID, ThreadID: o.ThreadID, ToolCallID: in.CallID,
		})
		switch {
		case err == nil:
			if found.AppID != route.AppID || found.OrgID != route.OrgID ||
				found.IssuerOrg != o.IssuerOrg || found.IssuerAccount != o.IssuerAccount || found.IssuerRevision != o.IssuerRevision ||
				!bytes.Equal(found.RequestSha256, in.Digest) {
				return ErrArtifactConflict
			}
			if found.Receipt != nil {
				if !found.Live || found.DeletedAt.Valid {
					return ErrPostgresExportGone
				}
				if json.Unmarshal(found.Receipt, &prior.PostgresExportReceipt) != nil {
					return ErrNotFound
				}
				prior.ID, prior.ExpiresAt = uuid.UUID(found.ID.Bytes).String(), found.ExpiresAt.Time.UTC()
				return nil
			}
			if found.Live && !found.DeletedAt.Valid {
				return ErrPostgresExportPending
			}
			if err := s.q.CancelPendingPostgresExport(ctx, tx, found.ID); err != nil {
				return err
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		reservation := ArtifactRequest{Owner: o, Name: PostgresExportName}
		if _, err := s.reserveArtifact(ctx, tx, route, reservation, id, 2*time.Minute); err != nil {
			return err
		}
		return s.q.InsertPostgresExport(ctx, tx, sqlc.InsertPostgresExportParams{
			ArtifactID: eventID(id), EndpointID: route.EndpointID, ThreadID: o.ThreadID, ToolCallID: in.CallID, RequestSha256: in.Digest,
		})
	})
	return prior, err
}

func (s *Store) finishPostgresExport(ctx context.Context, in PostgresExportRequest, id string, receipt PostgresExportReceipt) (PostgresExport, error) {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return PostgresExport{}, err
	}
	if _, err := decodeArtifactReceipt(raw); err != nil || receipt.RowCount < 0 {
		return PostgresExport{}, ErrNotFound
	}
	var out PostgresExport
	err = s.withExportRoute(ctx, in, func(tx pgx.Tx, _ sqlc.AgentLockRoute) error {
		clock, err := s.q.AgentLockTime(ctx, tx)
		if err != nil {
			return err
		}
		expiry := clock.Time.UTC().Add(api.AgentArtifactRetentionSeconds * time.Second)
		until, err := s.q.FinishPostgresExport(ctx, tx, sqlc.FinishPostgresExportParams{
			ArtifactID: eventID(id), NewExpiry: eventTime(expiry), Receipt: raw,
		})
		if err != nil {
			return err
		}
		out = PostgresExport{PostgresExportReceipt: receipt, ID: id, ExpiresAt: until.Time.UTC()}
		return nil
	})
	return out, err
}

func (s *Store) withExportRoute(ctx context.Context, in PostgresExportRequest, run func(pgx.Tx, sqlc.AgentLockRoute) error) error {
	err := s.locked(ctx, in.Owner.AccountID, func(tx pgx.Tx) error {
		r, err := s.q.AgentLockRoute(ctx, tx, sqlc.AgentLockRouteParams{
			EndpointID: eventID(in.Owner.EndpointID), AccountID: eventID(in.Owner.AccountID),
			ThreadID: in.Owner.ThreadID, IssuedAt: eventTime(in.IssuedAt),
		})
		if err != nil {
			return err
		}
		if r.AppID != eventID(in.AppID) {
			return ErrNotFound
		}
		return run(tx, r)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
