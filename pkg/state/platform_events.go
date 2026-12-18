package state

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
)

// platformEventEnvelope mirrors the envelope publish_platform_event builds
// (ADR-20261207230000 §3). Each transition is a new event with a fresh ID.
type platformEventEnvelope struct {
	SpecVersion     string    `json:"specversion"`
	ID              string    `json:"id"`
	Source          string    `json:"source"`
	Type            string    `json:"type"`
	Time            time.Time `json:"time"`
	DataContentType string    `json:"datacontenttype"`
	AccountID       string    `json:"accountid"`
	Producer        string    `json:"producer,omitempty"`
	EnvironmentID   string    `json:"environmentid,omitempty"`
	Data            any       `json:"data"`
}

// publishPlatformEventLocked mirrors the SQL publish_platform_event: it
// appends the event.published row the fanout routes, in the caller's
// mutation. Callers hold m.mu.
func (m *MemStore) publishPlatformEventLocked(accountID, source, typ, environmentID, producer string, data any, now time.Time) error {
	return m.publishPlatformEventIDLocked(uuid.NewString(), accountID, source, typ, environmentID, producer, data, now)
}

// publishPlatformEventIDLocked is publishPlatformEventLocked with the
// event's ID chosen by the caller.
func (m *MemStore) publishPlatformEventIDLocked(id, accountID, source, typ, environmentID, producer string, data any, now time.Time) error {
	payload, err := json.Marshal(platformEventEnvelope{SpecVersion: "1.0", ID: id,
		Source: source, Type: typ, Time: now.UTC(), DataContentType: "application/json",
		AccountID: accountID, Producer: producer, EnvironmentID: environmentID, Data: data})
	if err != nil {
		return err
	}
	return m.appendEventLocked("platform", "event.published", &accountID, payload, nil, now)
}

// publishDeploymentPlatformEventLocked mirrors the deployments_platform_events
// trigger: the deployment's stage is its event environment, as for an
// in-guest publish (DeploymentEventEnvironment).
func (m *MemStore) publishDeploymentPlatformEventLocked(app App, dep Deployment, typ string, data api.DeploymentPlatformEvent, now time.Time) {
	environmentID := ""
	data.Environment = "production"
	if !IsProductionScope(dep.Scope) {
		data.Environment = dep.Scope
		if app.ProjectID != "" {
			environmentID = m.projectEnvironmentIDLocked(app.ProjectID, dep.Scope)
		}
		// A stage with no project environment publishes nothing: unstamped,
		// it would reach production (ADR-20261207230000 §5).
		if environmentID == "" {
			return
		}
	}
	data.AppID, data.DeploymentID = dep.AppID, dep.ID
	// A failure here is the trigger's error; the MemStore mutation has no
	// transaction to abort, so the event is skipped.
	_ = m.publishPlatformEventLocked(app.AccountID, api.DeploymentEventSource, typ, environmentID,
		eventcontract.AppProducer(dep.AppID), data, now)
}

// publishAppPlatformEventLocked publishes an app's event with no
// environment, inside the app's company.
func (m *MemStore) publishAppPlatformEventLocked(accountID, appID, source, typ string, data map[string]any, now time.Time) {
	_ = m.publishPlatformEventLocked(accountID, source, typ, "", eventcontract.AppProducer(appID), data, now)
}

// publishProductEventLocked mirrors publish_product_event
// (ADR-20261217075549): the gregale.product bus event, and a delivery for
// each enabled webhook of the product app that names typ, sharing the
// event's ID. Null fields are dropped, as jsonb_strip_nulls does.
func (m *MemStore) publishProductEventLocked(account, app, typ string, data map[string]any, now time.Time) {
	for k, v := range data {
		if v == nil {
			delete(data, k)
		}
	}
	eventID := uuid.NewString()
	// A failure here is the trigger's error; the MemStore mutation has no
	// transaction to abort, so the event is skipped.
	if err := m.publishPlatformEventIDLocked(eventID, account, api.ProductEventSource, typ, "", eventcontract.AppProducer(app), data, now); err != nil {
		return
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return
	}
	at := now.UTC()
	for _, hook := range m.appWebhooks {
		if hook.Scope != AppWebhookScopeApp || !hook.Enabled || !sameMemUUID(hook.AccountID, account) ||
			!sameMemUUID(hook.AppID, app) || !slices.Contains(hook.EventFilter, typ) {
			continue
		}
		id := newID()
		m.appWebhookDeliveries[id] = AppWebhookDelivery{
			ID: id, WebhookID: hook.ID, AppID: hook.AppID, AccountID: hook.AccountID, SourceEventID: eventID,
			Event: AppWebhookEvent(typ), Payload: append([]byte(nil), payload...),
			Status: AppWebhookDeliveryPending, NextAttemptAt: at, CreatedAt: at, UpdatedAt: at,
		}
	}
}

