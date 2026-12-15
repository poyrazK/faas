package state

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var (
	ErrReleaseAutomationChanged  = errors.New("release automation settings or candidate changed")
	ErrReleaseAutomationRollback = errors.New("production rollback is still in progress")
)

type ReleaseAutomationClaim struct {
	api.ReleaseAutomation
	AppID         string
	AfterRevision int64
	LeaseUntil    time.Time
}

type AutomaticPromotionRef struct {
	AppID, AttemptID string
}

type ReleaseAutomationStore interface {
	ReadReleaseAutomation(context.Context, string) (api.ReleaseAutomation, error)
	SetReleaseAutomation(context.Context, string, bool, int64, string) (api.ReleaseAutomation, error)
	ClaimReleaseAutomation(context.Context, time.Time, int32) ([]ReleaseAutomationClaim, error)
	CompleteReleaseAutomationCheck(context.Context, ReleaseAutomationClaim, api.ReleaseAutomation, time.Time) error
	LatestReleaseAutomationCandidate(context.Context, string) (Deployment, error)
	ClaimAutomaticPromotionProofs(context.Context, time.Time, time.Time, int32) ([]AutomaticPromotionRef, error)
}

type releaseAutomationFenceKey struct{}
type releaseAutomationFence struct {
	claim         ReleaseAutomationClaim
	id, sha       string
	configuration api.AppReleaseReview
}

// WithReleaseAutomationFence binds a worker's permission to one latest
// release and policy generation. The store rechecks it under the app lock.
func WithReleaseAutomationFence(ctx context.Context, claim ReleaseAutomationClaim, candidate Deployment, configuration api.AppReleaseReview) context.Context {
	return context.WithValue(ctx, releaseAutomationFenceKey{}, releaseAutomationFence{claim, candidate.ID, candidate.CommitSHA, configuration})
}

func releaseAutomationFenceFrom(ctx context.Context) *releaseAutomationFence {
	f, ok := ctx.Value(releaseAutomationFenceKey{}).(releaseAutomationFence)
	if !ok {
		return nil
	}
	return &f
}

func (f releaseAutomationFence) validate(policy ReleaseAutomationClaim, d Deployment, latest string, percent int, serving []string) error {
	staged := d.StagedResponsePath()
	expectedPercent := 100
	if policy.Rollout == api.ReleaseAutomationBalanced {
		expectedPercent = BalancedStagedRollout().FirstPercent
	}
	if policy.Mode != api.ReleaseAutomationEnabled || policy.Generation != f.claim.Generation || policy.Rollout != f.claim.Rollout ||
		!policy.LeaseUntil.Equal(f.claim.LeaseUntil) || !time.Now().Before(policy.LeaseUntil) ||
		!sameDeploymentID(policy.AppID, d.AppID) || !sameDeploymentID(d.ID, latest) || !sameDeploymentID(d.ID, f.id) ||
		d.CommitSHA != f.sha || normalizedDeploymentScope(d.Scope) != api.DefaultEnvScope ||
		d.Kind != DeploymentKindGitHub || staged == "" || d.Status != DeployLive || d.TrafficPercent != 0 || d.ServingEndedAt != nil ||
		int64(d.Revision) <= policy.AfterRevision || d.CanaryTotalSteps != 0 || percent != expectedPercent || len(serving) != 1 || serving[0] == "" {
		return ErrReleaseAutomationChanged
	}
	return nil
}

func releaseAutomationPolicy(row sqlc.ReleaseAutomation) ReleaseAutomationClaim {
	result := ReleaseAutomationClaim{AppID: uuidString(row.AppID), AfterRevision: row.AfterRevision, LeaseUntil: row.NextCheckAt.Time}
	result.ReleaseAutomation = api.ReleaseAutomation{
		Mode: row.Mode, Generation: row.Generation, Rollout: row.Rollout, DeploymentID: uuidString(row.DeploymentID),
		Phase: row.Phase, Blocker: row.Blocker, Message: row.Message,
	}
	return result
}

