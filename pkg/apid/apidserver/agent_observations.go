// adr: 20261216063414
package apidserver

import (
	"context"
	"net/http"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apphealth"
	"github.com/onebox-faas/faas/pkg/appmetrics"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) configureObservations(h *agents.Handler) {
	if os.Getenv("FAAS_AGENT_OBSERVABILITY") != "1" {
		return
	}
	o := &agents.Observations{
		InfrastructureEnabled: os.Getenv("FAAS_AGENT_INFRASTRUCTURE") == "1",
		CostsEnabled:          os.Getenv("FAAS_AGENT_COSTS") == "1",
		Store:                 s.store, Previous: s.previousAppDeployment,
		Health: func(ctx context.Context, acct state.Account, app state.App) api.AppHealthResponse {
			work, cancel := context.WithTimeout(ctx, api.AppHealthCollectionTimeout)
			defer cancel()
			return apphealth.CollectScopeWith(work, s.store, s.promqlClient, app, api.DefaultEnvScope, apphealth.Options{
				MetricsAllowed: acct.Plan.PerAppMetricsAllowed(), Plan: acct.Plan,
				AssessWorkers: s.platformFlagEnabled(platformflags.AppHealthWorkers, acct),
				AssessMemory:  s.platformFlagEnabled(platformflags.AppHealthMemory, acct),
			})
		},
		Metrics: func(ctx context.Context, app, window string) (api.AppMetricsResponse, string) {
			return appmetrics.Fetch(ctx, s.promqlClient, s.log, app, window)
		},
		Resources: s.agentResourceSamples,
	}
	if s.logSearch.Enabled {
		o.Logs = s.logEvents
	}
	_, approvals := s.store.(state.AgentApprovalStore)
	_, operations := s.store.(state.CheckedRollbackStore)
	grants, err := parseHostedJobGrants(os.Getenv("FAAS_AGENT_JOB_GRANTS"))
	if err != nil {
		s.log.Warn("hosted job grants ignored", "err", err)
	}
	s.agentJobGrants = grants
	o.JobsEnabled = len(grants) != 0
	o.JobRunsEnabled = grants.allowAnyRun() && approvals && operations
	_, workflowDiagnostics := s.store.(state.WorkflowRunDiagnosticsStore)
	_, storedWorkflows := s.store.(state.StoredWorkflowStore)
	_, workflowResume := s.store.(state.HostedWorkflowResumeStore)
	o.StoredWorkflowsEnabled = os.Getenv("FAAS_AGENT_STORED_WORKFLOWS") == "1" && workflowDiagnostics && storedWorkflows
	o.WorkflowResumeEnabled = o.StoredWorkflowsEnabled && os.Getenv("FAAS_AGENT_WORKFLOW_RESUME") == "1" && workflowResume && approvals && operations
	_, bucketGrants := s.store.(state.ObjectBucketAccessStore)
	_, deletions := s.store.(state.ObjectDeletionStore)
	if os.Getenv("FAAS_AGENT_STORAGE") == "1" && bucketGrants {
		// S3 runtime settings load after agent configuration and can change live.
		o.StorageEnabled = s.object.ObjectStorageEnabled
		o.StorageLinks = os.Getenv("FAAS_AGENT_STORAGE_LINKS") == "1"
		o.StorageWrites = os.Getenv("FAAS_AGENT_STORAGE_WRITES") == "1" && approvals && operations && deletions
	}
	o.PostgresEnabled = os.Getenv("FAAS_AGENT_POSTGRES") == "1" && s.managedPostgres != nil && s.managedPostgresBindings != nil
	o.PostgresMigrations = o.PostgresEnabled && os.Getenv("FAAS_AGENT_POSTGRES_MIGRATIONS") == "1" && approvals && operations && s.appTaskAPIEnabled && s.interactiveAppTasksEnabled
	o.PostgresExports = o.PostgresEnabled && os.Getenv("FAAS_AGENT_POSTGRES_EXPORTS") == "1"
	_, preflight := s.store.(state.CheckedRollbackPreflightStore)
	o.RecoveryEnabled = os.Getenv("FAAS_AGENT_CHECKED_ROLLBACK") == "1" && approvals && operations && preflight
	if os.Getenv("FAAS_AGENT_APP_CHANGES") == "1" && approvals && operations {
		o.Changes = s.agentAppChanges()
	}
	h.Observations = o
}

