package mcpmanagement

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const listProjectServicesTool = "gregale_list_project_services"

type projectServicesArgs struct {
	Project string `json:"project" jsonschema:"Project slug"`
}

type projectLogService struct {
	Service string `json:"service"`
	App     string `json:"app"`
}

type projectServicesView struct {
	Project  string              `json:"project"`
	Services []projectLogService `json:"services"`
}

type projectLogSnapshot struct {
	logSnapshot
	projectLogService
	Project string `json:"project"`
}

func registerProjectLogs(s *mcp.Server, m *management) {
	register(s, m, listProjectServicesTool, "List visible service names and app slugs in one project. Select a service by project and name in gregale_get_logs. Log access may require an exact deployment ID.", m.listProjectServices)
}

func (m *management) projectLogProject(ctx context.Context, slug string) (api.ProjectResponse, error) {
	if err := validateSegment(slug, "project"); err != nil {
		return api.ProjectResponse{}, err
	}
	if m.opts.agentKey && m.opts.AllowedApps != nil {
		return api.ProjectResponse{}, invalid("project_access_denied", "app-bound native keys must read logs by app slug")
	}
	p, err := m.client.GetProject(ctx, slug)
	if err != nil {
		return api.ProjectResponse{}, err
	}
	if p.ID == "" || p.Slug != slug {
		return api.ProjectResponse{}, invalid("invalid_response", "API returned an inconsistent project identity")
	}
	return p, nil
}

// A project response is inventory, not a grant. Do not expose a sibling
// outside app consent, and pin the app and parent project before any log read.
func (m *management) projectLogApp(ctx context.Context, projectID, slug string) (api.AppResponse, bool, error) {
	allowed := m.opts.AllowedApps[slug]
	if m.opts.AllowedApps != nil && allowed == "" {
		return api.AppResponse{}, false, nil
	}
	app, err := m.client.GetApp(ctx, slug)
	if err != nil {
		// Inventory and app records come from separate requests. A deleted
		// service should not prevent discovery of the remaining services.
		var problem *api.APIError
		if errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
			return app, false, nil
		}
		return app, false, err
	}
	return app, app.ID != "" && app.Slug == slug && app.ProjectID == projectID &&
		app.Status != "deleted" && (allowed == "" || app.ID == allowed), nil
}

func validProjectLogWorkload(w api.ProjectWorkloadResponse) bool {
	return w.Status != "deleted" && validateSegment(w.Slug, "app") == nil &&
		api.ValidServiceName(api.ServiceDNSName(w.WorkloadName))
}

func (m *management) listProjectServices(ctx context.Context, args projectServicesArgs) (any, error) {
	p, err := m.projectLogProject(ctx, args.Project)
	if err != nil {
		return nil, err
	}
	out := projectServicesView{Project: p.Slug, Services: []projectLogService{}}
	for _, w := range p.Workloads {
		if !validProjectLogWorkload(w) {
			continue
		}
		if m.opts.AllowedApps != nil {
			_, ok, err := m.projectLogApp(ctx, p.ID, w.Slug)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		out.Services = append(out.Services, projectLogService{Service: w.WorkloadName, App: w.Slug})
	}
	slices.SortFunc(out.Services, func(a, b projectLogService) int {
		if name := strings.Compare(api.ServiceDNSName(a.Service), api.ServiceDNSName(b.Service)); name != 0 {
			return name
		}
		return strings.Compare(a.App, b.App)
	})
	out.Services = slices.Compact(out.Services)
	return out, nil
}

func (m *management) resolveProjectLogService(ctx context.Context, project, service string) (api.ProjectResponse, projectLogService, api.AppResponse, error) {
	p, err := m.projectLogProject(ctx, project)
	if err != nil {
		return p, projectLogService{}, api.AppResponse{}, err
	}
	var selected projectLogService
	var app api.AppResponse
	for _, w := range p.Workloads {
		if !validProjectLogWorkload(w) || !api.SameServiceName(w.WorkloadName, service) {
			continue
		}
		candidate, ok, err := m.projectLogApp(ctx, p.ID, w.Slug)
		if err != nil {
			return p, projectLogService{}, api.AppResponse{}, err
		}
		if !ok {
			continue
		}
		if selected.App != "" && selected.App != w.Slug {
			return p, projectLogService{}, api.AppResponse{}, invalid("ambiguous_service", "more than one visible app has this service name; pick an app slug")
		}
		selected = projectLogService{Service: w.WorkloadName, App: w.Slug}
		app = candidate
	}
	if selected.App == "" {
		err = invalid("service_not_found", "no visible service has that name in this project; use gregale_list_project_services")
	}
	return p, selected, app, err
}

func (m *management) checkProjectLogDeployment(ctx context.Context, id, appID string) error {
	if id == "" {
		return nil
	}
	d, err := m.client.GetDeployment(ctx, id)
	if err != nil {
		return err
	}
	if !promotionServingMatches(d.ID, id) || d.AppID != appID {
		return invalid("deployment_mismatch", "deployment does not belong to the selected service")
	}
	return m.deploymentAccess(ctx, d)
}

func (m *management) getProjectServiceLogs(ctx context.Context, args logsArgs) (any, error) {
	if args.App != "" || args.Project == "" || !api.ValidServiceName(api.ServiceDNSName(args.Service)) {
		return nil, invalid("invalid_argument", "supply app by itself, or project and one valid service name")
	}
	if err := validateLogFilters(args); err != nil {
		return nil, err
	}
	if _, err := pageLimit(args.Limit); err != nil {
		return nil, err
	}
	p, selected, app, err := m.resolveProjectLogService(ctx, args.Project, args.Service)
	if err != nil {
		return nil, err
	}
	if err := m.checkProjectLogDeployment(ctx, args.DeploymentID, app.ID); err != nil {
		return nil, err
	}
	// This is the existing app log path, including output bounds, filters
	// and parked archive selection. Never read or wake other project apps.
	appArgs := args
	appArgs.App, appArgs.Project, appArgs.Service = selected.App, "", ""
	raw, err := m.getLogs(ctx, appArgs)
	if err != nil {
		return nil, err
	}
	snapshot, ok := raw.(logSnapshot)
	if !ok {
		return nil, invalid("invalid_response", "unexpected service log response")
	}
	return &guardedRead{value: projectLogSnapshot{logSnapshot: snapshot, projectLogService: selected, Project: p.Slug}, check: func(ctx context.Context) error {
		currentProject, currentService, currentApp, err := m.resolveProjectLogService(ctx, args.Project, args.Service)
		if err != nil {
			return err
		}
		if currentProject.ID != p.ID || currentService != selected || currentApp.ID != app.ID {
			return invalid("app_access_denied", "service identity changed while reading logs; discover the service again")
		}
		return m.checkProjectLogDeployment(ctx, args.DeploymentID, app.ID)
	}}, nil
}