func (s *PgStore) ReadReleaseAutomation(ctx context.Context, appID string) (api.ReleaseAutomation, error) {
	row, err := sqlc.New().ReadReleaseAutomation(ctx, s.pool, mustPgUUID(appID))
	if errors.Is(err, pgx.ErrNoRows) {
		return api.ReleaseAutomation{Mode: api.ReleaseAutomationDisabled, Rollout: api.ReleaseAutomationDirect}, nil
	}
	return releaseAutomationPolicy(row).ReleaseAutomation, err
}

func releaseAutomationMode(enabled bool) string {
	if enabled {
		return api.ReleaseAutomationEnabled
	}
	return api.ReleaseAutomationDisabled
}

func releaseAutomationRollout(requested, existing string) (string, error) {
	if requested == "" {
		requested = existing
	}
	switch requested {
	case "", api.ReleaseAutomationDirect:
		return api.ReleaseAutomationDirect, nil
	case api.ReleaseAutomationBalanced:
		return requested, nil
	default:
		return "", ErrInvalidArgument
	}
}

func (s *PgStore) SetReleaseAutomation(ctx context.Context, appID string, enabled bool, generation int64, rollout string) (api.ReleaseAutomation, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return api.ReleaseAutomation{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q, id := sqlc.New(), mustPgUUID(appID)
	if _, err := q.LockReleaseAutomationApp(ctx, tx, id); err != nil {
		return api.ReleaseAutomation{}, mapErr(err)
	}
	row, err := q.LockReleaseAutomationFence(ctx, tx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return api.ReleaseAutomation{}, err
	}
	if row.Generation != generation {
		return api.ReleaseAutomation{}, ErrReleaseAutomationChanged
	}
	mode := releaseAutomationMode(enabled)
	rollout, err = releaseAutomationRollout(rollout, row.Rollout)
	if err != nil {
		return api.ReleaseAutomation{}, err
	}
	if row.Mode == mode && row.Rollout == rollout {
		return releaseAutomationPolicy(row).ReleaseAutomation, nil
	}
	if enabled {
		if pending, err := q.ReleaseAutomationRollbackPending(ctx, tx, id); err != nil || pending {
			if err != nil {
				return api.ReleaseAutomation{}, err
			}
			return api.ReleaseAutomation{}, ErrReleaseAutomationRollback
		}
	}
	saved, err := q.SaveReleaseAutomationPolicy(ctx, tx, sqlc.SaveReleaseAutomationPolicyParams{AppID: id, Mode: mode, Rollout: rollout})
	if err != nil {
		return api.ReleaseAutomation{}, err
	}
	return releaseAutomationPolicy(saved).ReleaseAutomation, tx.Commit(ctx)
}

func (s *PgStore) ClaimReleaseAutomation(ctx context.Context, lease time.Time, limit int32) ([]ReleaseAutomationClaim, error) {
	rows, err := sqlc.New().ClaimReleaseAutomation(ctx, s.pool, sqlc.ClaimReleaseAutomationParams{LeaseUntil: pgTimestamptzUTC(lease), BatchSize: limit})
	out := make([]ReleaseAutomationClaim, 0, len(rows))
	for _, row := range rows {
		out = append(out, releaseAutomationPolicy(row))
	}
	return out, err
}

func (s *PgStore) CompleteReleaseAutomationCheck(ctx context.Context, claim ReleaseAutomationClaim, result api.ReleaseAutomation, next time.Time) error {
	var deployment pgtype.UUID
	if result.DeploymentID != "" {
		deployment = mustPgUUID(result.DeploymentID)
	}
	return sqlc.New().CompleteReleaseAutomationCheck(ctx, s.pool, sqlc.CompleteReleaseAutomationCheckParams{
		AppID: mustPgUUID(claim.AppID), Generation: claim.Generation, LeaseUntil: pgTimestamptzUTC(claim.LeaseUntil),
		DeploymentID: deployment, Phase: result.Phase, Blocker: result.Blocker,
		Message: result.Message, NextAt: pgTimestamptzUTC(next),
	})
}

func (s *PgStore) LatestReleaseAutomationCandidate(ctx context.Context, app string) (Deployment, error) {
	id, err := sqlc.New().LatestReleaseAutomationCandidate(ctx, s.pool, mustPgUUID(app))
	if err != nil {
		return Deployment{}, mapErr(err)
	}
	return s.DeploymentByID(ctx, uuidString(id))
}

func (s *PgStore) ClaimAutomaticPromotionProofs(ctx context.Context, cutoff, lease time.Time, limit int32) ([]AutomaticPromotionRef, error) {
	rows, err := sqlc.New().ClaimAutomaticPromotionProofs(ctx, s.pool, sqlc.ClaimAutomaticPromotionProofsParams{
		Cutoff: pgTimestamptzUTC(cutoff), BatchSize: limit, LeaseUntil: pgTimestamptzUTC(lease),
	})
	out := make([]AutomaticPromotionRef, 0, len(rows))
	for _, row := range rows {
		out = append(out, AutomaticPromotionRef{uuidString(row.AppID), row.AttemptID})
	}
	return out, err
}

func (s *PgStore) checkReleaseAutomationFence(ctx context.Context, tx pgx.Tx, f releaseAutomationFence, id, app string, percent int, serving []string) error {
	q := sqlc.New()
	row, err := q.LockReleaseAutomationFence(ctx, tx, mustPgUUID(app))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrReleaseAutomationChanged
	}
	if err != nil {
		return err
	}
	d, err := scanDeploymentWithRootfs(tx.QueryRow(ctx, `SELECT `+deploymentSelectColumnsWithRootfs+` FROM deployments WHERE id=$1`, id))
	if err != nil {
		return err
	}
	review, err := readReleaseReview(ctx, tx, app, api.DefaultEnvScope)
	if err != nil {
		return err
	}
	if err := checkReleaseReview(f.configuration, review); err != nil {
		return err
	}
	return f.validate(releaseAutomationPolicy(row), d, review.LatestDeploymentID, percent, serving)
}

