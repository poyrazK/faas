package state

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// FirstGitActivationStore publishes and checks the first reviewed release
// without creating a new deployment or relying on a connected client.
type FirstGitActivationStore interface {
	ActivateFirstGitProduction(context.Context, FirstGitActivationTarget, api.AppReleaseReview) (Deployment, error)
	ClaimFirstGitActivations(context.Context, int) ([]FirstGitActivation, error)
	CompleteFirstGitActivation(context.Context, FirstGitActivation, api.PromotionServingVerification) (FirstGitActivation, error)
}

type FirstGitActivationTarget struct {
	AccountID    string `json:"account_id"`
	AppID        string `json:"app_id"`
	AppSlug      string `json:"app_slug"`
	DeploymentID string `json:"deployment_id"`
	CommitSHA    string `json:"commit_sha"`
	Path         string `json:"path"`
	URL          string `json:"url"`
}

type FirstGitActivation struct {
	FirstGitActivationTarget
	Status      string                            `json:"status"`
	AcceptedAt  time.Time                         `json:"accepted_at"`
	NextCheckAt time.Time                         `json:"next_check_at"`
	Proof       *api.PromotionServingVerification `json:"proof,omitempty"`
}

type firstGitActivationKey struct{}

const firstGitActivationField = "first_git_production_activation"

func (d Deployment) FirstGitActivation() (FirstGitActivation, error) {
	var stages struct {
		Activation FirstGitActivation `json:"first_git_production_activation"`
	}
	err := json.Unmarshal(d.StageState, &stages)
	return stages.Activation, err
}

// FirstGitActivationAppReady checks the app settings required for a public
// anonymous HTTP probe. Activation preserves the app's access settings.
func FirstGitActivationAppReady(a App) bool {
	return a.Type == AppTypeApp && a.ProjectID == "" && a.PreviewOfSlug == "" && a.Status == AppActive &&
		a.Visibility == api.AppVisibilityInternal && a.AcceptsRequestInvocations() &&
		!strings.EqualFold(a.AppProtocol, api.AppProtocolGRPC) && !a.RequireAuthn &&
		(a.PublicAuthMode == "" || a.PublicAuthMode == "open") && len(a.PublicAuthIPAllowlist) == 0 &&
		a.ConsumerAuthMode != "required" && !a.MaintenanceMode
}

func (t FirstGitActivationTarget) matches(a App, d Deployment) bool {
	return a.ID == t.AppID && a.AccountID == t.AccountID && a.Slug == t.AppSlug &&
		d.ID == t.DeploymentID && d.AppID == a.ID && d.CommitSHA == t.CommitSHA &&
		d.Status == DeployLive && d.DeletedAt == nil && d.Kind == DeploymentKindGitHub && d.Scope == api.DefaultEnvScope
}

func (t FirstGitActivationTarget) accept(a App, d Deployment, hasDomain bool) (FirstGitActivation, error) {
	var stage StageState
	current, err := d.FirstGitActivation()
	if err != nil || current.Status != "" || !t.matches(a, d) || !FirstGitActivationAppReady(a) ||
		d.TrafficPercent != 0 || !d.TrafficPercentExplicit || d.ServingEndedAt != nil || d.PromotedAt != nil || hasDomain ||
		json.Unmarshal(d.StageState, &stage) != nil || !api.ValidDeploymentResponseCheckID(stage.FirstGitProductionPreviewID) {
		return FirstGitActivation{}, ErrReleaseReviewChanged
	}
	p := stage.FirstGitProductionProof
	if p == nil || !p.Verified || p.HTTPStatus < 200 || p.HTTPStatus >= 300 ||
		p.CheckedPath != t.Path || !p.Matches(a.Slug, d.CommitSHA, d.ID) {
		return FirstGitActivation{}, ErrReleaseReviewChanged
	}
	now := time.Now().UTC()
	return FirstGitActivation{FirstGitActivationTarget: t, Status: api.FirstGitActivationPending, AcceptedAt: now, NextCheckAt: now}, nil
}

func firstGitActivationContext(ctx context.Context, target FirstGitActivationTarget, review api.AppReleaseReview) (context.Context, error) {
	if !api.ValidDeploymentResponseCheckID(target.DeploymentID) || !api.ValidAppSlug(target.AppSlug) ||
		!api.ValidStagedProductionVerificationPath(target.Path) || review.AppID != target.AppID ||
		review.Scope != api.DefaultEnvScope || review.LatestDeploymentID != target.DeploymentID || len(review.ServingDeploymentIDs) != 0 {
		return ctx, ErrReleaseReviewChanged
	}
	return context.WithValue(ctx, firstGitActivationKey{}, target), nil
}

func (s *PgStore) ActivateFirstGitProduction(ctx context.Context, t FirstGitActivationTarget, review api.AppReleaseReview) (Deployment, error) {
	ctx, err := firstGitActivationContext(ctx, t, review)
	if err != nil {
		return Deployment{}, err
	}
	return retryTrafficSerialization(ctx, func() (Deployment, error) {
		return s.UpdateDeploymentTrafficReviewed(ctx, t.DeploymentID, 100, "", review)
	})
}

