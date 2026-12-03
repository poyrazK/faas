package state

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// DeploymentEventSubscriptionConfig is the immutable configuration for a release.
type DeploymentEventSubscriptionConfig struct {
	Subscriptions       []api.EventSubscriptionSpec           `json:"subscriptions"`
	MaxApp              int                                   `json:"max_app"`
	MaxAccount          int                                   `json:"max_account"`
	EventLossPolicy     *api.EventLossCanaryPolicy            `json:"event_loss_policy,omitempty"`
	EventLossWatch      *api.ReleaseEventLossWatchPolicy      `json:"event_loss_watch,omitempty"`
	EventExecutionWatch *api.ReleaseEventExecutionWatchPolicy `json:"event_execution_watch,omitempty"`
	EventHandlerCheck   *api.ReleaseEventHandlerCheckPolicy   `json:"event_handler_check,omitempty"`
}

type deploymentEventSubscriptionConfigKey struct{}

func ContextWithDeploymentEventSubscriptionConfig(ctx context.Context, config *DeploymentEventSubscriptionConfig) context.Context {
	return context.WithValue(ctx, deploymentEventSubscriptionConfigKey{}, config)
}

func deploymentEventSubscriptionConfig(ctx context.Context) *DeploymentEventSubscriptionConfig {
	config, _ := ctx.Value(deploymentEventSubscriptionConfigKey{}).(*DeploymentEventSubscriptionConfig)
	return config
}

func ValidateDeploymentEventWorkPolicies(ctx context.Context, store any, appID string, specs []api.EventSubscriptionSpec) error {
	var policies map[string]workpolicy.Policy
	for _, spec := range specs {
		if spec.WorkPolicy == "" {
			continue
		}
		if policies == nil {
			reader, ok := store.(interface {
				ListAppWorkPolicies(context.Context, string) ([]AppWorkPolicy, error)
			})
			if !ok {
				return fmt.Errorf("event work policies are unavailable")
			}
			records, err := reader.ListAppWorkPolicies(ctx, appID)
			if err != nil {
				return err
			}
			policies = make(map[string]workpolicy.Policy, len(records))
			for _, record := range records {
				policies[record.Policy.Name] = record.Policy
			}
		}
		policy, ok := policies[spec.WorkPolicy]
		if !ok {
			return fmt.Errorf("event work policy %q must exist on the target app", spec.WorkPolicy)
		}
		if spec.Ordered {
			if err := validateOrderedEventWorkPolicy(policy); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *MemStore) applyServingEventSubscriptionsLocked(appID string) {
	if len(m.eventSubscriptionIntents) == 0 {
		return
	}
	var production []Deployment
	for _, d := range m.deployments {
		if d.AppID == appID && d.Status == DeployLive && d.TrafficPercent > 0 && IsProductionScope(d.Scope) {
			production = append(production, d)
		}
	}
	lane := ProductionRoutingDeployments(production)
	if len(lane) != 1 || lane[0].TrafficPercent != 100 || (lane[0].CanaryTotalSteps > 0 && lane[0].RolloutState != "complete") {
		return
	}
	d := lane[0]
	if m.eventSubscriptionRelease[appID] == d.ID {
		return
	}
	if m.eventSubscriptionRelease == nil {
		m.eventSubscriptionRelease = make(map[string]string)
	}
	m.eventSubscriptionRelease[appID] = d.ID
	intent, ok := m.eventSubscriptionIntents[d.ID]
	if !ok || (intent.Config == nil && intent.Status == "prepared") {
		return // Existing ID-only intents can still finish in the migration worker.
	}
	if intent.Config != nil {
		intent.Declared = m.installReleaseEventSubscriptionsLocked(appID, intent.Config.Subscriptions)
	}
	m.applyEventSubscriptionIntentLocked(intent, d.ID)
	intent.Status, intent.Reason, intent.Updated = "activated", "", time.Now().UTC()
	m.eventSubscriptionIntents[d.ID] = intent
}

func (m *MemStore) installReleaseEventSubscriptionsLocked(appID string, specs []api.EventSubscriptionSpec) []string {
	app, ok := m.eventSubscriptionAppLocked(appID)
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(specs))
	for _, spec := range specs {
		filter, _ := normalizeEventSubscriptionFilter(spec.Filter)
		key, _ := eventSubscriptionKey(spec.Source, spec.Type, filter)
		row, _, err := m.upsertEventSubscriptionLocked(app.AccountID, appID, spec.Source, spec.Type, key, filter)
		if err != nil {
			continue
		}
		row.SchemaVersions, row.RoutingRetryPolicy = spec.SchemaVersions, spec.RoutingRetryPolicy
		m.putEventSubscriptionLocked(canonicalMemUUID(appID)+"\x00"+key, row)
		if spec.WorkPolicy == "" {
			delete(m.eventWorkBindings, row.ID)
		} else {
			m.eventWorkBindings[row.ID] = EventWorkBinding{SubscriptionID: row.ID, AppID: row.AppID,
				PolicyName: spec.WorkPolicy, KeySelector: spec.WorkKey, FairnessSelector: spec.WorkFairnessKey, Action: spec.WorkAction, Ordered: spec.Ordered}
		}
		ids = append(ids, row.ID)
	}
	return ids
}