func (m *MemStore) ReadReleaseAutomation(_ context.Context, appID string) (api.ReleaseAutomation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if row, ok := m.releaseAutomation[appID]; ok {
		return row.ReleaseAutomation, nil
	}
	return api.ReleaseAutomation{Mode: api.ReleaseAutomationDisabled, Rollout: api.ReleaseAutomationDirect}, nil
}

func (m *MemStore) SetReleaseAutomation(_ context.Context, appID string, enabled bool, generation int64, rollout string) (api.ReleaseAutomation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if app, ok := m.apps[appID]; !ok || app.Status == AppDeleted {
		return api.ReleaseAutomation{}, ErrNotFound
	}
	row := m.releaseAutomation[appID]
	if row.Generation != generation {
		return api.ReleaseAutomation{}, ErrReleaseAutomationChanged
	}
	mode := releaseAutomationMode(enabled)
	rollout, err := releaseAutomationRollout(rollout, row.Rollout)
	if err != nil {
		return api.ReleaseAutomation{}, err
	}
	if row.Mode == mode && row.Rollout == rollout {
		return row.ReleaseAutomation, nil
	}
	if enabled {
		for _, r := range m.checkedRollbacks {
			if r.AppID == appID && normalizedDeploymentScope(r.Scope) == api.DefaultEnvScope && !rollbackTerminal(r) {
				return api.ReleaseAutomation{}, ErrReleaseAutomationRollback
			}
		}
	}
	var revision int
	for _, d := range m.deployments {
		if d.AppID != appID || normalizedDeploymentScope(d.Scope) != api.DefaultEnvScope {
			continue
		}
		if enabled && !m.rollbackPrepared[d.ID].IsZero() {
			return api.ReleaseAutomation{}, ErrReleaseAutomationRollback
		}
		revision = max(revision, d.Revision)
	}
	row = ReleaseAutomationClaim{AppID: appID, AfterRevision: int64(revision),
		ReleaseAutomation: api.ReleaseAutomation{Mode: mode, Generation: row.Generation + 1, Rollout: rollout}}
	if m.releaseAutomation == nil {
		m.releaseAutomation = make(map[string]ReleaseAutomationClaim)
	}
	m.releaseAutomation[appID] = row
	return row.ReleaseAutomation, nil
}

