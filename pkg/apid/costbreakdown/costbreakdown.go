// Package costbreakdown groups a usage costs report by project, by the
// member who created each app, or by the member who deployed what ran
// (ADR-20261203075738).
package costbreakdown

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store reads the rows a breakdown names.
type Store interface {
	AppByID(ctx context.Context, id string) (state.App, error)
	ProjectByID(ctx context.Context, projectID string) (state.Project, error)
	DeploymentByID(ctx context.Context, id string) (state.Deployment, error)
	AccountsByIDs(ctx context.Context, ids []string) (map[string]state.Account, error)
}

// Group names shown for buckets that are not a project or a member.
const (
	NameNoProject  = "No project"
	NameJobs       = "Jobs"
	NameDeletedApp = "Deleted app"
	NameDeleted    = "Deleted account"
	NameUnknown    = "unknown"
	// NameAccount is usage billed to the account rather than to an app or a
	// job: object storage.
	NameAccount = "Account-wide (object storage)"
	// NameNoDeployment is app usage that names no deployment that still
	// exists: caches, previews and sandboxes, or a deleted app.
	NameNoDeployment = "No deployment"
)

// ParseBy validates a ?by= value: empty (no breakdown) or one of the
// api.FinancialCostsBy* groupings.
func ParseBy(by string) *api.Problem {
	switch by {
	case "", api.FinancialCostsByProject, api.FinancialCostsByCreator, api.FinancialCostsByDeployer:
		return nil
	}
	return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Unknown cost grouping",
		fmt.Sprintf("by must be %s, %s or %s", api.FinancialCostsByProject, api.FinancialCostsByCreator, api.FinancialCostsByDeployer))
}

// NamesMembers reports whether a grouping shows members, which an
// organization shows only to owner, admin and billing members.
func NamesMembers(by string) bool {
	return by == api.FinancialCostsByCreator || by == api.FinancialCostsByDeployer
}

// Build groups report by by. It reads each app, project and deployment the
// report names at most once.
func Build(ctx context.Context, store Store, report api.FinancialCostsResponse, by string) (*api.FinancialCostBreakdown, error) {
	r := resolver{ctx: ctx, store: store, apps: map[string]*state.App{}, projects: map[string]*state.Project{}, deployments: map[string]*state.Deployment{}}
	var accountIDs []string
	seen := map[string]bool{}
	for _, meter := range report.Meters {
		for _, contract := range meter.Accrued.Contracts {
			for _, allocation := range contract.Allocations {
				id, err := r.memberOf(by, allocation.Attribution)
				if err != nil {
					return nil, err
				}
				if id != "" && !seen[id] {
					seen[id] = true
					accountIDs = append(accountIDs, id)
				}
			}
		}
	}
	accounts := map[string]state.Account{}
	if len(accountIDs) > 0 {
		var err error
		if accounts, err = store.AccountsByIDs(ctx, accountIDs); err != nil {
			return nil, fmt.Errorf("costbreakdown: read members: %w", err)
		}
	}
	r.accounts = accounts
	var failed error
	out := billing.BreakdownFinancialCosts(report, by, func(a financial.Attribution) billing.CostGroupKey {
		key, err := r.group(by, a)
		if err != nil && failed == nil {
			failed = err
		}
		return key
	})
	if failed != nil {
		return nil, failed
	}
	return out, nil
}

type resolver struct {
	ctx         context.Context
	store       Store
	apps        map[string]*state.App // nil value: the app is gone
	projects    map[string]*state.Project
	deployments map[string]*state.Deployment
	accounts    map[string]state.Account
}

// memberOf is the account a member grouping puts the allocation under, or ""
// when it is not a member's.
func (r *resolver) memberOf(by string, a financial.Attribution) (string, error) {
	switch by {
	case api.FinancialCostsByCreator:
		app, err := r.app(a.AppID)
		if err != nil || app == nil {
			return "", err
		}
		return app.AccountID, nil
	case api.FinancialCostsByDeployer:
		if a.AppID == "" {
			return "", nil
		}
		dep, err := r.deployment(a.DeploymentID)
		if err != nil || dep == nil {
			return "", err
		}
		return dep.DeployedByUserID, nil
	}
	return "", nil
}

func (r *resolver) group(by string, a financial.Attribution) (billing.CostGroupKey, error) {
	if a.AppID == "" && a.JobID == "" {
		return billing.CostGroupKey{Name: NameAccount, Kind: api.FinancialCostGroupAccount}, nil
	}
	if by == api.FinancialCostsByProject {
		if a.ProjectID == "" {
			return billing.CostGroupKey{Name: NameNoProject, Kind: api.FinancialCostGroupNone}, nil
		}
		project, err := r.project(a.ProjectID)
		if err != nil {
			return billing.CostGroupKey{}, err
		}
		name := a.ProjectID
		if project != nil {
			name = project.Slug
		}
		return billing.CostGroupKey{ID: a.ProjectID, Name: name, Kind: api.FinancialCostGroupProject}, nil
	}
	if a.AppID == "" {
		return billing.CostGroupKey{Name: NameJobs, Kind: api.FinancialCostGroupJob}, nil
	}
	if by == api.FinancialCostsByCreator {
		app, err := r.app(a.AppID)
		if err != nil {
			return billing.CostGroupKey{}, err
		}
		if app == nil {
			return billing.CostGroupKey{Name: NameDeletedApp, Kind: api.FinancialCostGroupDeleted}, nil
		}
		return r.member(app.AccountID), nil
	}
	dep, err := r.deployment(a.DeploymentID)
	if err != nil {
		return billing.CostGroupKey{}, err
	}
	if dep == nil {
		return billing.CostGroupKey{Name: NameNoDeployment, Kind: api.FinancialCostGroupNone}, nil
	}
	if dep.DeployedByUserID == "" {
		via := NameUnknown
		if dep.DeployedVia != "" {
			via = dep.DeployedVia
		}
		return billing.CostGroupKey{Name: via, Kind: api.FinancialCostGroupAutomation}, nil
	}
	return r.member(dep.DeployedByUserID), nil
}

func (r *resolver) member(accountID string) billing.CostGroupKey {
	if acct, ok := r.accounts[accountID]; ok {
		return billing.CostGroupKey{ID: accountID, Name: acct.Email, Kind: api.FinancialCostGroupMember}
	}
	// Erased accounts share one row: the CLI and dashboard print no ID, so
	// separate rows of the same name could not be told apart.
	return billing.CostGroupKey{Name: NameDeleted, Kind: api.FinancialCostGroupDeleted}
}

func (r *resolver) app(id string) (*state.App, error) {
	if id == "" {
		return nil, nil
	}
	if app, ok := r.apps[id]; ok {
		return app, nil
	}
	app, err := r.store.AppByID(r.ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		r.apps[id] = nil
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("costbreakdown: read app: %w", err)
	}
	r.apps[id] = &app
	return &app, nil
}

func (r *resolver) project(id string) (*state.Project, error) {
	if project, ok := r.projects[id]; ok {
		return project, nil
	}
	project, err := r.store.ProjectByID(r.ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		r.projects[id] = nil
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("costbreakdown: read project: %w", err)
	}
	r.projects[id] = &project
	return &project, nil
}

func (r *resolver) deployment(id string) (*state.Deployment, error) {
	if id == "" {
		return nil, nil
	}
	if dep, ok := r.deployments[id]; ok {
		return dep, nil
	}
	dep, err := r.store.DeploymentByID(r.ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		r.deployments[id] = nil
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("costbreakdown: read deployment: %w", err)
	}
	r.deployments[id] = &dep
	return &dep, nil
}
