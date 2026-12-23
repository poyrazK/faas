package s3replication

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

const (
	DefaultRepairBatchLimit = 25
	MaxRepairBatchLimit     = 100
	repairBatchKeyTimeout   = 30 * time.Second
)

var ErrRepairBatchIncomplete = errors.New("repair batch incomplete")

type RepairBatchRequest struct {
	PolicyID, AuditID, Cursor string
	Limit                     int
}

func (r RepairBatchRequest) Validate() error {
	_, err := r.afterKey()
	return err
}

func (r RepairBatchRequest) cursorPrefix() string {
	return "1/" + r.PolicyID + "/" + r.AuditID + "/"
}

func (r RepairBatchRequest) afterKey() (string, error) {
	if !immutableID(r.PolicyID) || !immutableID(r.AuditID) {
		return "", errors.New("provide canonical policy and audit UUIDs for batch repair")
	}
	if err := validateRepairBatchLimit(r.Limit); err != nil {
		return "", err
	}
	key, ok := decodeRepairBatchCursor(r.Cursor, r.cursorPrefix())
	if !ok || (r.Cursor != "" && key == "") {
		return "", errors.New("invalid repair batch cursor for this policy and audit")
	}
	return key, nil
}

func validateRepairBatchLimit(limit int) error {
	if limit < 1 || limit > MaxRepairBatchLimit {
		return fmt.Errorf("repair batch limit %d is outside the range 1 to %d", limit, MaxRepairBatchLimit)
	}
	return nil
}

func decodeRepairBatchCursor(cursor, prefix string) (string, bool) {
	if cursor == "" {
		return "", true
	}
	if len(cursor) > base64.RawURLEncoding.EncodedLen(len(prefix)+1024) {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	key, scoped := strings.CutPrefix(string(raw), prefix)
	// Preserve keys that can appear in findings even if repair cannot use them.
	return key, err == nil && scoped && len(key) <= 1024 && utf8.ValidString(key) && !strings.ContainsRune(key, 0)
}

func (r RepairBatchRequest) cursorAfter(key string) string {
	if key == "" {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(r.cursorPrefix() + key))
}

type RepairBatchItem struct {
	Key                  string        `json:"key"`
	MissingTargetVersion string        `json:"missing_target_version_id,omitempty"`
	DamagedTargetVersion string        `json:"damaged_target_version_id,omitempty"`
	Disposition          string        `json:"disposition"`
	Code                 string        `json:"code,omitempty"`
	Detail               string        `json:"detail,omitempty"`
	Repair               *RepairResult `json:"repair,omitempty"`
}

type RepairBatchResult struct {
	PolicyID   string            `json:"policy_id"`
	AuditID    string            `json:"audit_id"`
	Apply      bool              `json:"apply"`
	Items      []RepairBatchItem `json:"items"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

// PlanBatch processes one page of a completed audit. Each apply commits
// independently through Plan. On interruption, the cursor stays before the
// first unresolved finding, including a repair whose commit response was lost.
func (r RepairRunner) PlanBatch(ctx context.Context, req RepairBatchRequest, apply bool) (RepairBatchResult, error) {
	after, err := req.afterKey()
	if err != nil {
		return RepairBatchResult{}, err
	}
	findings, err := r.Store.readRepairBatch(ctx, req, after)
	if err != nil {
		return RepairBatchResult{}, err
	}
	report := RepairBatchResult{
		PolicyID: req.PolicyID, AuditID: req.AuditID, Apply: apply,
		Items: make([]RepairBatchItem, 0, min(req.Limit, len(findings))),
	}
	for _, finding := range findings[:min(req.Limit, len(findings))] {
		item, err := r.planBatchItem(ctx, req, finding, apply)
		if err != nil {
			report.NextCursor = req.cursorAfter(after)
			return report, fmt.Errorf("%w at key %q: %w", ErrRepairBatchIncomplete, finding.ObjectKey, err)
		}
		report.Items = append(report.Items, item)
		after = finding.ObjectKey
	}
	if len(findings) > req.Limit {
		report.NextCursor = req.cursorAfter(after)
	}
	return report, nil
}

func (r RepairRunner) planBatchItem(ctx context.Context, req RepairBatchRequest,
	finding workdb.ListReplicationRepairFindingsRow, apply bool,
) (RepairBatchItem, error) {
	item := RepairBatchItem{Key: finding.ObjectKey, MissingTargetVersion: finding.ExpectedVersionID}
	if err := ctx.Err(); err != nil {
		return item, err
	}
	switch {
	case finding.ExpectedDeleteMarker:
		item.Disposition, item.Code, item.Detail = "skipped", "delete_marker", "repair requires a data version"
		return item, nil
	case !validKey(finding.ObjectKey):
		item.Disposition, item.Code, item.Detail = "skipped", "invalid_key", "repair does not support this object key"
		return item, nil
	}
	keyCtx, cancel := context.WithTimeout(ctx, repairBatchKeyTimeout)
	defer cancel()
	repair, err := r.Plan(keyCtx, RepairRequest{PolicyID: req.PolicyID, AuditID: req.AuditID, Key: finding.ObjectKey}, apply)
	if err != nil {
		code := repairSkipCode(err)
		if code == "" {
			return item, err
		}
		item.Disposition, item.Code, item.Detail = "skipped", code, err.Error()
		return item, nil
	}
	item.setRepair(repair)
	return item, nil
}

func (item *RepairBatchItem) setRepair(repair RepairResult) {
	item.Repair = &repair
	switch {
	case repair.enqueued:
		item.Disposition = "enqueued"
	case repair.ID != "":
		item.Disposition = "existing"
	default:
		item.Disposition = "eligible"
	}
}

func repairSkipCode(err error) string {
	switch {
	case errors.Is(err, ErrRepairKeyBusy):
		return "key_busy"
	case errors.Is(err, ErrRepairConflict):
		return "conflict"
	case errors.Is(err, ErrRepairUnavailable):
		return "stale_or_ineligible"
	case errors.Is(err, errRepairSizeLimit):
		return "size_limit"
	default:
		return ""
	}
}

func (s Store) readRepairBatch(ctx context.Context, req RepairBatchRequest, after string) ([]workdb.ListReplicationRepairFindingsRow, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	audit, err := readAudit(ctx, tx, req.PolicyID, req.AuditID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errors.New("replication audit was not found for this policy")
	}
	if err != nil {
		return nil, err
	}
	if !audit.ObjectReplicationAudit.CompletedAt.Valid {
		return nil, errors.New("batch repair requires a completed replication audit")
	}
	rows, err := workdb.New().ListReplicationRepairFindings(ctx, tx, workdb.ListReplicationRepairFindingsParams{
		AuditID: req.AuditID, AfterKey: after, PageSize: int32(req.Limit + 1),
	})
	if err != nil {
		return nil, err
	}
	return rows, tx.Commit(ctx)
}