// publishProductCustomerEventsLocked mirrors the
// product_control_customers_platform_events trigger. prior is nil for a new
// customer.
func (m *MemStore) publishProductCustomerEventsLocked(account, app string, prior *api.ProductCustomer, after api.ProductCustomer, now time.Time) {
	publish := func(typ string, extra map[string]any) {
		data := map[string]any{"app_id": app, "tenant_id": after.TenantID}
		for k, v := range extra {
			data[k] = v
		}
		m.publishProductEventLocked(account, app, typ, data, now)
	}
	if prior == nil {
		publish(api.ProductEventCustomerCreated, map[string]any{"plan": after.Plan, "revision": after.Revision, "trial": after.TrialEndsAt != nil})
		return
	}
	switch {
	case prior.TrialResolvedAt == nil && after.TrialResolvedAt != nil && prior.Plan != after.Plan:
		publish(api.ProductEventCustomerTrialFellBack, map[string]any{"plan": after.Plan, "previous_plan": prior.Plan})
	case prior.TrialResolvedAt == nil && after.TrialResolvedAt != nil:
		publish(api.ProductEventCustomerTrialConverted, map[string]any{"plan": after.Plan})
	case prior.Plan != after.Plan || prior.Revision != after.Revision:
		publish(api.ProductEventCustomerPlanChanged, map[string]any{"plan": after.Plan, "previous_plan": prior.Plan, "revision": after.Revision})
	}
	if (prior.PaymentMethodAt == nil) != (after.PaymentMethodAt == nil) {
		typ := api.ProductEventCustomerPaymentMethodSaved
		if after.PaymentMethodAt == nil {
			typ = api.ProductEventCustomerPaymentMethodRemoved
		}
		publish(typ, nil)
	}
	if prior.Suspended != after.Suspended {
		typ := api.ProductEventCustomerUnsuspended
		if after.Suspended {
			typ = api.ProductEventCustomerSuspended
		}
		publish(typ, nil)
	}
}

// publishProductOverdueEventLocked mirrors the
// product_control_overdue_holds_platform_events trigger.
func (m *MemStore) publishProductOverdueEventLocked(hold ProductOverdueHold, placed bool, now time.Time) {
	data := map[string]any{"app_id": hold.AppID, "tenant_id": hold.TenantID, "document_id": hold.DocumentID}
	typ := api.ProductEventCustomerOverdueUnblocked
	if placed {
		typ, data["due_at"] = api.ProductEventCustomerOverdueBlocked, hold.DueAt.UTC()
	} else {
		// A hold lifted because its app or account is going away is no
		// payment, as the trigger skips it.
		app, ok := m.apps[hold.AppID]
		acct, accountOK := m.accounts[hold.AccountID]
		if !ok || app.Status == AppDeleted || !accountOK || acct.Status == AccountDeletedPending {
			return
		}
	}
	m.publishProductEventLocked(hold.AccountID, hold.AppID, typ, data, now)
}

// jobRunTerminal reports a job run's terminal aggregate statuses.
func jobRunTerminal(status string) bool {
	switch status {
	case "succeeded", "failed", "cancelled", "dead_letter":
		return true
	}
	return false
}

// publishJobRunFinishedLocked mirrors the job_runs_platform_events trigger:
// before is the run's aggregate status before the change.
func (m *MemStore) publishJobRunFinishedLocked(accountID, jobID, runID, before, after string, succeeded, failed, cancelled int, now time.Time) {
	if before == after || !jobRunTerminal(after) || jobRunTerminal(before) {
		return
	}
	_ = m.publishPlatformEventLocked(accountID, api.JobEventSource, api.JobEventRunFinished, "", "", map[string]any{
		"job_id": jobID, "run_id": runID, "status": after,
		"tasks_succeeded": succeeded, "tasks_failed": failed, "tasks_cancelled": cancelled}, now)
}

// publishBuildEventLocked mirrors the builds_platform_events trigger: before
// is the build's status before the change.
func (m *MemStore) publishBuildEventLocked(b Build, before string, now time.Time) {
	after := string(b.Status)
	if before == after || (after != "succeeded" && after != "failed") {
		return
	}
	dep, ok := m.deployments[b.DeploymentID]
	if !ok {
		return
	}
	app, ok := m.apps[dep.AppID]
	if !ok {
		return
	}
	data := map[string]any{"app_id": dep.AppID, "deployment_id": b.DeploymentID, "build_id": b.ID, "status": after}
	if after == "failed" && b.FailureClass != "" {
		data["failure_class"] = string(b.FailureClass)
	}
	environmentID := ""
	if !IsProductionScope(dep.Scope) {
		if app.ProjectID != "" {
			environmentID = m.projectEnvironmentIDLocked(app.ProjectID, dep.Scope)
		}
		if environmentID == "" {
			return
		}
	}
	_ = m.publishPlatformEventLocked(app.AccountID, api.BuildEventSource, "build."+after, environmentID,
		eventcontract.AppProducer(dep.AppID), data, now)
}

