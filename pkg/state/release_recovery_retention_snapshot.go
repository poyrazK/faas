package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"
)

type ReleaseRecoveryRetentionSnapshotStore interface {
	SaveReleaseRecoveryRetentionSnapshot(ctx context.Context, environmentID, reviewID, cohortID, fixID string, segment, days int, snapshot json.RawMessage) (json.RawMessage, error)
}

// SaveReleaseRecoveryRetentionSnapshot keeps the first capture for each segment
// and follow-up duration. The update merges into the latest saved validation.
func (s *PgStore) SaveReleaseRecoveryRetentionSnapshot(ctx context.Context, environmentID, reviewID, cohortID, fixID string, segment, days int, snapshot json.RawMessage) (json.RawMessage, error) {
	if segment < 0 {
		return nil, ErrNotFound
	}
	var stored json.RawMessage
	slot := releaseRetentionSlot{environmentID, reviewID, cohortID, fixID, segment, days}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		stored, err = slot.lockSnapshot(ctx, tx)
		if err != nil || stored != nil {
			return err
		}
		stored, err = slot.saveSnapshot(ctx, tx, snapshot)
		return err
	})
	return stored, mapErr(err)
}

type releaseRetentionSlot struct {
	environmentID, reviewID, cohortID, fixID string
	segment, days                            int
}

func (slot releaseRetentionSlot) snapshotArgs() []any {
	return []any{uuidToPgtype(slot.environmentID), uuidToPgtype(slot.cohortID), slot.reviewID, slot.fixID, strconv.Itoa(slot.segment), strconv.Itoa(slot.days)}
}

// Scheduling and saving lock the same cohort first. The first writer can
// establish the target or save a snapshot before a target is set.
func (slot releaseRetentionSlot) lockSnapshot(ctx context.Context, tx pgx.Tx) (json.RawMessage, error) {
	var stored json.RawMessage
	err := tx.QueryRow(ctx, `SELECT source #> ARRAY['release_recovery', 'validations', $4::text, 'retention_snapshots', $5::text, $6::text]
FROM saved_account_cohorts WHERE environment_id = $1 AND id = $2 AND source #>> '{release_recovery,review_id}' = $3::text
FOR NO KEY UPDATE`, slot.snapshotArgs()...).Scan(&stored)
	return stored, err
}

func (slot releaseRetentionSlot) saveSnapshot(ctx context.Context, tx pgx.Tx, raw json.RawMessage) (json.RawMessage, error) {
	var target *ReleaseRetentionTarget
	err := tx.QueryRow(ctx, `SELECT target FROM release_recovery_retention_captures
WHERE cohort_id = $1 AND fix_activation_id = $2 AND segment_index = $3 AND follow_up_days = $4`,
		uuidToPgtype(slot.cohortID), uuidToPgtype(slot.fixID), slot.segment, slot.days).Scan(&target)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	raw, err = assessRetentionSnapshot(raw, target)
	if err != nil {
		return nil, err
	}
	var stored json.RawMessage
	err = tx.QueryRow(ctx, saveReleaseRecoveryRetentionSnapshotSQL, append(slot.snapshotArgs(), raw)...).Scan(&stored)
	return stored, err
}

func assessRetentionSnapshot(raw json.RawMessage, target *ReleaseRetentionTarget) (json.RawMessage, error) {
	if target == nil {
		return raw, nil
	}
	var evidence struct {
		Before, After struct{ Eligible, Returned int }
	}
	if err := json.Unmarshal(raw, &evidence); err != nil {
		return nil, err
	}
	assessment := target.Assess(evidence.Before.Returned, evidence.Before.Eligible, evidence.After.Returned, evidence.After.Eligible)
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, err
	}
	if snapshot == nil {
		return nil, errors.New("retention snapshot must be a JSON object")
	}
	var err error
	if snapshot["target"], err = json.Marshal(target); err != nil {
		return nil, err
	}
	if snapshot["assessment"], err = json.Marshal(assessment); err != nil {
		return nil, err
	}
	return json.Marshal(snapshot)
}

