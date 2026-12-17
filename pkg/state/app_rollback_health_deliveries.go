package state

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const appRollbackHealthDeliveryLease = 30 * time.Second

// AppRollbackHealthDelivery carries a terminal observation from the receipt
// transaction to the timestamp-ordered retention store.
type AppRollbackHealthDelivery struct {
	ID, AccountID, AppID, DeploymentID, Source string
	Healthy                                    bool
	ObservedAt, LeaseUntil                     time.Time
}

type AppRollbackHealthDeliveryStore interface {
	ClaimAppRollbackHealth(ctx context.Context, now time.Time) (AppRollbackHealthDelivery, error)
	AcknowledgeAppRollbackHealth(ctx context.Context, delivery AppRollbackHealthDelivery) error
	ApplyAppRollbackHealthDelivery(ctx context.Context, delivery AppRollbackHealthDelivery) error
}

func enqueueAppRollbackHealth(ctx context.Context, tx sqlc.DBTX, d AppRollbackHealthDelivery) error {
	if d.ObservedAt.IsZero() {
		return nil
	}
	_, err := tx.Exec(ctx, `
	  INSERT INTO app_rollback_health_deliveries (id, account_id, app_id, deployment_id, source, healthy, observed_at)
	  VALUES ($1,$2,$3,$4,$5,$6,$7)`, uuid.New(), mustPgUUID(d.AccountID), mustPgUUID(d.AppID), mustPgUUID(d.DeploymentID),
		d.Source, d.Healthy, d.ObservedAt)
	return err
}

func (m *MemStore) enqueueAppRollbackHealthLocked(d AppRollbackHealthDelivery) {
	if d.ObservedAt.IsZero() {
		return
	}
	if m.appRollbackHealthDeliveries == nil {
		m.appRollbackHealthDeliveries = make(map[string]AppRollbackHealthDelivery)
	}
	d.ID = uuid.NewString()
	m.appRollbackHealthDeliveries[d.ID] = d
}

