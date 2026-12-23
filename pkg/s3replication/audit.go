package s3replication

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

const (
	auditPageSize         = 32
	auditPageTimeout      = 2 * time.Minute
	auditPreflightTimeout = 10 * time.Second
	auditProbeTimeout     = 3 * time.Second
)

// AuditPlacement exposes only the reads needed to verify destination heads.
type AuditPlacement interface {
	CheckAuditTarget(context.Context, Policy) error
	Current(context.Context, string, string, string) (Version, error)
	HasVersion(context.Context, string, string, string, string, bool) (bool, error)
}

type AuditRunner struct {
	Store     Store
	Placement AuditPlacement
}

// Start resumes the active audit or starts a new run over the recorded key range.
func (r AuditRunner) Start(ctx context.Context, policyID string) (string, error) {
	if _, err := r.Store.readAuditTarget(ctx, r.Store.Pool, policyID); err != nil {
		return "", err
	}
	id, err := workdb.New().StartReplicationAudit(ctx, r.Store.Pool, workdb.StartReplicationAuditParams{
		PolicyID: policyID, AuditID: uuid.NewString(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrPolicyUnavailable
	}
	return id, err
}

// RunPage checks at most one page. A cancellation leaves its cursor and findings
// at the last committed page. The audit ID keeps a caller on the same run.
func (r AuditRunner) RunPage(ctx context.Context, policyID, auditID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, auditPageTimeout)
	defer cancel()
	scan, err := r.Store.readAudit(ctx, policyID, auditID)
	if err != nil {
		return false, err
	}
	if scan.ObjectReplicationAudit.CompletedAt.Valid {
		return true, nil
	}
	target, err := r.Store.readAuditTarget(ctx, r.Store.Pool, policyID)
	if err != nil {
		return false, err
	}
	preflight, stopPreflight := context.WithTimeout(ctx, auditPreflightTimeout)
	err = r.Placement.CheckAuditTarget(preflight, target)
	stopPreflight()
	if err != nil {
		return false, fmt.Errorf("check replication audit destination: %w", err)
	}
	run := scan.ObjectReplicationAudit
	heads, err := workdb.New().ListReplicationAuditHeads(ctx, r.Store.Pool, workdb.ListReplicationAuditHeadsParams{
		PolicyID: policyID, AfterKey: run.CursorKey, EndKey: run.EndKey, PageSize: auditPageSize + 1,
	})
	if err != nil {
		return false, err
	}
	done := len(heads) <= auditPageSize
	heads = heads[:min(len(heads), auditPageSize)]
	page := make([]auditObservation, 0, len(heads))
	cursor := run.CursorKey
	for _, head := range heads {
		probeCtx, stop := context.WithTimeout(ctx, auditProbeTimeout)
		page = append(page, r.observe(probeCtx, target, head))
		stop()
		if err := ctx.Err(); err != nil {
			return false, err
		}
		cursor = head.ObjectKey
	}
	saved, err := r.Store.checkpointAudit(ctx, target, auditID, run.Pages, cursor, done, page)
	return saved && done, err
}

type auditObservation struct {
	Key                  string `json:"object_key"`
	SourceVersion        string `json:"source_version_id"`
	ExpectedVersion      string `json:"expected_version_id"`
	ExpectedETag         string `json:"expected_etag"`
	ExpectedDeleteMarker bool   `json:"expected_delete_marker"`
	ObservedVersion      string `json:"observed_version_id"`
	ObservedDeleteMarker bool   `json:"observed_delete_marker"`
	Code                 string `json:"code"`
}

func (r AuditRunner) observe(ctx context.Context, p Policy, head workdb.ListReplicationAuditHeadsRow) auditObservation {
	o := auditObservation{
		Key: head.ObjectKey, SourceVersion: head.SourceVersionID, ExpectedVersion: head.TargetVersionID,
		ExpectedETag: head.TargetEtag, ExpectedDeleteMarker: head.TargetEtag == "", Code: "unverified",
	}
	current, err := r.Placement.Current(ctx, p.App, p.TargetBucket, o.Key)
	if err != nil {
		return o
	}
	o.ObservedVersion, o.ObservedDeleteMarker = current.ID, current.Deleted
	if current.ID == o.ExpectedVersion && current.Deleted == o.ExpectedDeleteMarker &&
		(current.Deleted || current.ETag == o.ExpectedETag) {
		o.Code = "matched"
		return o
	}
	exists, err := r.Placement.HasVersion(ctx, p.App, p.TargetBucket, o.Key, o.ExpectedVersion, o.ExpectedDeleteMarker)
	if err != nil {
		return o
	}
	switch {
	case !exists && current.ID != o.ExpectedVersion:
		o.Code = "missing"
	case exists && current.ID != "":
		o.Code = "head_changed"
	}
	return o
}