const saveReleaseRecoveryRetentionSnapshotSQL = `
UPDATE saved_account_cohorts c
SET source = jsonb_set(c.source, ARRAY['release_recovery', 'validations', $4::text, 'retention_snapshots'],
    jsonb_set(COALESCE(c.source #> ARRAY['release_recovery', 'validations', $4::text, 'retention_snapshots'], '{}'::jsonb),
        ARRAY[$5::text], jsonb_build_object($6::text, $7::jsonb) ||
        COALESCE(c.source #> ARRAY['release_recovery', 'validations', $4::text, 'retention_snapshots', $5::text], '{}'::jsonb)))
WHERE c.environment_id = $1::uuid AND c.id = $2::uuid AND c.source #>> '{release_recovery,review_id}' = $3::text
  AND c.source #> ARRAY['release_recovery', 'validations', $4::text, 'segments', 'rows', $5::text] IS NOT NULL
RETURNING c.source #> ARRAY['release_recovery', 'validations', $4::text, 'retention_snapshots', $5::text, $6::text]`

func (m *MemStore) SaveReleaseRecoveryRetentionSnapshot(_ context.Context, environmentID, reviewID, cohortID, fixID string, segment, days int, snapshot json.RawMessage) (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveReleaseRecoveryRetentionSnapshotLocked(environmentID, reviewID, cohortID, fixID, segment, days, snapshot)
}

func (m *MemStore) saveReleaseRecoveryRetentionSnapshotLocked(environmentID, reviewID, cohortID, fixID string, segment, days int, snapshot json.RawMessage) (json.RawMessage, error) {
	entry, source, link, err := m.releaseRecoveryCohortLocked(environmentID, reviewID, cohortID)
	if err != nil {
		return nil, err
	}
	var validations map[string]json.RawMessage
	if raw := link["validations"]; raw != nil {
		if err := json.Unmarshal(raw, &validations); err != nil {
			return nil, err
		}
	}
	if validations[fixID] == nil || segment < 0 {
		return nil, ErrNotFound
	}
	var validation map[string]json.RawMessage
	if err := json.Unmarshal(validations[fixID], &validation); err != nil {
		return nil, err
	}
	var segments struct{ Rows []json.RawMessage }
	if raw := validation["segments"]; raw != nil {
		if err := json.Unmarshal(raw, &segments); err != nil {
			return nil, err
		}
	}
	if segment >= len(segments.Rows) {
		return nil, ErrNotFound
	}
	snapshots := make(map[int]map[int]json.RawMessage)
	if raw := validation["retention_snapshots"]; raw != nil {
		if err := json.Unmarshal(raw, &snapshots); err != nil {
			return nil, err
		}
	}
	if stored := snapshots[segment][days]; stored != nil {
		return bytes.Clone(stored), nil
	}
	if job := m.flagEventsLocked().retentionCaptures[releaseRetentionCaptureKey{cohortID, fixID, segment, days}]; job != nil {
		snapshot, err = assessRetentionSnapshot(snapshot, job.Target)
		if err != nil {
			return nil, err
		}
	}
	if snapshots[segment] == nil {
		snapshots[segment] = make(map[int]json.RawMessage)
	}
	snapshots[segment][days] = snapshot
	if validation["retention_snapshots"], err = json.Marshal(snapshots); err != nil {
		return nil, err
	}
	if validations[fixID], err = json.Marshal(validation); err != nil {
		return nil, err
	}
	if link["validations"], err = json.Marshal(validations); err != nil {
		return nil, err
	}
	if source["release_recovery"], err = json.Marshal(link); err != nil {
		return nil, err
	}
	if entry.cohort.Source, err = json.Marshal(source); err != nil {
		return nil, err
	}
	m.flagEventsLocked().savedAccountCohorts[cohortID] = entry
	return bytes.Clone(snapshot), nil
}
