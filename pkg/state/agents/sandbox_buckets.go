package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxBucketError is a bucket a session may not name.
type SandboxBucketError struct{ App, Environment, Bucket string }

func (e *SandboxBucketError) Error() string {
	return fmt.Sprintf("app %q has no ready bucket %q in %q", e.App, e.Bucket, e.Environment)
}

// ErrSandboxBucketAttached refuses a fork by a caller who may not read
// storage, and a checkpoint or tool, of a session with a bucket.
var ErrSandboxBucketAttached = errors.New("agents: the sandbox session reads a bucket")

// insertSandboxBuckets stores the buckets a new session reads as folders,
// within the account's lock.
func (s *Store) insertSandboxBuckets(ctx context.Context, tx pgx.Tx, a SandboxAdmission, id string) error {
	for i, b := range a.Buckets {
		n, err := s.q.InsertSandboxBucketMount(ctx, tx, sqlc.InsertSandboxBucketMountParams{SessionID: id, Position: int16(i), //nolint:gosec // G115: at most SandboxBucketMountsPerSession.
			KeyPrefix: b.Prefix, MountPath: b.MountPath, IssuerKeyID: a.BucketsIssuerKeyID, IssuedByAccountSession: a.BucketsIssuerKeyID == "",
			Slug: b.App, AccountID: a.AccountID, Bucket: b.Bucket, Environment: b.Environment})
		if err != nil {
			return fmt.Errorf("grant sandbox bucket: %w", err)
		}
		if n == 0 {
			return &SandboxBucketError{App: b.App, Environment: b.Environment, Bucket: b.Bucket}
		}
	}
	return nil
}

// sandboxBuckets reads the buckets a session reads as folders.
func (s *Store) sandboxBuckets(ctx context.Context, db sqlc.DBTX, id string) ([]api.SandboxBucket, error) {
	rows, err := s.q.SandboxBucketMounts(ctx, db, id)
	if err != nil {
		return nil, fmt.Errorf("read sandbox buckets: %w", err)
	}
	var out []api.SandboxBucket
	for _, r := range rows {
		out = append(out, api.SandboxBucket{App: r.Slug, Environment: r.Scope, Bucket: r.Name, Prefix: r.KeyPrefix, MountPath: r.MountPath,
			LastError: r.LastErrorCode, LastErrorAt: optTime(r.LastErrorAt)})
	}
	return out, nil
}

// SandboxBucketMount is one bucket folder as the session's guest mounts it.
type SandboxBucketMount struct {
	Position  int
	MountPath string
}

// SandboxBucketMounts are the bucket folders a session's guest mounts. A
// bucket deleted since leaves its position out.
func (s *Store) SandboxBucketMounts(ctx context.Context, sandboxID string) ([]SandboxBucketMount, error) {
	rows, err := s.q.SandboxBucketMounts(ctx, s.pool, sandboxID)
	if err != nil {
		return nil, fmt.Errorf("read sandbox buckets: %w", err)
	}
	var out []SandboxBucketMount
	for _, r := range rows {
		out = append(out, SandboxBucketMount{Position: int(r.Position), MountPath: r.MountPath})
	}
	return out, nil
}

// copySandboxBuckets gives a fork its source's folders, granted by the caller.
func (s *Store) copySandboxBuckets(ctx context.Context, tx pgx.Tx, a SandboxForkAdmission, id string) error {
	issuer, allowed := a.BucketsIssuerKeyID, a.StorageReadAllowed
	if issuer != "" && !isUUID(issuer) {
		// A key without a stored row could never be revoked.
		issuer, allowed = "", false
	}
	n, err := s.q.CopySandboxBucketMounts(ctx, tx, sqlc.CopySandboxBucketMountsParams{ToSessionID: id, FromSessionID: a.SourceID,
		IssuerKeyID: issuer, IssuedByAccountSession: issuer == ""})
	if err != nil {
		return fmt.Errorf("grant fork buckets: %w", err)
	}
	if n > 0 && !allowed {
		return ErrSandboxBucketAttached
	}
	return nil
}

// SandboxBucketRead names a folder of the session vmmd attests on a node and
// instance.
type SandboxBucketRead struct {
	SandboxID, AccountID, NodeID, Instance string
	Position                               int
}

// AuthorizeSandboxBucketRead writes a ticket for one credential of r's folder.
// ErrNotFound means the session may not read it.
func (s *Store) AuthorizeSandboxBucketRead(ctx context.Context, r SandboxBucketRead, ticketSHA256 []byte) error {
	if !isUUID(r.SandboxID) || !isUUID(r.AccountID) || r.Position < 0 || r.Position >= api.SandboxBucketMountsPerSession {
		return ErrNotFound
	}
	if err := s.q.PruneSandboxBucketTickets(ctx, s.pool); err != nil {
		return fmt.Errorf("prune sandbox bucket tickets: %w", err)
	}
	n, err := s.q.AuthorizeSandboxBucketRead(ctx, s.pool, sqlc.AuthorizeSandboxBucketReadParams{TicketSha256: ticketSHA256,
		TtlSec: api.SandboxBucketTicketTTLSec, Position: int16(r.Position), SessionID: r.SandboxID, AccountID: r.AccountID, //nolint:gosec // G115: checked above.
		NodeID: r.NodeID, InstanceID: r.Instance})
	if err != nil {
		return fmt.Errorf("authorize sandbox bucket read: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SandboxBucketGrant is what a ticket allows: a credential to read one bucket
// under a prefix, for one instance of a session.
type SandboxBucketGrant struct {
	SandboxID, AccountID, Instance, BucketID, Bucket, KeyPrefix string
}

// RedeemSandboxBucketTicket uses up a ticket. ErrNotFound means it expired, was
// used, or never was.
func (s *Store) RedeemSandboxBucketTicket(ctx context.Context, ticketSHA256 []byte) (SandboxBucketGrant, error) {
	row, err := s.q.RedeemSandboxBucketTicket(ctx, s.pool, ticketSHA256)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxBucketGrant{}, ErrNotFound
	}
	if err != nil {
		return SandboxBucketGrant{}, fmt.Errorf("redeem sandbox bucket ticket: %w", err)
	}
	return SandboxBucketGrant{SandboxID: row.SandboxID, AccountID: row.AccountID, Instance: row.InstanceID, BucketID: row.BucketID, Bucket: row.Bucket, KeyPrefix: row.KeyPrefix}, nil
}

// SetSandboxBucketError records why a read of a session's folder failed, one
// of api.SandboxBucketError*.
func (s *Store) SetSandboxBucketError(ctx context.Context, sandboxID string, position int, code string) error {
	if !isUUID(sandboxID) {
		return ErrNotFound
	}
	if err := s.q.SetSandboxBucketError(ctx, s.pool, sqlc.SetSandboxBucketErrorParams{SessionID: sandboxID, Position: int16(position), Code: code}); err != nil { //nolint:gosec // G115: at most SandboxBucketMountsPerSession.
		return fmt.Errorf("record sandbox bucket error: %w", err)
	}
	return nil
}