func (s *server) agentProductionAccess(r *http.Request, c agents.CallbackCaller) *agents.ProductionAccess {
	p, ok := httpkit.PrincipalFrom(r)
	if !ok || p.Key == nil || c.AppID != "" || p.Key.AccountID != c.Account.ID || p.Key.AppID != "" ||
		agentconnections.Kind(*p.Key) == "" || !httpkit.APIKeyCarriesScope(*p.Key, api.ScopeDeployWrite) {
		return nil
	}
	// Not state.Store: see agentAppChanges.
	store, ok := s.store.(interface {
		GetAPIKey(context.Context, string, string) (state.APIKey, error)
		OrgByPersonalAccount(context.Context, string) (state.Org, error)
		state.AgentApprovalStore
		ConsumeHostedAgentApproval(context.Context, state.AgentApproval, state.HostedApprovalScope) error
		state.CheckedRollbackStore
	})
	if !ok {
		return nil
	}
	return &agents.ProductionAccess{Store: store, KeyID: p.Key.ID, KeyOrgID: p.Key.OrgID, AgentName: p.Key.Label, ReviewURL: s.agentApprovalReviewURL,
		EnvWrite: httpkit.APIKeyCarriesScope(*p.Key, api.ScopeEnvWrite),
		Apply:    s.applyAgentChange,
		Check: func(ctx context.Context, app state.App, req api.RollbackRequest) ([]api.BindingCheckFinding, *api.Problem) {
			sel, problem := s.inspectCheckedRollback(ctx, app, req)
			if problem != nil {
				return nil, problem
			}
			if sel.currentID != *req.ExpectedCurrentDeploymentID || sel.target.ID != *req.TargetDeploymentID ||
				sel.target.AppID != app.ID || sel.target.Scope != "" && sel.target.Scope != api.DefaultEnvScope {
				return nil, api.ErrRollbackTargetIneligible("requires an exact production pair")
			}
			return s.checkRollbackPreflight(r.WithContext(ctx), app, sel)
		},
		Start: func(ctx context.Context, acct state.Account, app state.App, req api.RollbackRequest) (api.RollbackOperation, *api.Problem) {
			op, target, problem := s.prepareCheckedRollback(ctx, acct, app, req)
			if problem == nil {
				s.notifyCheckedRollbackPreparation(ctx, app, op, target)
			}
			return op, problem
		},
	}
}

func (s *server) agentResourceSamples(ctx context.Context, app string) []api.AppInstanceResources {
	instances, err := s.store.ListLatestInstancesForApp(ctx, app, 16)
	if err != nil {
		return nil
	}
	samples := s.appInstanceResources(ctx, app, instances)
	var result []api.AppInstanceResources
	for _, ins := range instances {
		if r := samples[ins.ID]; r != nil {
			result = append(result, *r)
		}
	}
	return result
}

// A grant to deliver to an inbox does not itself confer read access.
// Apply the native read route's scope, app and capability checks too.
func (s *server) observationAccess(r *http.Request, c agents.CallbackCaller) func(context.Context, state.App, string) bool {
	return func(ctx context.Context, app state.App, route string) bool {
		if s.capGate != nil && !s.capGate.Allowed(route, flagSubject(r, c.Account)) {
			return false
		}
		if c.AppID != "" {
			return app.ID == c.AppID && app.AccountID == c.Account.ID
		}
		p, ok := httpkit.PrincipalFrom(r)
		if !ok || p.Key == nil || p.Key.PlatformTenantID != "" || p.Key.HostingSiteID != "" {
			return false
		}
		if !httpkit.APIKeyCarriesScope(*p.Key, api.ScopeAdmin) && !httpkit.APIKeyCarriesScope(*p.Key, api.ScopeAppsRead) {
			return false
		}
		_, problem := appaccess.AuthorizeRoute(r.WithContext(ctx), s.store, loadOrgAuditFrom(s.audit), actorAccount(r, c.Account), app, route)
		return problem == nil
	}
}