func (m *MemStore) ClaimReleaseAutomation(_ context.Context, lease time.Time, limit int32) ([]ReleaseAutomationClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ReleaseAutomationClaim
	now := time.Now()
	for _, row := range m.releaseAutomation {
		if row.Mode == api.ReleaseAutomationEnabled && !row.LeaseUntil.After(now) && m.apps[row.AppID].Status != AppDeleted {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LeaseUntil.Before(out[j].LeaseUntil) })
	if len(out) > int(limit) {
		out = out[:limit]
	}
	for i := range out {
		out[i].LeaseUntil = lease
		m.releaseAutomation[out[i].AppID] = out[i]
	}
	return out, nil
}

func (m *MemStore) CompleteReleaseAutomationCheck(_ context.Context, claim ReleaseAutomationClaim, result api.ReleaseAutomation, next time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	row := m.releaseAutomation[claim.AppID]
	if row.Mode == api.ReleaseAutomationEnabled && row.Generation == claim.Generation && row.LeaseUntil.Equal(claim.LeaseUntil) {
		row.LeaseUntil = next
		result.Mode, result.Generation, result.Rollout = row.Mode, row.Generation, row.Rollout
		row.ReleaseAutomation = result
		m.releaseAutomation[claim.AppID] = row
	}
	return nil
}

func (m *MemStore) LatestReleaseAutomationCandidate(_ context.Context, app string) (Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	review, err := m.releaseReviewLocked(app, api.DefaultEnvScope)
	if err != nil {
		return Deployment{}, err
	}
	d, ok := m.deployments[review.LatestDeploymentID]
	if !ok {
		return Deployment{}, ErrNotFound
	}
	return d, nil
}

func (m *MemStore) ClaimAutomaticPromotionProofs(_ context.Context, cutoff, lease time.Time, limit int32) ([]AutomaticPromotionRef, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var rows []api.DeploymentPromotionReceipt
	now := time.Now()
	for key, receipt := range m.deploymentPromotionReceipts {
		d := m.deployments[receipt.DeploymentID]
		if receipt.Automatic && (receipt.ServingVerification == nil || receipt.ServingVerification.Production == nil) &&
			!receipt.AcceptedAt.Before(cutoff) && !m.automaticProofLease[key].After(now) && m.apps[d.AppID].Status == AppActive && d.Status == DeployLive && d.TrafficPercent == 100 {
			rows = append(rows, receipt)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].AcceptedAt.Before(rows[j].AcceptedAt) })
	var out []AutomaticPromotionRef
	for _, row := range rows[:min(len(rows), int(limit))] {
		if m.automaticProofLease == nil {
			m.automaticProofLease = make(map[string]time.Time)
		}
		m.automaticProofLease[submissionKey(row.AppID, row.AttemptID)] = lease
		out = append(out, AutomaticPromotionRef{row.AppID, row.AttemptID})
	}
	return out, nil
}

func (m *MemStore) pauseReleaseAutomationLocked(app, scope string) {
	row := m.releaseAutomation[app]
	if normalizedDeploymentScope(scope) != api.DefaultEnvScope || row.Mode != api.ReleaseAutomationEnabled {
		return
	}
	row.Mode, row.Phase, row.Blocker, row.Message = api.ReleaseAutomationPaused, "paused", "rollback", "Production rollback paused automatic promotion."
	row.Generation++
	m.releaseAutomation[app] = row
}

var _ ReleaseAutomationStore = (*PgStore)(nil)
var _ ReleaseAutomationStore = (*MemStore)(nil)
