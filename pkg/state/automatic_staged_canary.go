package state

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/api/canary"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const automaticStagedCanaryKey = "automatic_staged_canary"

func BalancedStagedRollout() ScheduledReleaseLadder {
	preset, _ := canary.LookupPreset(api.ReleaseAutomationBalanced)
	first, _ := preset.StageAt(0)
	return ScheduledReleaseLadder{Preset: preset.Name, TotalSteps: preset.TotalSteps(), FirstPercent: first.Percent}
}

// AutomaticPromotionAttemptID is stable across APID and worker restarts.
func AutomaticPromotionAttemptID(deploymentID string) (string, error) {
	id, err := uuid.Parse(deploymentID)
	if err != nil {
		return "", ErrInvalidArgument
	}
	digest := sha256.Sum256(append([]byte("gregale/automatic-production-promotion/v1:"), id[:]...))
	return hex.EncodeToString(digest[:16]), nil
}

type automaticStagedCanary struct {
	AttemptID     string `json:"attempt_id"`
	RequestHash   string `json:"request_hash"`
	PredecessorID string `json:"predecessor_id"`
}

func newAutomaticStagedCanary(id, predecessor string) (automaticStagedCanary, error) {
	attempt, err := AutomaticPromotionAttemptID(id)
	if err != nil {
		return automaticStagedCanary{}, err
	}
	hash, err := api.DeploymentPromotionRequestHash(id, api.UpdateDeploymentTrafficRequest{
		TrafficPercent: 100, ExpectedServingDeploymentID: &predecessor,
	})
	return automaticStagedCanary{AttemptID: attempt, RequestHash: hash, PredecessorID: predecessor}, err
}

func (d Deployment) automaticStagedCanary() *automaticStagedCanary {
	var stage struct {
		Marker *automaticStagedCanary `json:"automatic_staged_canary"`
	}
	if json.Unmarshal(d.StageState, &stage) != nil {
		return nil
	}
	return stage.Marker
}

func (d Deployment) IsAutomaticStagedCanary() bool {
	return d.automaticStagedCanary() != nil
}

func (f *releaseAutomationFence) startsCanary() bool {
	return f != nil && f.claim.Rollout == api.ReleaseAutomationBalanced
}

// The lease is locked before app or deployment rows, as in AdvanceCanary
// and stale-worker recovery. Check its expiry after acquiring those locks.
func lockAutomaticStagedCanaryLease(ctx context.Context, tx pgx.Tx) (time.Time, error) {
	var expiresAt time.Time
	err := tx.QueryRow(ctx, `select expires_at from safe_release_worker_lease where singleton = true for update`).Scan(&expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, ErrSafeReleaseLeaseUnavailable
	}
	return expiresAt, err
}

func stampAutomaticStagedCanary(ctx context.Context, tx pgx.Tx, app, id, predecessor string, expiresAt time.Time) error {
	q := sqlc.New()
	now, err := q.RouteHealthClock(ctx, tx)
	if err != nil {
		return err
	}
	if !expiresAt.After(now.Time) {
		return ErrSafeReleaseLeaseUnavailable
	}
	marker, err := newAutomaticStagedCanary(id, predecessor)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	ladder := BalancedStagedRollout()
	if err := q.StampScheduledCanaryStart(ctx, tx, sqlc.StampScheduledCanaryStartParams{
		ID: mustPgUUID(id), CanaryPreset: ladder.Preset, CanaryTotalSteps: int32(ladder.TotalSteps), Now: now,
	}); err != nil {
		return err
	}
	if err := q.SaveAutomaticStagedCanaryMarker(ctx, tx, sqlc.SaveAutomaticStagedCanaryMarkerParams{ID: mustPgUUID(id), Marker: raw}); err != nil {
		return err
	}
	return q.NotifyAutomaticPromotionTraffic(ctx, tx, sqlc.NotifyAutomaticPromotionTrafficParams{
		AppID: mustPgUUID(app), DeploymentID: mustPgUUID(id), TrafficPercent: int32(ladder.FirstPercent),
	})
}

func (m *MemStore) stampAutomaticStagedCanaryLocked(d *Deployment, predecessor string) error {
	now := time.Now().UTC()
	if !m.safeReleaseWorkerLeaseUntil.After(now) {
		return ErrSafeReleaseLeaseUnavailable
	}
	marker, err := newAutomaticStagedCanary(d.ID, predecessor)
	if err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(d.StageState, &fields); err != nil {
		return err
	}
	fields[automaticStagedCanaryKey], err = json.Marshal(marker)
	if err != nil {
		return err
	}
	d.StageState, err = json.Marshal(fields)
	if err != nil {
		return err
	}
	applyScheduledStart(d, ScheduledReleaseStart{Ladder: BalancedStagedRollout(), Now: now})
	return nil
}

// Mirror the completion trigger used by PgStore, regardless of which
// existing canary transition performs the completion or recovery.
func (m *MemStore) settleAutomaticStagedCanaryLocked(previous, next Deployment) {
	if previous.CanaryPreset != api.ReleaseAutomationBalanced || previous.CanaryTotalSteps == 0 ||
		(previous.RolloutState != "pending" && previous.RolloutState != "rolling_out") {
		return
	}
	marker := previous.automaticStagedCanary()
	if marker == nil {
		return
	}
	switch {
	case next.RolloutState == "complete" && next.Status == DeployLive && next.TrafficPercent == 100:
		if m.deploymentPromotionReceipts == nil {
			m.deploymentPromotionReceipts = map[string]api.DeploymentPromotionReceipt{}
		}
		key := submissionKey(next.AppID, marker.AttemptID)
		if _, found := m.deploymentPromotionReceipts[key]; !found {
			m.deploymentPromotionReceipts[key] = api.DeploymentPromotionReceipt{
				AppID: next.AppID, DeploymentID: next.ID, Scope: api.DefaultEnvScope, Automatic: true,
				AttemptID: marker.AttemptID, RequestHash: marker.RequestHash,
				ExpectedServingDeploymentID: marker.PredecessorID, AcceptedAt: time.Now().UTC(),
			}
		}
	case next.RolloutState == "aborted":
		row := m.releaseAutomation[next.AppID]
		if row.Mode == api.ReleaseAutomationEnabled {
			row.Generation++
			row.Mode, row.Phase, row.Blocker = api.ReleaseAutomationPaused, "aborted", "canary_aborted"
			row.DeploymentID = next.ID
			row.Message = "The staged canary was aborted. Automatic promotion is paused."
			m.releaseAutomation[next.AppID] = row
		}
	}
}
