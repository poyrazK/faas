package state

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routingRecoveryCursor struct {
	IncidentID   string    `json:"incident_id"`
	WindowStart  time.Time `json:"window_start"`
	WindowEnd    time.Time `json:"window_end"`
	RetainedFrom time.Time `json:"retained_from"`
	BeforeAt     time.Time `json:"before_at"`
	BeforeID     int64     `json:"before_id"`
}

func encodeRoutingRecoveryCursor(evidence routingRecoveryEvidence, before time.Time, id int64) string {
	encoded, _ := json.Marshal(routingRecoveryCursor{
		IncidentID: uuidString(evidence.ID), WindowStart: evidence.windowStart, WindowEnd: evidence.end,
		RetainedFrom: evidence.start, BeforeAt: before, BeforeID: id,
	})
	return base64.RawURLEncoding.EncodeToString(encoded)
}

func resumeRoutingRecovery(evidence routingRecoveryEvidence, after string) (routingRecoveryCursor, error) {
	var cursor routingRecoveryCursor
	if after == "" {
		return cursor, nil
	}
	if len(after) > api.EventReplayPreviewCursorMaxBytes {
		return cursor, ErrReleaseEventRecoveryQuery
	}
	raw, err := base64.RawURLEncoding.DecodeString(after)
	if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.IncidentID != uuidString(evidence.ID) || cursor.BeforeID <= 0 {
		return cursor, ErrReleaseEventRecoveryQuery
	}
	if !cursor.WindowStart.Equal(evidence.windowStart) || !cursor.WindowEnd.Equal(evidence.end) {
		return cursor, ErrReleaseEventRecoveryChanged
	}
	if cursor.RetainedFrom.Before(cursor.WindowStart) || cursor.BeforeAt.Before(cursor.RetainedFrom) || !cursor.BeforeAt.Before(cursor.WindowEnd) {
		return cursor, ErrReleaseEventRecoveryQuery
	}
	return cursor, nil
}

func (e *routingRecoveryEvidence) keepRetentionFloor(floor time.Time) {
	// Keep the original lower bound when a plan change extends retention.
	// Receipts outside the earlier plan window may have already been pruned.
	if floor.After(e.start) {
		e.start = floor
	}
	if e.start.After(e.windowStart) && !slices.Contains(e.coverageReasons, "receipt_retention") {
		e.coverageReasons = append(e.coverageReasons, "receipt_retention")
	}
}

// Use the same original-receipt evidence for the page and a targeted recheck.
func readRoutingRecoveryPageCoverage(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, account pgtype.UUID,
	evidence routingRecoveryEvidence, rows []sqlc.ReadReleaseEventRoutingRecoveryReceiptsRow, unverified map[int64]bool, out *api.ReleaseEventRoutingRecoveryPreview,
) error {
	results, err := readRoutingRecoveryReceiptEvidence(ctx, q, tx, account, evidence, rows, unverified)
	if err != nil {
		return err
	}
	out.ExaminedCount = len(results)
	for _, result := range results {
		if result.Status == api.ReleaseEventRoutingReceiptUnverified {
			out.UnverifiedReceipts = append(out.UnverifiedReceipts, result)
		}
	}
	out.UnverifiedCount = len(out.UnverifiedReceipts)
	return nil
}
