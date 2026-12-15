package apidserver

import (
	"context"
	"net/http"
	"sync"

	"golang.org/x/sync/semaphore"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/releasediff"
	"github.com/onebox-faas/faas/pkg/state"
)

func initialProjectReleaseImpact(row api.ProjectReleaseActivationChange, membershipComplete bool) api.ProjectReleaseImpactWorkload {
	coverage := api.ProjectReleaseImpactCoverage{
		APIContract: api.ProjectReleaseImpactUnavailable, RuntimePostgres: api.ProjectReleaseImpactUnavailable,
		MigrationPostgres: api.ProjectReleaseImpactUnavailable, ReleaseTask: api.ProjectReleaseImpactUnavailable,
	}
	if membershipComplete && (row.From == nil || row.To == nil) {
		coverage.APIContract = api.ProjectReleaseImpactNotApplicable
		coverage.RuntimePostgres = api.ProjectReleaseImpactNotApplicable
		coverage.MigrationPostgres = api.ProjectReleaseImpactNotApplicable
	}
	if row.To == nil {
		coverage.ReleaseTask = api.ProjectReleaseImpactNotApplicable
	}
	return api.ProjectReleaseImpactWorkload{AppID: row.AppID, Coverage: coverage}
}

func (s *server) projectReleaseImpact(r *http.Request, acct state.Account, project state.Project, diff api.ProjectReleaseActivationDiff) *api.ProjectReleaseActivationImpact {
	workloads := initializeProjectWorkloadImpacts(diff.Workloads, diff.Membership)
	s.readProjectWorkloadImpacts(r, acct, project, diff.Workloads, workloads)
	return projectReleaseImpactSummary(diff.Membership, workloads)
}

func initializeProjectWorkloadImpacts(rows []api.ProjectReleaseActivationChange, membership string) []api.ProjectReleaseImpactWorkload {
	workloads := make([]api.ProjectReleaseImpactWorkload, len(rows))
	for i, row := range rows {
		workloads[i] = initialProjectReleaseImpact(row, membership == api.ProjectActivationMembershipComplete)
	}
	return workloads
}

func (s *server) readProjectWorkloadImpacts(r *http.Request, acct state.Account, project state.Project, rows []api.ProjectReleaseActivationChange, workloads []api.ProjectReleaseImpactWorkload) {
	var ids []string
	for _, row := range rows {
		if row.To != nil {
			ids = append(ids, row.To.DeploymentID)
			if row.From != nil {
				ids = append(ids, row.From.DeploymentID)
			}
		}
	}
	if reader, ok := s.store.(state.DeploymentsByIDsReader); ok && len(ids) != 0 {
		s.loadProjectReleaseImpact(r, acct, project, reader, ids, rows, workloads)
	}
}

func (s *server) loadProjectReleaseImpact(r *http.Request, acct state.Account, project state.Project,
	reader state.DeploymentsByIDsReader, ids []string, rows []api.ProjectReleaseActivationChange, workloads []api.ProjectReleaseImpactWorkload) {
	ctx := r.Context()
	deployments, err := reader.DeploymentsByIDs(ctx, ids)
	if err != nil {
		logCustomerFailure(s.log, "read deployment evidence for project impact", err)
		return
	}
	apps, err := s.store.AppsForProject(ctx, project.AccountID, project.ID)
	if err != nil {
		logCustomerFailure(s.log, "read workloads for project impact", err)
		return
	}
	byID := make(map[string]state.App, len(apps))
	for _, app := range apps {
		if app.AccountID == project.AccountID && app.ProjectID == project.ID && app.DeletedAt == nil && app.Status != state.AppDeleted {
			byID[app.ID] = app
		}
	}
	actor := actorAccount(r, acct)
	var group sync.WaitGroup
	// Bound simultaneous contract decoding across large release graphs.
	limit := semaphore.NewWeighted(4)
	for i, row := range rows {
		if ctx.Err() != nil {
			break
		}
		app, ok := byID[row.AppID]
		if row.To == nil || !ok {
			continue
		}
		to, ok := deployments[row.To.DeploymentID]
		if !ok || to.AppID != app.ID || to.DeletedAt != nil {
			continue
		}
		if err := limit.Acquire(ctx, 1); err != nil {
			break
		}
		group.Go(func() {
			defer limit.Release(1)
			if ctx.Err() != nil {
				return
			}
			appRequest := r.Clone(ctx)
			appRequest.SetPathValue("id", to.ID)
			_, problem := appaccess.AuthorizeRoute(appRequest, s.store, loadOrgAuditFrom(s.audit), actor, app, "GET /v1/deployments/{id}/diff")
			if problem != nil {
				return
			}
			var from *state.Deployment
			if row.From != nil {
				if dep, found := deployments[row.From.DeploymentID]; found && dep.AppID == app.ID && dep.DeletedAt == nil {
					from = &dep
				}
			}
			s.readProjectWorkloadImpact(ctx, app, from, to, row.From != nil, &workloads[i])
		})
	}
	group.Wait()
}

