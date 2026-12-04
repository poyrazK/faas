package state

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	publishdb "github.com/onebox-faas/faas/pkg/state/responsecachepublicationdb"
)

type CacheWakeRefillTarget struct {
	AppID, DeploymentID, InstanceID, WakeID string
	RequestRuleID, RequestHost              string
}

func (s *PgStore) ClaimCacheWakeRefill(ctx context.Context, target CacheWakeRefillTarget) (api.CacheDeployPlan, []ResponseCachePublicationRoute, error) {
	app, appErr := parsePgUUID(target.AppID)
	deployment, depErr := parsePgUUID(target.DeploymentID)
	instance, instErr := parsePgUUID(target.InstanceID)
	wake, wakeErr := parsePgUUID(target.WakeID)
	if appErr != nil || depErr != nil || instErr != nil || wakeErr != nil {
		return api.CacheDeployPlan{}, nil, ErrInvalidArgument
	}
	var requestRule pgtype.UUID
	if target.RequestRuleID != "" {
		parsed, err := parsePgUUID(target.RequestRuleID)
		if err == nil {
			requestRule = parsed
		}
	}
	row, err := publishdb.New().ClaimCacheWakeRefill(ctx, s.pool, publishdb.ClaimCacheWakeRefillParams{
		AppID: app, DeploymentID: deployment, InstanceID: instance, WakeID: wake, RequestRuleID: requestRule, RequestHost: target.RequestHost,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return api.CacheDeployPlan{}, nil, nil
	}
	if err != nil {
		return api.CacheDeployPlan{}, nil, err
	}
	plan, routes, err := cacheDeployPlan(row)
	routes = slices.DeleteFunc(routes, func(route ResponseCachePublicationRoute) bool {
		id, err := parsePgUUID(route.RuleID)
		return err == nil && plan.WakeRefillControls[uuidString(id)].Paused
	})
	return plan, routes, err
}

func (s *PgStore) CacheWakeRefillCurrent(ctx context.Context, target CacheWakeRefillTarget, version time.Time, route ResponseCachePublicationRoute) (int64, bool, error) {
	app, appErr := parsePgUUID(target.AppID)
	deployment, depErr := parsePgUUID(target.DeploymentID)
	instance, instErr := parsePgUUID(target.InstanceID)
	wake, wakeErr := parsePgUUID(target.WakeID)
	rule, ruleErr := parsePgUUID(route.RuleID)
	if appErr != nil || depErr != nil || instErr != nil || wakeErr != nil || ruleErr != nil {
		return 0, false, ErrInvalidArgument
	}
	row, err := publishdb.New().CacheWakeRefillCurrent(ctx, s.pool, publishdb.CacheWakeRefillCurrentParams{
		AppID: app, DeploymentID: deployment, InstanceID: instance, WakeID: wake, RuleID: rule,
		PlanUpdatedAt: pgtypeFromTime(version), RuleUpdatedAt: pgtypeFromTime(route.RuleUpdatedAt),
	})
	return row.Revision, row.Current, err
}

func (s *PgStore) ListCacheWakeRefillDemand(ctx context.Context, appID string, ruleIDs []string) (map[string]int64, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return nil, ErrInvalidArgument
	}
	ids := make([]pgtype.UUID, 0, len(ruleIDs))
	requested := make(map[pgtype.UUID]string, len(ruleIDs))
	for _, ruleID := range ruleIDs {
		id, err := parsePgUUID(ruleID)
		if err != nil {
			return nil, ErrInvalidArgument
		}
		ids = append(ids, id)
		requested[id] = ruleID
	}
	rows, err := publishdb.New().ListCacheWakeRefillDemand(ctx, s.pool, publishdb.ListCacheWakeRefillDemandParams{AppID: app, RuleIds: ids})
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int64, len(rows))
	for _, row := range rows {
		counts[requested[row.RuleID]] = row.Wakes
	}
	return counts, nil
}

func (s *PgStore) RecordCacheWakeRefillUse(ctx context.Context, appID, ruleID, wakeID string, servedAt time.Time) (bool, error) {
	app, appErr := parsePgUUID(appID)
	rule, ruleErr := parsePgUUID(ruleID)
	wake, wakeErr := parsePgUUID(wakeID)
	if appErr != nil || ruleErr != nil || wakeErr != nil {
		return false, ErrInvalidArgument
	}
	count, err := publishdb.New().RecordCacheWakeRefillUse(ctx, s.pool, publishdb.RecordCacheWakeRefillUseParams{
		AppID: app, RuleID: rule, WakeID: wake, ServedAt: pgtypeFromTime(servedAt),
	})
	return count == 1, err
}

func (s *PgStore) RecordCacheWakeRefillCompletion(ctx context.Context, appID, ruleID, wakeID string, storedAt, freshUntil time.Time) error {
	app, appErr := parsePgUUID(appID)
	rule, ruleErr := parsePgUUID(ruleID)
	wake, wakeErr := parsePgUUID(wakeID)
	if appErr != nil || ruleErr != nil || wakeErr != nil || !freshUntil.After(storedAt) {
		return ErrInvalidArgument
	}
	return publishdb.New().RecordCacheWakeRefillCompletion(ctx, s.pool, publishdb.RecordCacheWakeRefillCompletionParams{
		AppID: app, RuleID: rule, WakeID: wake, StoredAt: pgtypeFromTime(storedAt), FreshUntil: pgtypeFromTime(freshUntil),
	})
}

func (s *PgStore) SetCacheWakeRefillPause(ctx context.Context, appID, ruleID string, paused bool) (api.CacheDeployPlan, error) {
	app, appErr := parsePgUUID(appID)
	rule, ruleErr := parsePgUUID(ruleID)
	if appErr != nil || ruleErr != nil {
		return api.CacheDeployPlan{}, ErrInvalidArgument
	}
	row, err := publishdb.New().SetCacheWakeRefillPause(ctx, s.pool, publishdb.SetCacheWakeRefillPauseParams{
		AppID: app, RuleID: rule, Paused: paused,
	})
	if err != nil {
		return api.CacheDeployPlan{}, mapErr(err)
	}
	plan, _, err := cacheDeployPlan(row)
	return plan, err
}

func (s *PgStore) ListCacheWakeRefillEvidence(ctx context.Context, appID string) (map[string]api.CacheWakeRefillEvidence, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return nil, ErrInvalidArgument
	}
	rows, err := publishdb.New().ListCacheWakeRefillEvidence(ctx, s.pool, app)
	if err != nil {
		return nil, err
	}
	evidence := make(map[string]api.CacheWakeRefillEvidence, len(rows))
	for _, row := range rows {
		evidence[uuidString(row.RuleID)] = api.CacheWakeRefillEvidence{
			Completed: row.Completed, Used: row.Used, SuggestPause: row.Completed >= 20 && row.Used <= row.Completed/10,
		}
	}
	return evidence, nil
}
