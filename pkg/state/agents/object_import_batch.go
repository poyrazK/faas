// adr: 20261217111000
package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

const ObjectImportBatchMaxItems = 4

var (
	ErrObjectImportBatchPending = errors.New("object import batch is still staging")
	ErrObjectImportTooLarge     = errors.New("object exceeds the batch's remaining byte limit")
)

type ObjectImportBatchRequest struct {
	ArtifactRequest
	Digest []byte
	Paths  []string
}

type ObjectImportBatchItem struct {
	Index  int    `json:"index"`
	Status string `json:"status"`
	Bytes  *int64 `json:"bytes,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

type ObjectImportBatchReceipt struct {
	BatchID string                  `json:"batch_id"`
	Items   []ObjectImportBatchItem `json:"items"`
}

type objectImportBatchItem struct {
	ObjectImportBatchItem
	ActionID string `json:"action_id,omitempty"`
}

// ImportBucketObjects reserves the batch before any file is fetched. All
// staged actions and the original receipt become visible in one transaction.
func (s *Store) ImportBucketObjects(ctx context.Context, in ObjectImportBatchRequest,
	stage func(context.Context, int, string, int64) (api.AgentArtifactReceipt, error)) (ObjectImportBatchReceipt, error) {
	if len(in.Paths) == 0 || len(in.Paths) > ObjectImportBatchMaxItems {
		return ObjectImportBatchReceipt{}, ErrNotFound
	}
	id := uuid.NewString()
	var files []string
	prior, err := s.reserveObjectImportBatch(ctx, in, id, &files)
	if err != nil || prior.BatchID != "" {
		return prior, err
	}
	items := s.stageObjectImportBatch(ctx, files, stage)
	if err := ctx.Err(); err != nil {
		s.abandonObjectImportBatch(ctx, id, files)
		return ObjectImportBatchReceipt{}, err
	}
	if err := s.finishObjectImportBatch(ctx, in, id, items); err != nil {
		// A lost commit response is ambiguous. The reservation and
		// ordinary file sweep handle both committed and abandoned attempts.
		return ObjectImportBatchReceipt{}, err
	}
	s.nudgeSandboxAction(ctx, db.NotifySandboxActionCreated, in.SessionID)
	return importBatchReceipt(id, items), nil
}

func (s *Store) stageObjectImportBatch(ctx context.Context, files []string,
	stage func(context.Context, int, string, int64) (api.AgentArtifactReceipt, error)) []objectImportBatchItem {
	items := make([]objectImportBatchItem, len(files))
	remaining := int64(api.AgentArtifactMaxBytes)
	for i, file := range files {
		f := &items[i]
		f.Index, f.Status = i+1, "unavailable"
		if ctx.Err() != nil {
			continue
		}
		r, err := stage(ctx, i, file, remaining)
		switch {
		case errors.Is(err, ErrObjectImportTooLarge) || r.Bytes > remaining:
			f.Status = "byte_limit"
		case err == nil && r.Bytes >= 0 && len(r.SHA256) == 64:
			f.Status, f.ActionID, f.Bytes, f.SHA256 = "queued", file, &r.Bytes, r.SHA256
			remaining -= r.Bytes
			continue
		}
		s.abandonObjectImport(ctx, file)
	}
	return items
}

func (s *Store) reserveObjectImportBatch(ctx context.Context, in ObjectImportBatchRequest, id string, files *[]string) (ObjectImportBatchReceipt, error) {
	var prior ObjectImportBatchReceipt
	err := s.withObjectImportBatchRoute(ctx, in.ArtifactRequest, func(tx pgx.Tx, r sqlc.AgentLockRoute) error {
		f, err := s.q.FindObjectImportBatchByCall(ctx, tx, sqlc.FindObjectImportBatchByCallParams{
			AccountID: r.AccountID, EndpointID: r.EndpointID, ThreadID: in.Owner.ThreadID, ToolCallID: in.CallID,
		})
		if err == nil {
			prior, err = s.recoverObjectImportBatch(ctx, tx, in, r, f)
			if err != nil || prior.BatchID != "" {
				return err
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := s.checkArtifactSessionCapacity(ctx, tx, in.ArtifactRequest, len(in.Paths)); err != nil {
			return err
		}
		in.Name = "bucket-object"
		for range in.Paths {
			file := uuid.NewString()
			if _, err := s.reserveArtifact(ctx, tx, r, in.ArtifactRequest, file, objectImportRetention); err != nil {
				return err
			}
			*files = append(*files, file)
		}
		return s.q.InsertObjectImportBatch(ctx, tx, sqlc.InsertObjectImportBatchParams{
			ID: eventID(id), AccountID: r.AccountID, InboxAppID: r.AppID, OrgID: r.OrgID, EndpointID: r.EndpointID,
			ThreadID: in.Owner.ThreadID, IssuerOrg: in.Owner.IssuerOrg, IssuerAccount: in.Owner.IssuerAccount,
			IssuerRevision: in.Owner.IssuerRevision, ToolCallID: in.CallID, RequestSha256: in.Digest, SessionID: eventID(in.SessionID),
		})
	})
	return prior, err
}

func (s *Store) recoverObjectImportBatch(ctx context.Context, tx pgx.Tx, in ObjectImportBatchRequest, r sqlc.AgentLockRoute, f sqlc.AgentObjectImportBatch) (ObjectImportBatchReceipt, error) {
	o := in.Owner
	if f.InboxAppID != r.AppID || f.OrgID != r.OrgID || f.SessionID != eventID(in.SessionID) ||
		f.IssuerOrg != o.IssuerOrg || f.IssuerAccount != o.IssuerAccount || f.IssuerRevision != o.IssuerRevision ||
		!bytes.Equal(f.RequestSha256, in.Digest) {
		return ObjectImportBatchReceipt{}, ErrArtifactConflict
	}
	now, err := s.q.AgentLockTime(ctx, tx)
	if err != nil {
		return ObjectImportBatchReceipt{}, err
	}
	if f.Items != nil {
		if !now.Time.Before(f.ExpiresAt.Time) {
			return ObjectImportBatchReceipt{}, ErrNotFound
		}
		items, err := decodeObjectImportBatch(f.Items)
		return importBatchReceipt(uuid.UUID(f.ID.Bytes).String(), items), err
	}
	if now.Time.Before(f.ExpiresAt.Time) {
		return ObjectImportBatchReceipt{}, ErrObjectImportBatchPending
	}
	return ObjectImportBatchReceipt{}, s.q.AbandonObjectImportBatch(ctx, tx, f.ID)
}

func (s *Store) finishObjectImportBatch(ctx context.Context, in ObjectImportBatchRequest, id string, items []objectImportBatchItem) error {
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return s.withObjectImportBatchRoute(ctx, in.ArtifactRequest, func(tx pgx.Tx, r sqlc.AgentLockRoute) error {
		n := 0
		for _, f := range items {
			if f.ActionID != "" {
				n++
			}
		}
		if err := s.checkArtifactSessionCapacity(ctx, tx, in.ArtifactRequest, n); err != nil {
			return err
		}
		changed, err := s.q.CompleteObjectImportBatch(ctx, tx, sqlc.CompleteObjectImportBatchParams{ID: eventID(id), Items: raw})
		if err != nil {
			return err
		}
		if changed != 1 {
			return ErrNotFound
		}
		for i, f := range items {
			if f.ActionID == "" {
				continue
			}
			if err := s.queueObjectImportBatchItem(ctx, tx, r, in.ArtifactRequest, in.Paths[i], f); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) queueObjectImportBatchItem(ctx context.Context, tx pgx.Tx, r sqlc.AgentLockRoute, in ArtifactRequest, path string, f objectImportBatchItem) error {
	live, err := s.q.LiveObjectImportReservation(ctx, tx, sqlc.LiveObjectImportReservationParams{
		ID: eventID(f.ActionID), AccountID: r.AccountID, AppID: r.AppID, OrgID: r.OrgID,
	})
	if err != nil {
		return err
	}
	if !live {
		return ErrNotFound
	}
	in.CallID = "object-import:" + f.ActionID
	args := SandboxActionArgs{Exec: &api.SandboxExecAction{Path: path}, Key: f.ActionID,
		Text: f.SHA256, ArtifactAccessID: ObjectImportAccess}
	if err := s.insertArtifactAction(ctx, tx, in, f.ActionID, api.SandboxExecActionArtifactImport, args); err != nil {
		return err
	}
	// The batch receipt is polled, so its internal actions have no callbacks.
	return s.q.MarkSandboxActionDelivered(ctx, tx, f.ActionID)
}

func (s *Store) withObjectImportBatchRoute(ctx context.Context, in ArtifactRequest, fn func(pgx.Tx, sqlc.AgentLockRoute) error) error {
	err := s.locked(ctx, in.Owner.AccountID, func(tx pgx.Tx) error {
		o := in.Owner
		r, err := s.q.AgentLockRoute(ctx, tx, sqlc.AgentLockRouteParams{
			EndpointID: eventID(o.EndpointID), AccountID: eventID(o.AccountID), ThreadID: o.ThreadID, IssuedAt: eventTime(in.IssuedAt),
		})
		if err != nil {
			return err
		}
		return fn(tx, r)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (s *Store) abandonObjectImportBatch(ctx context.Context, id string, files []string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	_ = s.q.AbandonObjectImportBatch(cleanup, s.pool, eventID(id))
	for _, file := range files {
		_ = s.q.AbandonObjectImportReservation(cleanup, s.pool, eventID(file))
	}
}

// ObjectImportBatchStatus is scoped to the original thread and credential.
func (s *Store) ObjectImportBatchStatus(ctx context.Context, o EventOwner, issuedAt time.Time, id string) (ObjectImportBatchReceipt, error) {
	f, err := s.q.ObjectImportBatchForThread(ctx, s.pool, sqlc.ObjectImportBatchForThreadParams{
		BatchID: eventID(id), AccountID: eventID(o.AccountID), EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID,
		IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision, IssuedAt: eventTime(issuedAt),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ObjectImportBatchReceipt{}, ErrNotFound
	}
	if err != nil {
		return ObjectImportBatchReceipt{}, err
	}
	items, err := decodeObjectImportBatch(f.Items)
	if err != nil {
		return ObjectImportBatchReceipt{}, err
	}
	err = s.updateImportBatchItems(ctx, o, f.SessionID, items)
	return importBatchReceipt(id, items), err
}

func (s *Store) updateImportBatchItems(ctx context.Context, o EventOwner, sessionID pgtype.UUID, items []objectImportBatchItem) error {
	ids := make([]pgtype.UUID, 0, len(items))
	for _, f := range items {
		if f.ActionID != "" {
			ids = append(ids, eventID(f.ActionID))
		}
	}
	actions, err := s.q.ObjectImportBatchActions(ctx, s.pool, sqlc.ObjectImportBatchActionsParams{
		ActionIds: ids, SessionID: sessionID, AccountID: eventID(o.AccountID),
		EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID,
	})
	if err != nil {
		return err
	}
	byID := make(map[pgtype.UUID]sqlc.ObjectImportBatchActionsRow, len(actions))
	for _, a := range actions {
		byID[a.ID] = a
	}
	for i := range items {
		f := &items[i]
		if f.ActionID == "" {
			continue
		}
		a, ok := byID[eventID(f.ActionID)]
		switch {
		case !ok:
			f.Status = "unavailable"
		case a.State == SandboxActionPending:
			f.Status = "queued"
		case a.State == SandboxActionRunning:
			f.Status = "running"
		case a.State == SandboxActionDone && a.ExitCode.Valid && a.ExitCode.Int32 == 0 && importBatchReceiptMatches(*f, a.Output):
			f.Status = "imported"
		default:
			f.Status = "failed"
		}
	}
	return nil
}

func importBatchReceiptMatches(f objectImportBatchItem, raw []byte) bool {
	r, err := decodeArtifactReceipt(raw)
	return err == nil && f.Bytes != nil && r.Bytes == *f.Bytes && r.SHA256 == f.SHA256
}

func decodeObjectImportBatch(raw []byte) ([]objectImportBatchItem, error) {
	var items []objectImportBatchItem
	if json.Unmarshal(raw, &items) != nil || len(items) == 0 || len(items) > ObjectImportBatchMaxItems {
		return nil, ErrNotFound
	}
	return items, nil
}

func importBatchReceipt(id string, items []objectImportBatchItem) ObjectImportBatchReceipt {
	out := ObjectImportBatchReceipt{BatchID: id, Items: make([]ObjectImportBatchItem, len(items))}
	for i := range items {
		out.Items[i] = items[i].ObjectImportBatchItem
	}
	return out
}
