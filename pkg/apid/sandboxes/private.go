package sandboxes

import (
	"cmp"
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// privateAccess admits a session's private access (ADR-20261223130000 §1).
// Naming apps, to call or to be called by, or a connector needs a caller that
// may read the account's apps, as cli_app does.
func (h *Handler) privateAccess(r *http.Request, in *api.SandboxPrivate, a *agentstore.SandboxAdmission) *api.Problem {
	p, problem := api.NormalizeSandboxPrivate(in)
	if p == nil || problem != nil {
		return problem
	}
	if len(p.Connectors) > 0 && a.TenantID != "" {
		// The customer's own network is not for their tenants' code, whatever
		// PrivateTenants says (ADR-20261226073706 §1).
		return linkedAppAccessDenied()
	}
	if len(p.Apps)+len(p.Callers)+len(p.Connectors) > 0 {
		if !a.AppReadAllowed {
			return linkedAppAccessDenied()
		}
		if a.TenantID != "" && !h.PrivateTenants {
			return privateDisabled("private access to apps in a platform tenant's session")
		}
		_, key, _ := middleware.AccountFromContext(r)
		if key != nil {
			a.CLIAppIssuerKeyID = key.ID
		}
		if problem := h.readableOrgApps(r.Context(), key, p, a); problem != nil {
			return problem
		}
	}
	a.Private = p
	return nil
}

// readableOrgApps records which organization apps p names that the caller may
// read. As everywhere, only the person reaches them: a browser session or the
// key of an interactive sign-in. An app left out is not found by the store. A
// tenant belongs to the account, so its sessions use only the account's apps.
func (h *Handler) readableOrgApps(ctx context.Context, key *state.APIKey, p *api.SandboxPrivate, a *agentstore.SandboxAdmission) *api.Problem {
	if !h.PrivateOrgApps || h.ReadableOrgApp == nil || a.TenantID != "" ||
		key != nil && !loginKeyActsAsPerson(ctx, h.Orgs, key, a.AccountID) {
		return nil
	}
	names := map[string]bool{}
	for _, app := range p.Apps {
		names[app.App] = true
	}
	for _, c := range p.Callers {
		names[c.App] = true
	}
	for name := range names {
		id, err := h.ReadableOrgApp(ctx, a.AccountID, name)
		if err != nil {
			if h.Log != nil {
				h.Log.Error("sandbox private access: read an organization's app", "app", name, "err", err)
			}
			return api.ErrCapacity("could not check access to an app; retry shortly")
		}
		if id != "" {
			a.ReadableOrgApps = append(a.ReadableOrgApps, id)
		}
	}
	return nil
}

// privateOff refuses private access this installation has not switched on, and
// apps, callers and groups for an account without the
// sandbox-private-networking flag (ADR-20261225075804 amendment 2).
func (h *Handler) privateOff(r *http.Request, acct state.Account, in *api.SandboxPrivate) *api.Problem {
	switch {
	case in == nil:
		return nil
	case len(in.Apps) > 0 && !h.PrivateApps:
		return privateDisabled("private.apps")
	case len(in.Callers) > 0 && !h.PrivateCallers:
		return privateDisabled("private.callers")
	case (in.Group != "" || in.Name != "") && !h.PrivateGroups:
		return privateDisabled("private.group")
	case len(in.Connectors) > 0 && !h.Connectors:
		return connectorsDisabled("private.connectors")
	case len(in.Apps)+len(in.Callers) > 0 || in.Group != "" || in.Name != "":
		if !h.capabilityOn(r, acct, privateNetworkingCapability) {
			return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxPrivateDisabled, "Private access is off",
				"private access to apps and other sandboxes is not on for this account yet")
		}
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
			cmp.Or(app.Field, "private.apps")+" names "+app.App+", which is not an app in your personal account or an organization's app you can read; an API key reaches only personal apps, so sign in for an organization's")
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
	out := &api.SandboxPrivate{Group: p.Group, Name: p.Name, Host: p.Host, Connectors: p.Connectors}
	for _, c := range p.Callers {
		c.Environment = api.SandboxPrivateEnvironmentName(c.Environment)
		out.Callers = append(out.Callers, c)
	}
	for _, a := range p.Apps {
		a.Environment = api.SandboxPrivateEnvironmentName(a.Environment)
		out.Apps = append(out.Apps, a)
	}
	return out
}
