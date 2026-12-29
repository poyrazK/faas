package state

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func alertPgUUID(id string) (pgtype.UUID, error) {
	if id == "" {
		return pgtype.UUID{}, nil
	}
	parsed, err := uuid.Parse(id)
	if err != nil {
		return pgtype.UUID{}, ErrInvalidArgument
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, nil
}
func alertOptionalText[T ~string](p *T) pgtype.Text {
	if p == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: string(*p), Valid: true}
}
func alertOptionalBool(p *bool) pgtype.Bool {
	if p == nil {
		return pgtype.Bool{}
	}
	return pgtype.Bool{Bool: *p, Valid: true}
}
func alertOptionalFloat(p *float64) pgtype.Float8 {
	if p == nil {
		return pgtype.Float8{}
	}
	return pgtype.Float8{Float64: *p, Valid: true}
}
func alertOptionalInt(p *int) pgtype.Int4 {
	if p == nil {
		return pgtype.Int4{}
	}
	n := *p
	if n < math.MinInt32 || n > math.MaxInt32 {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(n), Valid: true}
}
func customerAlertRule(row sqlc.AlertRule) AlertRule {
	r := AlertRule{MCPReadinessScope: row.McpReadinessScope, MCPMinCalls: int(row.McpMinCalls), MCPForMinutes: int(row.McpForMinutes), ID: uuid.UUID(row.ID.Bytes).String(), AccountID: uuid.UUID(row.AccountID.Bytes).String(), Name: row.Name, Enabled: row.Enabled, Metric: AlertMetric(row.Metric), Comparison: AlertComparison(row.Comparison), Threshold: row.Threshold, WindowSpec: AlertWindowSpec(row.WindowSpec), Action: AlertAction(row.Action), WebhookURL: row.WebhookUrl, WebhookSecretSealed: row.WebhookSecretSealed, CooldownMinutes: int(row.CooldownMinutes), PostDeployRollbackWindowSeconds: int(row.PostDeployRollbackWindowSeconds), State: AlertState(row.State), CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time, LastFiredAt: row.LastFiredAt.Time, LastEvaluatedAt: row.LastEvaluatedAt.Time, FailureSource: AlertFailureSource(row.FailureSource.String), CustomMetricName: row.CustomMetricName.String, LogQuery: row.LogQuery.String, NotifyResolved: row.NotifyResolved}
	r.CustomMetricLabels = customMetricLabelsFromJSON(row.CustomMetricLabels)
	r.anomalyCheckedAt = row.AnomalyCheckedAt.Time
	if row.AnomalyEpisodeChannels.Valid {
		r.anomalyEpisodeChannels = new(row.AnomalyEpisodeChannels.Bool)
	}
	r.ObserveOnly = row.ObserveOnly
	r.EnvironmentScope = row.EnvironmentScope
	if row.EnvironmentScopeID.Valid {
		r.EnvironmentScopeID = uuid.UUID(row.EnvironmentScopeID.Bytes).String()
	}
	r.RecoveryConfirmationChecks = int(row.RecoveryConfirmationChecks)
	r.Enabled = row.Enabled || row.ObservationEnabled
	r.observationStartedAt, r.observationEndedAt = row.ObservationStartedAt.Time, row.ObservationEndedAt.Time
	r.observationIntervalSeconds = row.ObservationIntervalSeconds
	r.observationScheduleAt = row.ObservationScheduleAt.Time
	if len(row.ObservedIncidents) > 0 {
		_ = json.Unmarshal(row.ObservedIncidents, &r.ObservedIncidents)
	}
	if len(row.LatestAnomalyEvaluation) > 0 {
		var evidence api.AlertAnomalyEvaluation
		if json.Unmarshal(row.LatestAnomalyEvaluation, &evidence) == nil {
			r.AnomalyEvaluation = evidence
		}
	}
	if row.SloID.Valid {
		r.SLOID = uuid.UUID(row.SloID.Bytes).String()
	}
	if row.SyntheticCheckID.Valid {
		r.SyntheticCheckID = uuid.UUID(row.SyntheticCheckID.Bytes).String()
	}
	if row.EventSubscriptionID.Valid {
		r.EventSubscriptionID = uuid.UUID(row.EventSubscriptionID.Bytes).String()
	}
	if row.EdgeRuleID.Valid {
		r.EdgeRuleID = uuid.UUID(row.EdgeRuleID.Bytes).String()
	}
	if row.AppID.Valid {
		r.AppID = uuid.UUID(row.AppID.Bytes).String()
	}
	if row.CreatedByAccountID.Valid {
		r.CreatedByAccountID = uuid.UUID(row.CreatedByAccountID.Bytes).String()
	}
	if row.EnvironmentID.Valid {
		r.EnvironmentID = uuid.UUID(row.EnvironmentID.Bytes).String()
	}
	r.JobName = row.JobName.String
	r.AgentName = row.AgentName.String
	r.AgentScoreName = row.AgentScoreName.String
	if row.CronID.Valid {
		r.CronID = uuid.UUID(row.CronID.Bytes).String()
	}
	return r
}
func customerAlertRuleResult(row sqlc.AlertRule, err error) (AlertRule, error) {
	if err != nil {
		return AlertRule{}, mapErr(err)
	}
	return customerAlertRule(row), nil
}
func customerAlertRules(rows []sqlc.AlertRule, err error) ([]AlertRule, error) {
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]AlertRule, 0, len(rows))
	for _, row := range rows {
		out = append(out, customerAlertRule(row))
	}
	return out, nil
}

