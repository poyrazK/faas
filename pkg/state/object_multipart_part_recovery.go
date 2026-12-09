package state

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PgStore) ListObjectMultipartPartRecovery(ctx context.Context, after string, limit int32) ([]ObjectMultipartPartRecoveryCandidate, error) {
	if after == "" {
		after = uuid.Nil.String()
	}
	if uuid.Validate(after) != nil || limit < 1 || limit > 100 {
		return nil, ErrConflict
	}
	rows, err := sqlc.New().ListObjectMultipartPartRecovery(ctx, s.pool, sqlc.ListObjectMultipartPartRecoveryParams{
		AfterID: mustPgUUID(after), BatchLimit: limit,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ObjectMultipartPartRecoveryCandidate, 0, len(rows))
	for _, row := range rows {
		id := pgUUIDString(row.ID)
		out = append(out, ObjectMultipartPartRecoveryCandidate{
			Receipt:  ObjectBucketMutation{ID: id, MultipartPartWriterID: id, Bucket: objectBucketFromSQL(row.ObjectBucket), Kind: ObjectBucketMutationRequest},
			UploadID: pgUUIDString(row.UploadID), PartNumber: row.PartNumber, AttemptID: row.TransferToken, CopyAttempt: row.CopyAttempt, UnsafeUntil: row.UnsafeUntil.Time,
		})
	}
	return out, nil
}

func (m *MemStore) ListObjectMultipartPartRecovery(ctx context.Context, after string, limit int32) ([]ObjectMultipartPartRecoveryCandidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if after != "" && uuid.Validate(after) != nil || limit < 1 || limit > 100 {
		return nil, ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return nil, err
	}
	now := m.clock()
	out := make([]ObjectMultipartPartRecoveryCandidate, 0, limit)
	for key, writer := range m.objectMultipartPartWriters {
		if !writer.dispatched || writer.settled || !writer.ownedCopy() && !writer.ownedPut() ||
			writer.receipt.ID <= after || !objectrecovery.ValidPartAttempt(key.token) {
			continue
		}
		u := m.objectMultipartUploads[key.upload]
		transfer := m.objectMultipartTransfers[key.upload][key.part]
		receipt, exists := m.objectMutations[writer.receipt.ID]
		if !exists || transfer.token != key.token || transfer.unsafeUntil.IsZero() ||
			(!writer.canProveOwnedPart() && transfer.unsafeUntil.After(now)) || u.State != ObjectMultipartActive || !u.ExpiresAt.After(now) ||
			!sameObjectMutationBucket(receipt.Bucket, m.objectBuckets[u.BucketID]) {
			continue
		}
		index, _ := slices.BinarySearchFunc(out, receipt.ID, func(c ObjectMultipartPartRecoveryCandidate, id string) int {
			return strings.Compare(c.Receipt.ID, id)
		})
		if index < int(limit) {
			if len(out) == int(limit) {
				out = out[:len(out)-1]
			}
			out = slices.Insert(out, index, ObjectMultipartPartRecoveryCandidate{
				Receipt: receipt, UploadID: key.upload, PartNumber: key.part, AttemptID: key.token, CopyAttempt: writer.ownedCopy(), UnsafeUntil: transfer.unsafeUntil,
			})
		}
	}
	return out, nil
}
