package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) stageReleaseEventSubscriptions(ctx context.Context, acct state.Account, app state.App, m *gregalemanifest.Manifest, staged *sourceRefManifestStaged, deferAccountQuota bool) *api.Problem {
	if m.EventLossPolicy != nil || m.EventLossWatch != nil || m.EventExecutionWatch != nil || m.EventHandlerCheck != nil {
		for _, trigger := range m.EventTriggers {
			if trigger.App != "" && trigger.App != app.Slug {
				return invalidEventSubscriptionManifest(errors.New("release event policies require event triggers declared for the target app"))
			}
		}
	} else if !s.manifestEventTriggersNameKnownApps(ctx, app, m) {
		return nil
	}
	config, problem := s.releaseEventSubscriptionConfig(ctx, app, m)
	if problem != nil {
		return problem
	}
	limits := api.MustLimitsFor(acct.Plan)
	counter, ok := s.store.(state.EventSubscriptionReconcileStore)
	if !ok {
		return api.ErrCapacity("event subscription counts are unavailable")
	}
	appCount, accountCount, err := counter.EventSubscriptionQuotaCounts(ctx, app.ID)
	if err != nil {
		return api.ErrCapacity("could not count event subscriptions")
	}
	store, ok := s.store.(state.EventSubscriptionStore)
	if !ok {
		return api.ErrCapacity("event subscriptions are unavailable")
	}
	subscriptions, err := store.ListEventSubscriptionsForApp(ctx, app.ID)
	if err != nil {
		return api.ErrCapacity("could not list app event subscriptions")
	}
	activeProduction := 0
	for _, subscription := range subscriptions {
		if subscription.Enabled && subscription.DeploymentScope == "" {
			activeProduction++
		}
	}
	if added := len(config.Subscriptions) - activeProduction; added > 0 {
		if projected := appCount + added; projected > limits.EventSubscriptionsPerApp {
			return api.ErrPlanEventSubscriptionQuota(acct.Plan, api.PlanQuotaScopeApp, limits.EventSubscriptionsPerApp, projected)
		}
		if projected := accountCount + added; !deferAccountQuota && projected > limits.EventSubscriptionsPerAccount {
			return api.ErrPlanEventSubscriptionQuota(acct.Plan, api.PlanQuotaScopeAccount, limits.EventSubscriptionsPerAccount, projected)
		}
	}
	staged.eventSubscriptionIntent = config
	return nil
}

func (s *server) releaseEventSubscriptionConfig(ctx context.Context, app state.App, m *gregalemanifest.Manifest) (*state.DeploymentEventSubscriptionConfig, *api.Problem) {
	config := &state.DeploymentEventSubscriptionConfig{
		Subscriptions: []api.EventSubscriptionSpec{}, EventLossPolicy: m.EventLossPolicy, EventLossWatch: m.EventLossWatch,
		EventExecutionWatch: m.EventExecutionWatch, EventHandlerCheck: m.EventHandlerCheck,
	}
	seen := make(map[string]bool, len(m.EventTriggers))
	for _, trigger := range m.EventTriggers {
		if trigger.App != "" && trigger.App != app.Slug {
			continue
		}
		spec, err := trigger.SubscriptionSpec()
		if err != nil {
			return nil, invalidEventSubscriptionManifest(err)
		}
		key, err := eventSubscriptionManifestKey(spec.Source, spec.Type, spec.Filter)
		if err != nil {
			return nil, invalidEventSubscriptionManifest(err)
		}
		if seen[key] {
			return nil, invalidEventSubscriptionManifest(fmt.Errorf("duplicate event subscription for %s / %s", spec.Source, spec.Type))
		}
		seen[key] = true
		config.Subscriptions = append(config.Subscriptions, spec)
	}
	if err := state.ValidateDeploymentEventWorkPolicies(ctx, s.store, app.ID, config.Subscriptions); err != nil {
		return nil, invalidEventSubscriptionManifest(err)
	}
	return config, nil
}

func invalidEventSubscriptionManifest(err error) *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid manifest", err.Error())
}
