package sandboxes

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// privateAccess admits a session's private access (ADR-20261223130000 §1).
// Calling apps or a connector's services needs what cli_app needs: a caller that may read the
// account's apps, and no platform tenant.
func (h *Handler) privateAccess(r *http.Request, in *api.SandboxPrivate, a *agentstore.SandboxAdmission) *api.Problem {
	p, problem := api.NormalizeSandboxPrivate(in)
	if p == nil || problem != nil {
		return problem
	}
	if len(p.Apps) > 0 || len(p.Connectors) > 0 {
		if a.TenantID != "" || !a.AppReadAllowed {
			return linkedAppAccessDenied()
		}
		if _, key, _ := middleware.AccountFromContext(r); key != nil {
			a.CLIAppIssuerKeyID = key.ID
		}
	}
	a.Private = p
	return nil
}

// privateOff refuses private access this installation has not switched on.
func (h *Handler) privateOff(in *api.SandboxPrivate) *api.Problem {
	switch {
	case in == nil:
		return nil
	case len(in.Apps) > 0 && !h.PrivateApps:
		return privateDisabled("private.apps")
	case (in.Group != "" || in.Name != "") && !h.PrivateGroups:
		return privateDisabled("private.group")
	case len(in.Connectors) > 0 && !h.Connectors:
		return connectorsDisabled("private.connectors")
	}
	return nil
}

func privateDisabled(field string) *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxPrivateDisabled, "Private access is off",
		field+" is not on for this installation yet")
}

// privateStoreProblem maps the store's refusals of private access, nil for
// any other error.
func privateStoreProblem(err error) *api.Problem {
	var app *agentstore.SandboxPrivateAppError
	var limit *agentstore.LimitError
	var connector *agentstore.SandboxConnectorError
	switch {
	case errors.As(err, &connector):
		return connectorNotFound(connector.Connector)
	case errors.As(err, &app):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "App not found",
			"private.apps must name apps in your personal account; there is no app "+app.App)
	case errors.Is(err, agentstore.ErrSandboxPrivateNameTaken):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxPrivateNameTaken, "Name taken",
			"another session of the group uses this private.name; close it or pick another name")
	case errors.As(err, &limit) && limit.Limit == "SandboxPrivateGroupMax":
		return api.NewProblem(http.StatusConflict, api.CodeSandboxPrivateGroupFull, "Group full",
			"the group has as many sessions as it can hold; close one first").WithLimit(int64(limit.Max), int64(limit.Observed))
	}
	return nil
}

// privateView shows the default scope as production.
func privateView(p *api.SandboxPrivate) *api.SandboxPrivate {
	if p == nil {
		return nil
	}
	out := &api.SandboxPrivate{Group: p.Group, Name: p.Name, Connectors: p.Connectors}
	for _, a := range p.Apps {
		a.Environment = api.SandboxPrivateEnvironmentName(a.Environment)
		out.Apps = append(out.Apps, a)
	}
	return out
}