func (m *MemStore) ActivateFirstGitProduction(ctx context.Context, t FirstGitActivationTarget, review api.AppReleaseReview) (Deployment, error) {
	ctx, err := firstGitActivationContext(ctx, t, review)
	if err != nil {
		return Deployment{}, err
	}
	return m.UpdateDeploymentTrafficReviewed(ctx, t.DeploymentID, 100, "", review)
}

func pgFirstGitActivationDeployment(ctx context.Context, tx pgx.Tx, id string) (Deployment, error) {
	return scanDeployment(tx.QueryRow(ctx, `select `+deploymentSelectColumnsWithRootfs+` from deployments where id = $1 for update`, id))
}

func pgAcceptFirstGitActivation(ctx context.Context, tx pgx.Tx, t FirstGitActivationTarget) (FirstGitActivation, error) {
	a, err := appByIDDB(ctx, tx, t.AppID)
	if err != nil {
		return FirstGitActivation{}, err
	}
	d, err := pgFirstGitActivationDeployment(ctx, tx, t.DeploymentID)
	if err != nil {
		return FirstGitActivation{}, err
	}
	var hasDomain bool
	if err := tx.QueryRow(ctx, `select exists(select 1 from custom_domains where app_id = $1)`, a.ID).Scan(&hasDomain); err != nil {
		return FirstGitActivation{}, err
	}
	return t.accept(a, d, hasDomain)
}

func pgWriteFirstGitActivation(ctx context.Context, tx pgx.Tx, a FirstGitActivation, visibility api.AppVisibility, traffic int32) error {
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `update deployments set stage_state = jsonb_set(stage_state, '{first_git_production_activation}', $2::jsonb)
		where id = $1`, a.DeploymentID, raw); err != nil {
		return err
	}
	if visibility == "" {
		return nil
	}
	if _, err := tx.Exec(ctx, `update apps set visibility = $2 where id = $1`, a.AppID, visibility); err != nil {
		return mapErr(err)
	}
	return sqlc.New().NotifyAutomaticPromotionTraffic(ctx, tx, sqlc.NotifyAutomaticPromotionTrafficParams{
		AppID: mustPgUUID(a.AppID), DeploymentID: mustPgUUID(a.DeploymentID), TrafficPercent: traffic,
	})
}

func (m *MemStore) acceptFirstGitActivationLocked(t FirstGitActivationTarget, d Deployment) (FirstGitActivation, error) {
	for _, domain := range m.domains {
		if domain.AppID == d.AppID {
			return FirstGitActivation{}, ErrReleaseReviewChanged
		}
	}
	return t.accept(m.apps[d.AppID], d, false)
}

func stampFirstGitActivation(d *Deployment, activation FirstGitActivation) error {
	var stages map[string]json.RawMessage
	if err := json.Unmarshal(d.StageState, &stages); err != nil {
		return err
	}
	raw, err := json.Marshal(activation)
	if err != nil {
		return err
	}
	stages[firstGitActivationField] = raw
	d.StageState, err = json.Marshal(stages)
	return err
}

const firstGitActivationCheckLease = 45 * time.Second

func (s *PgStore) ClaimFirstGitActivations(ctx context.Context, limit int) ([]FirstGitActivation, error) {
	now := time.Now().UTC()
	rows, err := s.pool.Query(ctx, `
		with due as (
			select id from deployments
			where stage_state->'first_git_production_activation'->>'status' = 'pending'
			  and (stage_state->'first_git_production_activation'->>'next_check_at')::timestamptz <= $1::timestamptz
			order by stage_state->'first_git_production_activation'->>'next_check_at', id
			limit $2 for update skip locked
		)
		update deployments d set stage_state = jsonb_set(d.stage_state,
			'{first_git_production_activation,next_check_at}', to_jsonb($3::timestamptz))
		from due where due.id = d.id
		returning d.stage_state->'first_git_production_activation'`, now, limit, now.Add(firstGitActivationCheckLease))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var claims []FirstGitActivation
	for rows.Next() {
		var raw []byte
		var claim FirstGitActivation
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &claim); err != nil {
			return nil, err
		}
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}

func (m *MemStore) ClaimFirstGitActivations(_ context.Context, limit int) ([]FirstGitActivation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	var claims []FirstGitActivation
	for id, d := range m.deployments {
		if len(claims) >= limit {
			break
		}
		a, err := d.FirstGitActivation()
		if err != nil || a.Status != api.FirstGitActivationPending || a.NextCheckAt.After(now) {
			continue
		}
		a.NextCheckAt = now.Add(firstGitActivationCheckLease)
		if err := stampFirstGitActivation(&d, a); err != nil {
			return nil, err
		}
		m.putDeploymentLocked(id, d)
		claims = append(claims, a)
	}
	return claims, nil
}