func (s *server) readProjectWorkloadImpact(ctx context.Context, app state.App, from *state.Deployment, to state.Deployment, hasBaseline bool, out *api.ProjectReleaseImpactWorkload) {
	run := s.releaseDiffDatabaseRun(ctx, to)
	out.ReleaseTaskStatus = run.Status
	switch run.Status {
	case api.ReleaseDiffRunNotConfigured:
		out.Coverage.ReleaseTask = api.ProjectReleaseImpactNotApplicable
	case api.ReleaseDiffRunUnavailable, "":
		out.Coverage.ReleaseTask = api.ProjectReleaseImpactUnavailable
	case api.ReleaseDiffRunPending, api.ReleaseDiffRunQueued, api.ReleaseDiffRunRunning, api.ReleaseDiffRunRestoring:
		out.Coverage.ReleaseTask = api.ProjectReleaseImpactPartial
	default:
		out.Coverage.ReleaseTask = api.ProjectReleaseImpactComplete
	}
	if !hasBaseline {
		return
	}
	var fromRuntime *state.DeploymentRuntimeConfig
	var fromMigration, toMigration state.ReleasePostgresBindings
	migrationApplicable := len(to.ReleaseCommand) > 0 && (from == nil || len(from.ReleaseCommand) > 0)
	if from != nil {
		contract := s.releaseDiffAPIContract(ctx, app, *from, to)
		out.Coverage.APIContract = api.ProjectReleaseImpactEvidence(contract.Status)
		out.APIBreakingCount = contract.BreakingCount
		for _, finding := range contract.Breaking {
			out.APIBreaking = append(out.APIBreaking, api.ProjectReleaseImpactBreakingChange{
				Kind: finding.Kind, Method: finding.Method, Path: finding.Path,
			})
		}
		fromRuntime = s.releaseDiffRuntimeConfig(ctx, from.ID)
		if migrationApplicable {
			fromMigration = s.releaseDiffTaskPostgres(ctx, *from)
		}
	}
	toRuntime := s.releaseDiffRuntimeConfig(ctx, to.ID)
	if migrationApplicable {
		toMigration = s.releaseDiffTaskPostgres(ctx, to)
	}
	bindings := releasediff.ComparePostgresInputs(fromRuntime, toRuntime, fromMigration, toMigration)
	out.Coverage.RuntimePostgres = addProjectPostgresSwitches("runtime", bindings.Runtime, out)
	if migrationApplicable {
		out.Coverage.MigrationPostgres = addProjectPostgresSwitches("migration", bindings.Migration, out)
	} else {
		out.Coverage.MigrationPostgres = api.ProjectReleaseImpactNotApplicable
	}
}

func addProjectPostgresSwitches(scope string, bindings api.ReleaseDiffPostgresBindings, out *api.ProjectReleaseImpactWorkload) api.ProjectReleaseImpactEvidence {
	if !bindings.FromKnown && !bindings.ToKnown {
		return api.ProjectReleaseImpactUnavailable
	}
	if !bindings.FromKnown || !bindings.ToKnown {
		return api.ProjectReleaseImpactPartial
	}
	for _, entry := range bindings.Items {
		if entry.DatabaseChanged && entry.From != nil && entry.To != nil {
			out.PostgresSwitches = append(out.PostgresSwitches, api.ProjectReleaseImpactPostgresSwitch{
				Scope: scope, Key: entry.Key, From: *entry.From, To: *entry.To,
			})
		}
	}
	return api.ProjectReleaseImpactComplete
}

func projectReleaseImpactSummary(membership string, workloads []api.ProjectReleaseImpactWorkload) *api.ProjectReleaseActivationImpact {
	out := &api.ProjectReleaseActivationImpact{Coverage: api.ProjectReleaseImpactComplete, Workloads: workloads}
	missing, observed := membership != api.ProjectActivationMembershipComplete, false
	for _, row := range workloads {
		out.FindingCount += row.APIBreakingCount + len(row.PostgresSwitches)
		if row.ReleaseTaskStatus == api.ReleaseDiffRunFailed || row.ReleaseTaskStatus == api.ReleaseDiffRunTimedOut {
			out.FindingCount++
		}
		for _, coverage := range []api.ProjectReleaseImpactEvidence{
			row.Coverage.APIContract, row.Coverage.RuntimePostgres, row.Coverage.MigrationPostgres, row.Coverage.ReleaseTask,
		} {
			missing = missing || coverage == api.ProjectReleaseImpactPartial || coverage == api.ProjectReleaseImpactUnavailable
			observed = observed || coverage == api.ProjectReleaseImpactComplete || coverage == api.ProjectReleaseImpactPartial
		}
	}
	if missing {
		out.Coverage = api.ProjectReleaseImpactPartial
		if !observed {
			out.Coverage = api.ProjectReleaseImpactUnavailable
		}
	}
	return out
}
