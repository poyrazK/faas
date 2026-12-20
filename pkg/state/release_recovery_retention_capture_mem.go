package state

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

type releaseRetentionCaptureKey struct {
	cohortID, activation string
	segment, days        int
}

type memReleaseRetentionCapture struct {
	key releaseRetentionCaptureKey
	ReleaseRetentionCapture
	checkAt, leaseUntil time.Time
}

func captureKey(cohortID string, capture ReleaseRetentionCapture) releaseRetentionCaptureKey {
	return releaseRetentionCaptureKey{cohortID, capture.ActivationID, capture.Segment, capture.Days}
}

func cloneRetentionCapture(capture ReleaseRetentionCapture) ReleaseRetentionCapture {
	if capture.Target != nil {
		target := *capture.Target
		capture.Target = &target
	}
	return capture
}

func (m *MemStore) ListReleaseRetentionCaptures(_ context.Context, environmentID, reviewID, cohortID string) ([]ReleaseRetentionCapture, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, _, _, err := m.releaseRecoveryCohortLocked(environmentID, reviewID, cohortID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	var captures []ReleaseRetentionCapture
	for key, job := range m.flagEventsLocked().retentionCaptures {
		if key.cohortID == cohortID {
			captures = append(captures, cloneRetentionCapture(job.ReleaseRetentionCapture))
		}
	}
	slices.SortFunc(captures, func(a, b ReleaseRetentionCapture) int {
		return cmp.Or(cmp.Compare(a.ActivationID, b.ActivationID), cmp.Compare(a.Segment, b.Segment), cmp.Compare(a.Days, b.Days))
	})
	return captures, nil
}

func (m *MemStore) ScheduleReleaseRetentionCapture(_ context.Context, environmentID, reviewID, cohortID string, capture ReleaseRetentionCapture) (ReleaseRetentionCapture, error) {
	if capture.Target != nil {
		if err := capture.Target.Validate(); err != nil {
			return ReleaseRetentionCapture{}, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, _, link, err := m.releaseRecoveryCohortLocked(environmentID, reviewID, cohortID)
	if err != nil {
		return ReleaseRetentionCapture{}, err
	}
	key := captureKey(cohortID, capture)
	events := m.flagEventsLocked()
	var validations map[string]struct {
		Segments  struct{ Rows []json.RawMessage }
		Snapshots map[int]map[int]json.RawMessage `json:"retention_snapshots"`
	}
	if raw := link["validations"]; raw != nil {
		if err := json.Unmarshal(raw, &validations); err != nil {
			return ReleaseRetentionCapture{}, err
		}
	}
	if capture.Segment < 0 || capture.Segment >= len(validations[capture.ActivationID].Segments.Rows) {
		return ReleaseRetentionCapture{}, ErrNotFound
	}
	if stored := validations[capture.ActivationID].Snapshots[capture.Segment][capture.Days]; stored != nil {
		return capture.readyFromSnapshot(stored)
	}
	if job := events.retentionCaptures[key]; job != nil {
		return cloneRetentionCapture(job.ReleaseRetentionCapture), nil
	}
	capture.Status, capture.Reason = ReleaseRetentionScheduled, ""
	if events.retentionCaptures == nil {
		events.retentionCaptures = make(map[releaseRetentionCaptureKey]*memReleaseRetentionCapture)
	}
	events.retentionCaptures[key] = &memReleaseRetentionCapture{key: key, ReleaseRetentionCapture: cloneRetentionCapture(capture), checkAt: capture.ReadyAt}
	return capture, nil
}

func (m *MemStore) ClaimReleaseRetentionCaptures(_ context.Context, now, leaseUntil time.Time, limit int) ([]ReleaseRetentionCaptureClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	events := m.flagEventsLocked()
	var due []*memReleaseRetentionCapture
	for _, job := range events.retentionCaptures {
		if job.Status == ReleaseRetentionScheduled && !job.checkAt.After(now) && !job.leaseUntil.After(now) {
			due = append(due, job)
		}
	}
	slices.SortFunc(due, func(a, b *memReleaseRetentionCapture) int {
		return cmp.Or(a.checkAt.Compare(b.checkAt), cmp.Compare(a.key.cohortID, b.key.cohortID),
			cmp.Compare(a.ActivationID, b.ActivationID), cmp.Compare(a.Segment, b.Segment), cmp.Compare(a.Days, b.Days))
	})
	var claims []ReleaseRetentionCaptureClaim
	for _, job := range due[:min(len(due), limit)] {
		cohort := events.savedAccountCohorts[job.key.cohortID].cohort
		env, ok := m.projectEnvironments[cohort.EnvironmentID]
		if !ok {
			continue
		}
		var source struct {
			Recovery struct {
				ReviewID string `json:"review_id"`
			} `json:"release_recovery"`
		}
		if err := json.Unmarshal(cohort.Source, &source); err != nil {
			return nil, err
		}
		cohort.Source = bytes.Clone(cohort.Source)
		job.leaseUntil = leaseUntil
		claims = append(claims, ReleaseRetentionCaptureClaim{
			ReleaseRecoveryCloseoutClaim: ReleaseRecoveryCloseoutClaim{
				Cohort: cohort, ReviewID: source.Recovery.ReviewID, FixID: job.ActivationID,
				AccountID: env.AccountID, ProjectID: env.ProjectID, EnvironmentSlug: env.Slug,
				Plan: string(m.accounts[env.AccountID].Plan), LeaseUntil: leaseUntil,
			},
			Capture: cloneRetentionCapture(job.ReleaseRetentionCapture),
		})
	}
	return claims, nil
}

func (m *MemStore) activeReleaseRetentionCaptureLocked(claim ReleaseRetentionCaptureClaim, now time.Time) *memReleaseRetentionCapture {
	job := m.flagEventsLocked().retentionCaptures[captureKey(claim.Cohort.ID, claim.Capture)]
	if job == nil || job.Status != ReleaseRetentionScheduled || !job.leaseUntil.Equal(claim.LeaseUntil) || !job.leaseUntil.After(now) {
		return nil
	}
	return job
}

func (m *MemStore) DeferReleaseRetentionCapture(_ context.Context, claim ReleaseRetentionCaptureClaim, now, next, readyAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if job := m.activeReleaseRetentionCaptureLocked(claim, now); job != nil {
		job.leaseUntil, job.checkAt, job.ReadyAt = time.Time{}, next, readyAt
	}
	return nil
}

func (m *MemStore) FinishReleaseRetentionCapture(_ context.Context, claim ReleaseRetentionCaptureClaim, now time.Time, snapshot json.RawMessage, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	job := m.activeReleaseRetentionCaptureLocked(claim, now)
	if job == nil {
		return nil
	}
	if snapshot != nil {
		if _, err := m.saveReleaseRecoveryRetentionSnapshotLocked(claim.Cohort.EnvironmentID, claim.ReviewID, claim.Cohort.ID,
			claim.FixID, claim.Capture.Segment, claim.Capture.Days, snapshot); err != nil {
			return err
		}
	}
	job.leaseUntil, job.checkAt = time.Time{}, time.Time{}
	job.Status, job.Reason = ReleaseRetentionReady, reason
	if reason != "" {
		job.Status = ReleaseRetentionUnavailable
	}
	return nil
}