func finalizeFirstGitActivation(a *FirstGitActivation, app App, d Deployment, serving []string, proof api.PromotionServingVerification) bool {
	if a.Status != api.FirstGitActivationPending || proof.Status == api.PromotionServingPending {
		return false
	}
	if !a.matches(app, d) || app.Status != AppActive || app.Visibility != api.AppVisibilityPublic ||
		len(serving) != 1 || serving[0] != d.ID || d.TrafficPercent != 100 || d.ServingEndedAt != nil {
		a.Status = api.FirstGitActivationSuperseded
		return true
	}
	exact := proof.URL == a.URL && proof.MatchesExpectedDeployment(d.ID) &&
		proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) && !proof.CheckedAt.Before(a.AcceptedAt)
	switch {
	case exact && proof.Status == api.PromotionServingVerified && proof.VerifiesExpectedDeployment():
		a.Status = api.FirstGitActivationVerified
	case exact && proof.Status == api.PromotionServingFailed && proof.HTTPStatus >= 300 && proof.HTTPStatus <= 599:
		a.Status = api.FirstGitActivationWithdrawn
	case proof.Status == api.PromotionServingUnavailable && proof.MatchesExpectedDeployment(d.ID) && !proof.CheckedAt.Before(a.AcceptedAt):
		a.Status = api.FirstGitActivationWithdrawn
	default:
		return false
	}
	a.Proof = &proof
	return true
}

func (s *PgStore) CompleteFirstGitActivation(ctx context.Context, claim FirstGitActivation, proof api.PromotionServingVerification) (FirstGitActivation, error) {
	return retryTrafficSerialization(ctx, func() (FirstGitActivation, error) {
		return s.completeFirstGitActivation(ctx, claim, proof)
	})
}

func (s *PgStore) completeFirstGitActivation(ctx context.Context, claim FirstGitActivation, proof api.PromotionServingVerification) (FirstGitActivation, error) {
	tx, err := s.beginAccountAppTrafficMutation(ctx, claim.AccountID, claim.AppID)
	if err != nil {
		return FirstGitActivation{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	d, err := pgFirstGitActivationDeployment(ctx, tx, claim.DeploymentID)
	if err != nil {
		return FirstGitActivation{}, err
	}
	a, err := d.FirstGitActivation()
	if err != nil || a.FirstGitActivationTarget != claim.FirstGitActivationTarget || !a.AcceptedAt.Equal(claim.AcceptedAt) {
		return FirstGitActivation{}, ErrReleaseReviewChanged
	}
	if a.Status != api.FirstGitActivationPending {
		return a, nil
	}
	app, err := appByIDDB(ctx, tx, d.AppID)
	if err != nil {
		return a, err
	}
	review, err := readReleaseReview(ctx, tx, d.AppID, api.DefaultEnvScope)
	if err != nil && app.Status == AppActive {
		return a, err
	}
	if !finalizeFirstGitActivation(&a, app, d, review.ServingDeploymentIDs, proof) {
		return a, nil
	}
	var visibility api.AppVisibility
	if a.Status == api.FirstGitActivationWithdrawn {
		if _, err := tx.Exec(ctx, `update deployments set traffic_percent = 0, traffic_percent_explicit = true where id = $1`, d.ID); err != nil {
			return a, mapErr(err)
		}
		visibility = api.AppVisibilityInternal
	}
	if err := pgWriteFirstGitActivation(ctx, tx, a, visibility, 0); err != nil {
		return a, err
	}
	return a, tx.Commit(ctx)
}

func (m *MemStore) CompleteFirstGitActivation(ctx context.Context, claim FirstGitActivation, proof api.PromotionServingVerification) (FirstGitActivation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.deployments[claim.DeploymentID]
	a, err := d.FirstGitActivation()
	if err != nil || a.FirstGitActivationTarget != claim.FirstGitActivationTarget || !a.AcceptedAt.Equal(claim.AcceptedAt) {
		return FirstGitActivation{}, ErrReleaseReviewChanged
	}
	app := m.apps[d.AppID]
	review, err := m.releaseReviewLocked(d.AppID, api.DefaultEnvScope)
	if err != nil && app.Status == AppActive {
		return a, err
	}
	if !finalizeFirstGitActivation(&a, app, d, review.ServingDeploymentIDs, proof) {
		return a, nil
	}
	if err := stampFirstGitActivation(&d, a); err != nil {
		return a, err
	}
	if a.Status == api.FirstGitActivationWithdrawn {
		app.Visibility = api.AppVisibilityInternal
		if err := m.validateMemAppTrafficChangeLocked(ctx, app); err != nil {
			return a, err
		}
		d.TrafficPercent, d.TrafficPercentExplicit = 0, true
		m.apps[app.ID] = app
	}
	m.putDeploymentLocked(d.ID, d)
	m.invalidateChangedLifecycleSuccessorsLocked()
	return a, nil
}