func lockAlertEnvironmentBinding(ctx context.Context, db sqlc.DBTX) error {
	env, bound := ctx.Value(alertEnvironmentBindingKey{}).(ProjectEnvironment)
	if !bound {
		return nil
	}
	_, err := sqlc.New().LockAnomalyAlertEnvironment(ctx, db, sqlc.LockAnomalyAlertEnvironmentParams{
		ID: mustPgUUID(env.ID), ProjectID: mustPgUUID(env.ProjectID), Scope: env.Slug,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidArgument
	}
	return err
}

func insertCustomerAlertRule(ctx context.Context, db sqlc.DBTX, in AlertRule) (AlertRule, error) {
	in = defaultMCPProtocolAlert(in)
	if in.RecoveryConfirmationChecks == 0 {
		in.RecoveryConfirmationChecks = 1
	}
	if !validMCPProtocolAlert(in) || !validAlertRollbackWindow(in) || !validAlertFailureFilter(in) || !validAlertObservationMode(in) || !validAlertRecoveryConfirmation(in) || in.CooldownMinutes < api.AlertRuleCooldownMinMinutes || in.CooldownMinutes > api.AlertRuleCooldownMaxMinutes {
		return AlertRule{}, ErrInvalidArgument
	}
	acct, err := alertPgUUID(in.AccountID)
	if err != nil {
		return AlertRule{}, err
	}
	app, err := alertPgUUID(in.AppID)
	if err != nil {
		return AlertRule{}, err
	}
	if in.Action == "" {
		in.Action = AlertActionWebhook
	}
	if in.State == "" || in.ObserveOnly {
		in.State = AlertStateOk
	}
	sub, err := alertPgUUID(in.EventSubscriptionID)
	if err != nil {
		return AlertRule{}, err
	}
	edgeRule, err := alertPgUUID(in.EdgeRuleID)
	if err != nil {
		return AlertRule{}, err
	}
	environment, err := alertPgUUID(in.EnvironmentID)
	if err != nil {
		return AlertRule{}, err
	}
	source := pgtype.Text{}
	if in.FailureSource != "" {
		source = pgtype.Text{String: string(in.FailureSource), Valid: true}
	}
	customMetric := pgtype.Text{}
	if in.CustomMetricName != "" {
		customMetric = pgtype.Text{String: in.CustomMetricName, Valid: true}
	}
	logQuery := pgtype.Text{}
	if in.LogQuery != "" {
		logQuery = pgtype.Text{String: in.LogQuery, Valid: true}
	}
	sloID, err := alertPgUUID(in.SLOID)
	if err != nil {
		return AlertRule{}, err
	}
	checkID, err := alertPgUUID(in.SyntheticCheckID)
	if err != nil {
		return AlertRule{}, err
	}
	createdBy, err := alertPgUUID(in.CreatedByAccountID)
	if err != nil {
		return AlertRule{}, err
	}
	cronID, err := alertPgUUID(in.CronID)
	if err != nil {
		return AlertRule{}, err
	}
	if err := lockAlertEnvironmentBinding(ctx, db); err != nil {
		return AlertRule{}, err
	}
	return customerAlertRuleResult(sqlc.New().InsertCustomerAlertRule(ctx, db, sqlc.InsertCustomerAlertRuleParams{CustomMetricLabels: customMetricLabelsJSON(in.CustomMetricLabels), CreatedByAccountID: createdBy, McpReadinessScope: in.MCPReadinessScope, McpMinCalls: int32(in.MCPMinCalls), McpForMinutes: int32(in.MCPForMinutes), EventSubscriptionID: sub, EdgeRuleID: edgeRule, AccountID: acct, AppID: app, Name: in.Name, Enabled: in.Enabled && !in.ObserveOnly, ObserveOnly: in.ObserveOnly, ObservationEnabled: in.Enabled && in.ObserveOnly, EnvironmentScope: in.EnvironmentScope, RecoveryConfirmationChecks: int32(in.RecoveryConfirmationChecks), Metric: string(in.Metric), Comparison: string(in.Comparison), Threshold: in.Threshold, WindowSpec: string(in.WindowSpec), FailureSource: source, Action: string(in.Action), WebhookUrl: in.WebhookURL, WebhookSecretSealed: in.WebhookSecretSealed, CooldownMinutes: alertOptionalInt(&in.CooldownMinutes).Int32, State: string(in.State), PostDeployRollbackWindowSeconds: alertOptionalInt(&in.PostDeployRollbackWindowSeconds).Int32, CustomMetricName: customMetric, SloID: sloID, SyntheticCheckID: checkID, LogQuery: logQuery, NotifyResolved: in.NotifyResolved, EnvironmentID: environment, JobName: pgtype.Text{String: in.JobName, Valid: in.JobName != ""}, CronID: cronID, AgentName: optionalAgentName(in.AgentName), AgentScoreName: optionalAgentName(in.AgentScoreName)}))
}
func (s *PgStore) UpdateAlertRule(ctx context.Context, id string, p UpdateAlertRuleParams) (AlertRule, error) {
	if p.RecoveryConfirmationChecks != nil && *p.RecoveryConfirmationChecks != 1 && *p.RecoveryConfirmationChecks != api.AnomalyReplayRecoveryChecks {
		return AlertRule{}, ErrInvalidArgument
	}
	if p.MCPMinCalls != nil && (*p.MCPMinCalls < 0 || *p.MCPMinCalls > 1000000) || p.MCPForMinutes != nil && (*p.MCPForMinutes < 0 || *p.MCPForMinutes > 60) {
		return AlertRule{}, ErrInvalidArgument
	}
	rule, err := alertPgUUID(id)
	if err != nil {
		return AlertRule{}, err
	}
	if p.CronID != nil && *p.CronID != "" {
		if _, err := uuid.Parse(*p.CronID); err != nil {
			return AlertRule{}, ErrInvalidArgument
		}
	}
	if p.PostDeployRollbackWindowSeconds != nil && (*p.PostDeployRollbackWindowSeconds < 0 || *p.PostDeployRollbackWindowSeconds > api.AlertRollbackMaxWindowSeconds) {
		return AlertRule{}, ErrInvalidArgument
	}
	if p.CooldownMinutes != nil && (*p.CooldownMinutes < api.AlertRuleCooldownMinMinutes || *p.CooldownMinutes > api.AlertRuleCooldownMaxMinutes) {
		return AlertRule{}, ErrInvalidArgument
	}
	var secret []byte
	if p.WebhookSecretSealed != nil {
		secret = *p.WebhookSecretSealed
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AlertRule{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockAlertEnvironmentBinding(ctx, tx); err != nil {
		return AlertRule{}, err
	}
	queries := sqlc.New()
	old, err := customerAlertRuleResult(queries.LockCustomerAlertRule(ctx, tx, rule))
	if err != nil {
		return AlertRule{}, err
	}
	enabled, observeOnly := old.Enabled, old.ObserveOnly
	if p.Enabled != nil {
		enabled = *p.Enabled
	}
	if p.ObserveOnly != nil {
		observeOnly = *p.ObserveOnly
	}
	scope, rebind := alertScopeRebinding(ctx, old, p)
	if !alertScopeEditAllowed(old, p, observeOnly) || rebind && !old.ObserveOnly && !observeOnly {
		return AlertRule{}, ErrInvalidArgument
	}
	var scopeID pgtype.UUID
	if rebind {
		scopeID = mustPgUUID(scope.ID)
	}
	at := nextAlertRuleEditAt(old.UpdatedAt)
	history := old.ObservedIncidents
	if observationEndsOnEdit(old, p, observeOnly, enabled) {
		history = endObservedIncident(history, at, api.AlertObservationEnded)
	}
	incidents, err := marshalObservedIncidents(history)
	if err != nil {
		return AlertRule{}, err
	}
	updatedAt := pgtype.Timestamptz{Time: at, Valid: true}
	if observeOnly && !old.ObserveOnly {
		if _, err := queries.QueueAlertChannelStandDowns(ctx, tx, sqlc.QueueAlertChannelStandDownsParams{
			RuleID: rule, Reason: StandDownDisabled, At: updatedAt, ObservationTransition: true,
		}); err != nil {
			return AlertRule{}, err
		}
		if _, err := queueAlertWebhookNotice(ctx, tx, old, at, nil, StandDownDisabled); err != nil {
			return AlertRule{}, err
		}
	} else if api.IsAnomalyAlertComparison(string(old.Comparison)) {
		if p.ChannelIDs != nil {
			retained := make([]pgtype.UUID, 0, len(*p.ChannelIDs))
			for _, id := range *p.ChannelIDs {
				channelID, err := alertPgUUID(id)
				if err != nil || !channelID.Valid {
					return AlertRule{}, ErrInvalidArgument
				}
				retained = append(retained, channelID)
			}
			if _, err := queries.QueueAlertChannelStandDowns(ctx, tx, sqlc.QueueAlertChannelStandDownsParams{
				RuleID: rule, Reason: StandDownRouteChanged, At: updatedAt, ObservationTransition: true,
				RetainedChannelIds: retained,
			}); err != nil {
				return AlertRule{}, err
			}
		}
		if p.WebhookURL != nil && *p.WebhookURL != old.WebhookURL {
			if _, err := queueAlertWebhookNotice(ctx, tx, old, at, nil, StandDownRouteChanged); err != nil {
				return AlertRule{}, err
			}
		}
	}
	if api.IsAnomalyAlertComparison(string(old.Comparison)) && observationConditionChanged(old, p) {
		if err := queries.SupersedeDeferredAlertFires(ctx, tx, rule); err != nil {
			return AlertRule{}, err
		}
	}
	started, ended, resetCoverage := alertObservationCoverageEdit(old, p, observeOnly, enabled, at)
	updated, err := queries.UpdateCustomerAlertRule(ctx, tx, sqlc.UpdateCustomerAlertRuleParams{
		ID: rule, Enabled: enabled && !observeOnly, ObserveOnly: observeOnly, ObservationEnabled: enabled && observeOnly,
		ObservationStartedAt:       pgtype.Timestamptz{Time: started, Valid: !started.IsZero()},
		ObservationEndedAt:         pgtype.Timestamptz{Time: ended, Valid: !ended.IsZero()},
		ResetObservationSchedule:   resetCoverage,
		EnvironmentScope:           alertOptionalText(p.EnvironmentScope),
		EnvironmentScopeID:         scopeID,
		RecoveryConfirmationChecks: alertOptionalInt(p.RecoveryConfirmationChecks),
		ObservedIncidents:          incidents, UpdatedAt: updatedAt,
		McpMinCalls: alertOptionalInt(p.MCPMinCalls), McpForMinutes: alertOptionalInt(p.MCPForMinutes),
		Name: alertOptionalText(p.Name), Metric: alertOptionalText(p.Metric), Comparison: alertOptionalText(p.Comparison),
		Threshold: alertOptionalFloat(p.Threshold), WindowSpec: alertOptionalText(p.WindowSpec), Action: alertOptionalText(p.Action),
		WebhookUrl: alertOptionalText(p.WebhookURL), WebhookSecretSealed: secret, CooldownMinutes: alertOptionalInt(p.CooldownMinutes),
		PostDeployRollbackWindowSeconds: alertOptionalInt(p.PostDeployRollbackWindowSeconds), NotifyResolved: alertOptionalBool(p.NotifyResolved),
		JobName: alertOptionalText(p.JobName), CronID: alertOptionalText(p.CronID), AgentName: alertOptionalText(p.AgentName), AgentScoreName: alertOptionalText(p.AgentScoreName),
	})
	if err != nil {
		return AlertRule{}, mapErr(err)
	}
	if p.WebhookSecretSealed != nil && updated.WebhookUrl != "" && updated.WebhookUrl == old.WebhookURL {
		if err := queries.RotateAlertWebhookStandDownSecrets(ctx, tx, sqlc.RotateAlertWebhookStandDownSecretsParams{
			RuleID: rule, WebhookUrl: updated.WebhookUrl, WebhookSecretSealed: secret,
		}); err != nil {
			return AlertRule{}, err
		}
	}
	if resetCoverage {
		if err := queries.DeleteCustomerAlertObservationChecks(ctx, tx, rule); err != nil {
			return AlertRule{}, err
		}
	}
	if p.ChannelIDs != nil {
		if err := setAlertRuleChannelsTx(ctx, tx, rule, *p.ChannelIDs); err != nil {
			return AlertRule{}, err
		}
	}
	if p.ChannelIDs != nil || old.ObserveOnly && !observeOnly && updated.WebhookUrl == "" {
		channels, err := queries.ListAlertRuleChannels(ctx, tx, rule)
		if err != nil {
			return AlertRule{}, err
		}
		if p.ChannelIDs != nil && len(channels) != len(*p.ChannelIDs) ||
			!observeOnly && updated.WebhookUrl == "" && len(channels) == 0 {
			return AlertRule{}, ErrInvalidArgument
		}
	}
	if observeOnly != old.ObserveOnly {
		if err := queries.CloseLiveAlertEpisodeForObservation(ctx, tx, sqlc.CloseLiveAlertEpisodeForObservationParams{ID: rule, EndedAt: updatedAt}); err != nil {
			return AlertRule{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return AlertRule{}, err
	}
	return customerAlertRule(updated), nil
}
