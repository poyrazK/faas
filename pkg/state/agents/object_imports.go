// adr: 20261217094200
package agents

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

const ObjectImportAccess = "object-import"

const objectImportRetention = 15 * time.Minute

// ImportBucketObject reserves a cleanup record before doing file I/O. The
// reserved file is visible only to its sandbox action, after that action commits.
func (s *Store) ImportBucketObject(ctx context.Context, in ArtifactRequest, stage func(context.Context, string) (api.AgentArtifactReceipt, error)) error {
	in.Operation, in.Name = "object_import", "bucket-object"
	id := uuid.NewString()
	replay, err := s.admitObjectImport(ctx, in, func(tx pgx.Tx, route sqlc.AgentLockRoute) error {
		_, err := s.reserveArtifact(ctx, tx, route, in, id, objectImportRetention)
		return err
	})
	if err != nil || replay {
		return err
	}

	receipt, err := stage(ctx, id)
	if err != nil {
		s.abandonObjectImport(ctx, id)
		return err
	}
	if receipt.Bytes < 0 || receipt.Bytes > api.AgentArtifactMaxBytes || len(receipt.SHA256) != 64 {
		s.abandonObjectImport(ctx, id)
		return ErrNotFound
	}
	replay, err = s.admitObjectImport(ctx, in, func(tx pgx.Tx, route sqlc.AgentLockRoute) error {
		live, err := s.q.LiveObjectImportReservation(ctx, tx, sqlc.LiveObjectImportReservationParams{
			ID: eventID(id), AccountID: route.AccountID, AppID: route.AppID, OrgID: route.OrgID,
		})
		if err != nil {
			return err
		}
		if !live {
			return ErrNotFound
		}
		args := SandboxActionArgs{Exec: &api.SandboxExecAction{Path: in.Path}, Key: id, Text: receipt.SHA256,
			ArtifactAccessID: ObjectImportAccess, ObjectImportHash: in.ID}
		return s.insertArtifactAction(ctx, tx, in, id, api.SandboxExecActionArtifactImport, args)
	})
	if replay {
		s.abandonObjectImport(ctx, id)
	}
	if err == nil {
		s.nudgeSandboxAction(ctx, db.NotifySandboxActionCreated, in.SessionID)
	}
	return err
}

func (s *Store) abandonObjectImport(ctx context.Context, id string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	// The original expiry still bounds cleanup if the database is unavailable.
	_ = s.q.AbandonObjectImportReservation(cleanup, s.pool, eventID(id))
}

func (s *Store) admitObjectImport(ctx context.Context, in ArtifactRequest, admit func(pgx.Tx, sqlc.AgentLockRoute) error) (bool, error) {
	var replay bool
	o := in.Owner
	err := s.locked(ctx, o.AccountID, func(tx pgx.Tx) error {
		route, err := s.q.AgentLockRoute(ctx, tx, sqlc.AgentLockRouteParams{
			EndpointID: eventID(o.EndpointID), AccountID: eventID(o.AccountID),
			ThreadID: o.ThreadID, IssuedAt: eventTime(in.IssuedAt),
		})
		if err != nil {
			return err
		}
		replay, err = s.artifactReplay(ctx, tx, in)
		if replay || err != nil {
			return err
		}
		if err := s.checkArtifactSession(ctx, tx, in); err != nil {
			return err
		}
		return admit(tx, route)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	return replay, err
}