func (s *PgStore) ClaimAppRollbackHealth(ctx context.Context, now time.Time) (AppRollbackHealthDelivery, error) {
	var d AppRollbackHealthDelivery
	err := s.pool.QueryRow(ctx, `
	  WITH due AS (
	    SELECT id FROM app_rollback_health_deliveries WHERE available_at <= $1
	    ORDER BY available_at, id LIMIT 1 FOR UPDATE SKIP LOCKED
	  )
	  UPDATE app_rollback_health_deliveries q SET available_at = $2 FROM due WHERE q.id = due.id
	  RETURNING q.id::text,q.account_id::text,q.app_id::text,q.deployment_id::text,q.source,q.healthy,q.observed_at,q.available_at`,
		now, now.Add(appRollbackHealthDeliveryLease)).Scan(
		&d.ID, &d.AccountID, &d.AppID, &d.DeploymentID, &d.Source, &d.Healthy, &d.ObservedAt, &d.LeaseUntil,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

func (m *MemStore) ClaimAppRollbackHealth(ctx context.Context, now time.Time) (AppRollbackHealthDelivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var d AppRollbackHealthDelivery
	if err := ctx.Err(); err != nil {
		return d, err
	}
	for _, candidate := range m.appRollbackHealthDeliveries {
		if candidate.LeaseUntil.After(now) {
			continue
		}
		if d.ID == "" || candidate.LeaseUntil.Before(d.LeaseUntil) ||
			candidate.LeaseUntil.Equal(d.LeaseUntil) && candidate.ID < d.ID {
			d = candidate
		}
	}
	if d.ID == "" {
		return d, ErrNotFound
	}
	d.LeaseUntil = now.Add(appRollbackHealthDeliveryLease)
	m.appRollbackHealthDeliveries[d.ID] = d
	return d, nil
}

func (s *PgStore) AcknowledgeAppRollbackHealth(ctx context.Context, d AppRollbackHealthDelivery) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM app_rollback_health_deliveries WHERE id=$1 AND available_at=$2`, d.ID, d.LeaseUntil)
	return err
}

func (m *MemStore) AcknowledgeAppRollbackHealth(ctx context.Context, d AppRollbackHealthDelivery) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if current, ok := m.appRollbackHealthDeliveries[d.ID]; ok && current.LeaseUntil.Equal(d.LeaseUntil) {
		delete(m.appRollbackHealthDeliveries, d.ID)
	}
	return nil
}

// A queued observation was attributed before the terminal receipt committed.
// It can describe a now-superseded revision, provided its serving epoch has
// not advanced since the observation.
func (s *PgStore) ApplyAppRollbackHealthDelivery(ctx context.Context, d AppRollbackHealthDelivery) error {
	_, err := s.updateAppRollback(ctx, d.AccountID, d.AppID, d.DeploymentID, deliveredAppRollbackUpdate(d))
	return err
}

func (m *MemStore) ApplyAppRollbackHealthDelivery(ctx context.Context, d AppRollbackHealthDelivery) error {
	_, err := m.updateAppRollback(ctx, d.AccountID, d.AppID, d.DeploymentID, deliveredAppRollbackUpdate(d))
	return err
}

func deliveredAppRollbackUpdate(d AppRollbackHealthDelivery) appRollbackUpdate {
	return appRollbackUpdate{source: d.Source, healthy: d.Healthy, at: d.ObservedAt, allowSuperseded: true}
}

func databaseSwitchHealthDelivery(sw DatabaseSwitch) AppRollbackHealthDelivery {
	if sw.Phase != DatabaseSwitchCompleted || sw.Verification == nil || sw.Verification.Current == nil {
		return AppRollbackHealthDelivery{}
	}
	run := sw.Verification.Current
	return AppRollbackHealthDelivery{
		AccountID: sw.AccountID, AppID: sw.AppID, DeploymentID: sw.TargetDeploymentID, Source: "database_switch",
		Healthy: run.Status == "passed", ObservedAt: RollbackProbeEvidenceTime(run, sw.TargetDeploymentID),
	}
}

func checkedRollbackHealthDelivery(account string, op api.RollbackOperation) AppRollbackHealthDelivery {
	healthy, at := CheckedRollbackRetentionEvidence(op)
	return AppRollbackHealthDelivery{
		AccountID: account, AppID: op.AppID, DeploymentID: op.TargetDeploymentID, Source: "rollback",
		Healthy: healthy, ObservedAt: at,
	}
}

// CheckedRollbackRetentionEvidence uses the underlying observations for
// ordering. Reading delayed traffic data cannot make those requests newer.
func CheckedRollbackRetentionEvidence(op api.RollbackOperation) (healthy bool, observed time.Time) {
	if op.Verification == nil || op.Verification.Current == nil || op.LiveTraffic != nil && op.LiveTraffic.Status == "checking" {
		return false, time.Time{}
	}
	run, traffic := op.Verification.Current, op.LiveTraffic
	switch {
	case op.VerifiedProduction():
		at := RollbackProbeEvidenceTime(run, op.TargetDeploymentID)
		if traffic != nil && traffic.WindowEnd != nil && traffic.WindowEnd.Before(at) {
			at = *traffic.WindowEnd
		}
		return true, at
	case run.Status == "failed" && (run.Code == "live_traffic_violated" || run.Code == "live_latency_violated"):
		if traffic != nil && traffic.Status == "failed" && traffic.HasSettledWindows() {
			return false, *traffic.WindowEnd
		}
	case run.Status == "failed":
		return false, RollbackProbeEvidenceTime(run, op.TargetDeploymentID)
	}
	return false, time.Time{}
}

// RollbackProbeEvidenceTime requires attributed responses on every path for a pass. Use its oldest observation so
// a delayed success cannot displace a newer failure on an earlier path.
func RollbackProbeEvidenceTime(run *api.DatabaseSwitchVerificationRun, target string) time.Time {
	if run.FinishedAt == nil {
		return time.Time{}
	}
	expected := api.PromotionServingVerification{ExpectedDeploymentID: target}
	var observed time.Time
	for _, p := range run.Probes {
		attributed := expected.MatchesExpectedDeployment(p.ObservedDeploymentID) && !p.CheckedAt.IsZero() &&
			!p.CheckedAt.Before(run.StartedAt) && !p.CheckedAt.After(*run.FinishedAt)
		ok := p.HTTPStatus >= 200 && p.HTTPStatus < 300
		switch {
		case run.Status == "passed":
			if !attributed || !ok || p.Status != api.PromotionServingVerified {
				return time.Time{}
			}
			if observed.IsZero() || p.CheckedAt.Before(observed) {
				observed = p.CheckedAt
			}
		case run.Status == "failed" && run.Code == "health_http_error":
			if attributed && !ok && p.HTTPStatus >= 100 && p.HTTPStatus <= 599 &&
				p.Status == api.PromotionServingFailed && p.CheckedAt.After(observed) {
				observed = p.CheckedAt
			}
		}
	}
	return observed
}