// publishAppTransitionEventLocked mirrors the park and wake transition
// triggers: typ is app.parked or app.woken.
func (m *MemStore) publishAppTransitionEventLocked(appID, transitionID, typ string, now time.Time) {
	app, ok := m.apps[appID]
	if !ok {
		return
	}
	m.publishAppPlatformEventLocked(app.AccountID, appID, api.AppEventSource, typ,
		map[string]any{"app_id": appID, "transition_id": transitionID}, now)
}

// publishBudgetEventLocked mirrors the financial budget triggers.
func (m *MemStore) publishBudgetEventLocked(accountID, typ string, data map[string]any, now time.Time) {
	_ = m.publishPlatformEventLocked(accountID, api.BudgetEventSource, typ, "", "", data, now)
}

// putJobRunLocked stores a job run and publishes job.run_finished when its
// aggregate status turns terminal, as the job_runs_platform_events trigger
// does.
func (m *MemStore) putJobRunLocked(key string, run JobRun) {
	before := ""
	if prior, ok := m.jobRuns[key]; ok {
		before = prior.AggregateStatus
	}
	m.jobRuns[key] = run
	if before != "" {
		m.publishJobRunFinishedLocked(run.AccountID, run.JobID, run.ID, before, run.AggregateStatus,
			run.TasksSucceeded, run.TasksFailed, run.TasksCancelled, time.Now().UTC())
	}
}

// putBuildLocked stores a build and publishes build.succeeded or
// build.failed when its status turns to one, as the builds_platform_events
// trigger does.
func (m *MemStore) putBuildLocked(key string, b Build) {
	prior, existed := m.builds[key]
	m.builds[key] = b
	if existed {
		m.publishBuildEventLocked(b, string(prior.Status), time.Now().UTC())
	}
}

// putAlertEpisodeLocked stores an alert episode and publishes alert.opened
// for a new one and alert.resolved when it resolves, as the
// alert_episodes_platform_events trigger does.
func (m *MemStore) putAlertEpisodeLocked(key string, ep AlertEpisode) {
	prior, existed := m.alertEpisodes[key]
	m.alertEpisodes[key] = ep
	typ := api.AlertEventOpened
	switch {
	case !existed:
	case prior.ResolvedAt == nil && ep.ResolvedAt != nil:
		typ = api.AlertEventResolved
	default:
		return
	}
	appID, metric, environmentID := ep.AppID, string(ep.Metric), ""
	if rule, ok := m.alertRules[ep.RuleID]; ok {
		environmentID = rule.EnvironmentID
		if appID == "" {
			appID = rule.AppID
		}
		if metric == "" {
			metric = string(rule.Metric)
		}
	}
	data := map[string]any{"rule_id": ep.RuleID, "episode_id": ep.ID, "opened_at": ep.OpenedAt.UTC()}
	producer := ""
	if appID != "" {
		data["app_id"], producer = appID, eventcontract.AppProducer(appID)
	}
	if metric != "" {
		data["metric"] = metric
	}
	if ep.ResolvedAt != nil {
		data["resolved_at"] = ep.ResolvedAt.UTC()
	}
	_ = m.publishPlatformEventLocked(ep.AccountID, api.AlertEventSource, typ, environmentID, producer, data, time.Now().UTC())
}

// putCustomDomainLocked stores a custom domain and publishes its
// verification and certificate changes, as the
// custom_domains_platform_events trigger does.
func (m *MemStore) putCustomDomainLocked(key string, d CustomDomain) {
	prior, existed := m.domains[key]
	m.domains[key] = d
	if !existed {
		return
	}
	app, ok := m.apps[d.AppID]
	if !ok {
		return
	}
	now := time.Now().UTC()
	// A domain bound to the production environment's row is production's
	// (AccountEventEnvironment): only a stage stamps the event.
	environmentID := ""
	if env, ok := m.projectEnvironments[d.EnvironmentID]; ok && !IsProductionScope(env.Slug) {
		environmentID = env.ID
	}
	publish := func(typ string, data map[string]any) {
		data["app_id"], data["domain"] = d.AppID, d.Domain
		_ = m.publishPlatformEventLocked(app.AccountID, api.DomainEventSource, typ, environmentID,
			eventcontract.AppProducer(d.AppID), data, now)
	}
	if prior.VerifiedAt.IsZero() && !d.VerifiedAt.IsZero() {
		publish(api.DomainEventVerified, map[string]any{})
	}
	if prior.CertStatus != d.CertStatus {
		switch d.CertStatus {
		case "issued":
			data := map[string]any{}
			if !d.CertExpiresAt.IsZero() {
				data["cert_expires_at"] = d.CertExpiresAt.UTC()
			}
			publish(api.DomainEventCertificateIssued, data)
		case "failed":
			publish(api.DomainEventCertificateFailed, map[string]any{})
		}
	}
}
