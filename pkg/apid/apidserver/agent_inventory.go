// adr: 20261216171000
package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/apid/agentinspect"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) agentInventoryAccess(r *http.Request, c agents.CallbackCaller) *agents.InventoryAccess {
	p, ok := httpkit.PrincipalFrom(r)
	if !ok || p.Key == nil || c.AppID != "" || p.Key.AppID != "" || p.Key.AccountID != c.Account.ID ||
		p.Key.PlatformTenantID != "" || p.Key.HostingSiteID != "" || agentconnections.Kind(*p.Key) == "" {
		return nil
	}
	acct, key := c.Account, *p.Key
	admin := httpkit.APIKeyCarriesScope(key, api.ScopeAdmin)
	if !admin && !httpkit.APIKeyCarriesScope(key, api.ScopeAppsRead) {
		return nil
	}
	actor := actorAccount(r, acct)
	a := &agents.InventoryAccess{
		Allowed: func(route string) bool { return s.capGate == nil || s.capGate.Allowed(route, flagSubject(r, acct)) },
		Apps: func(ctx context.Context) ([]state.App, error) {
			rows, err := s.store.ListApps(ctx, acct.ID)
			if err != nil {
				return nil, err
			}
			return appaccess.VisibleAppsContext(ctx, s.store, actor, rows)
		},
		Projects: func(ctx context.Context) ([]state.Project, error) {
			return s.visibleAgentProjects(ctx, acct, actor, &key)
		},
		Environments: func(ctx context.Context, project state.Project) ([]state.ProjectEnvironment, error) {
			fresh, err := s.store.ProjectBySlug(ctx, acct.ID, project.Slug)
			if err != nil || fresh.ID != project.ID || fresh.OrgID != project.OrgID {
				return nil, state.ErrNotFound
			}
			visible, err := projectaccess.Visible(ctx, s.store, actor, &key, fresh)
			if err != nil || !visible {
				return nil, state.ErrNotFound
			}
			return s.store.ListProjectEnvironments(ctx, acct.ID, fresh.ID)
		},
		Budget: func(ctx context.Context, app state.App) (agents.AgentBudget, error) {
			return s.inventoryBudget(ctx, key, app)
		},
		Capacity: func(app state.App) (int, int) { return appFloor(app), appRAM(app.RAMMB, acct.Plan) },
		Estimate: func(app state.App, minimum, maximum int) (int64, int64, *api.Problem) {
			next := agents.ScalingBounds(statePolicyToDTO(app.ScalingPolicy), minimum, maximum)
			req := api.UpdateAppRequest{ScalingPolicy: &next, SetScalingPolicy: true}
			if p := validateUpdateApp(&req, acct, api.MustLimitsFor(acct.Plan), app); p != nil {
				return 0, 0, p
			}
			before, after := appUpdateCost(acct.Plan, app, req, app.RAMMB)
			return before, after, nil
		},
	}
	s.bindAgentInspection(a, acct, admin || httpkit.APIKeyCarriesScope(key, api.ScopeUsageRead))
	return a
}

func (s *server) visibleAgentProjects(ctx context.Context, acct, actor state.Account, key *state.APIKey) ([]state.Project, error) {
	projects, err := s.store.ListProjectsForAccount(ctx, acct.ID)
	if err != nil {
		return nil, err
	}
	var out []state.Project
	for _, project := range projects {
		visible, err := projectaccess.Visible(ctx, s.store, actor, key, project)
		if err != nil {
			return nil, err
		}
		if visible {
			out = append(out, project)
		}
	}
	return out, nil
}

func (s *server) inventoryBudget(ctx context.Context, key state.APIKey, app state.App) (agents.AgentBudget, error) {
	// Never post a personal key's budget to a company inbox.
	if key.OrgID != app.OrgID {
		if key.OrgID != "" {
			return agents.AgentBudget{}, state.ErrNotFound
		}
		org, err := s.store.OrgByID(ctx, app.OrgID)
		if err != nil || !org.Personal || org.PersonalOwnerAccountID == nil || *org.PersonalOwnerAccountID != key.AccountID {
			return agents.AgentBudget{}, state.ErrNotFound
		}
	}
	budgets, ok := s.store.(state.AgentBudgetStore)
	if !ok {
		return agents.AgentBudget{}, state.ErrNotFound
	}
	owner, err := state.AppResourceAccount(ctx, s.store, state.App{AccountID: key.AccountID, OrgID: key.OrgID})
	if err != nil {
		return agents.AgentBudget{}, err
	}
	view, err := state.AgentBudgetFor(ctx, s.store, owner.Plan, key)
	if err != nil {
		return agents.AgentBudget{}, err
	}
	now := time.Now()
	spent, err := budgets.AgentBudgetSpent(ctx, key.ID, now)
	if err != nil {
		return agents.AgentBudget{}, err
	}
	result := agents.AgentBudget{Month: state.BudgetMonth(now).Format("2006-01"), Source: view.Source, SpentMillicents: spent}
	if view.Limited {
		result.LimitCents = &view.Cents
	}
	return result, nil
}

func (s *server) bindAgentInspection(a *agents.InventoryAccess, acct state.Account, usage bool) {
	deps := s.agentInspection()
	a.Resources = func(ctx context.Context, app state.App, kind, env string, limit, offset int) (api.AppResourceInventoryResponse, error) {
		q := url.Values{"kind": {kind}, "limit": {strconv.Itoa(limit)}, "offset": {strconv.Itoa(offset)}}
		if env != "" {
			q.Set("environment", env)
		}
		var result api.AppResourceInventoryResponse
		err := inspectAgentApp(ctx, acct, app, "resource-inventory", q, agentinspect.Inventory(deps), &result)
		return result, err
	}
	if usage {
		a.Costs = func(ctx context.Context, app state.App, month string) (api.AppCostsResponse, error) {
			q := url.Values{}
			if month != "" {
				q.Set("month", month)
			}
			var result api.AppCostsResponse
			err := inspectAgentApp(ctx, acct, app, "costs", q, agentinspect.Costs(deps), &result)
			return result, err
		}
	}
}

// Run only the two native inspection handlers, retaining the authenticated
// context and their identity rechecks. Never forward error bodies to an inbox.
func inspectAgentApp(ctx context.Context, acct state.Account, app state.App, suffix string, q url.Values, handler httpkit.AccountHandler, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/v1/apps/"+app.Slug+"/"+suffix, nil)
	if err != nil {
		return err
	}
	req.SetPathValue("slug", app.Slug)
	req.Pattern = "GET /v1/apps/{slug}/" + suffix
	req.URL.RawQuery = q.Encode()
	rec := httptest.NewRecorder()
	handler(rec, req, acct)
	if rec.Code != http.StatusOK {
		return state.ErrNotFound
	}
	return json.Unmarshal(rec.Body.Bytes(), out)
}
