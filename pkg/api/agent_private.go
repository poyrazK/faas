package api

import (
	"fmt"
	"slices"
	"strings"
)

// Private access of a hosted agent run (ADR-20261230130000): direct calls to
// the account's internal apps, and to services of its own network behind a
// connector.
const (
	// AgentRunCallerHeader and AgentCallerHeader carry the calling run's id
	// and its agent's name to an app. The gateway sets them and removes any a
	// guest sent.
	AgentRunCallerHeader = "X-Faas-Caller-Agent-Run"
	AgentCallerHeader    = "X-Faas-Caller-Agent"

	// CodeAgentPrivateDenied: a run's private call was refused, or its target
	// cannot take it.
	CodeAgentPrivateDenied = "agent_private_denied"
)

// AgentPrivateAccess is what a version's runs may reach privately. No call
// waits for approval: a run that may not make one is refused.
type AgentPrivateAccess struct {
	Apps       []AgentPrivateApp       `json:"apps,omitempty"`
	Connectors []AgentPrivateConnector `json:"connectors,omitempty"`
}

// AgentPrivateApp is one app environment the runs may call over HTTP. The app
// must also list the environment in its own agent_caller_environments.
type AgentPrivateApp struct {
	App string `json:"app"`
	// Environment is the app's environment; empty is production.
	Environment string `json:"environment,omitempty"`
	// ReadOnly allows only GET, HEAD and OPTIONS. Once a run has read outside
	// content, every app is read-only to it.
	ReadOnly bool `json:"read_only,omitempty"`
	// Trusted says the app's answers hold nothing an outsider wrote. Any other
	// app's answers count as outside content.
	Trusted bool `json:"trusted,omitempty"`
}

// Host is the name a run calls the app by.
func (a AgentPrivateApp) Host() string { return SandboxPrivateAppHost(a.App, a.Environment) }

// AgentPrivateConnector is a connector and the services of it the runs may
// connect to over TCP. Gregale cannot see what such a connection does, so an
// entry says it: ReadOnly, Trusted or both.
type AgentPrivateConnector struct {
	Connector string   `json:"connector"`
	Services  []string `json:"services"`
	// ReadOnly says the services refuse every change themselves, as a
	// database does to a user that may only read. Any other service is closed
	// to a run that has read outside content.
	ReadOnly bool `json:"read_only,omitempty"`
	// Trusted says the services hold nothing an outsider wrote.
	Trusted bool `json:"trusted,omitempty"`
}

// Hosts are the names a run connects to, in the order of Services.
func (c AgentPrivateConnector) Hosts() []string {
	out := make([]string, 0, len(c.Services))
	for _, service := range c.Services {
		out = append(out, SandboxConnectorHost(service, c.Connector))
	}
	return out
}

// Hosts are every name a run resolves.
func (p *AgentPrivateAccess) Hosts() []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, a := range p.Apps {
		out = append(out, a.Host())
	}
	for _, c := range p.Connectors {
		out = append(out, c.Hosts()...)
	}
	return out
}

// App is the grant of an app environment.
func (p *AgentPrivateAccess) App(app, environment string) (AgentPrivateApp, bool) {
	if p == nil {
		return AgentPrivateApp{}, false
	}
	i := slices.IndexFunc(p.Apps, func(a AgentPrivateApp) bool {
		return a.App == app && scopeOf(a.Environment) == scopeOf(environment)
	})
	if i < 0 {
		return AgentPrivateApp{}, false
	}
	return p.Apps[i], true
}

// Service is the grant of a connector's service.
func (p *AgentPrivateAccess) Service(service, connector string) (AgentPrivateConnector, bool) {
	if p == nil {
		return AgentPrivateConnector{}, false
	}
	i := slices.IndexFunc(p.Connectors, func(c AgentPrivateConnector) bool {
		return c.Connector == connector && slices.Contains(c.Services, service)
	})
	if i < 0 {
		return AgentPrivateConnector{}, false
	}
	return p.Connectors[i], true
}

// ReadsOnly is the access of a run that must change nothing, such as a test:
// every app read-only, and only the connectors that refuse changes.
func (p *AgentPrivateAccess) ReadsOnly() *AgentPrivateAccess {
	if p == nil {
		return nil
	}
	var out AgentPrivateAccess
	for _, a := range p.Apps {
		a.ReadOnly = true
		out.Apps = append(out.Apps, a)
	}
	for _, c := range p.Connectors {
		if c.ReadOnly {
			out.Connectors = append(out.Connectors, c)
		}
	}
	if len(out.Apps)+len(out.Connectors) == 0 {
		return nil
	}
	return &out
}

func scopeOf(environment string) string {
	if environment == "" || environment == sandboxProductionEnvironment {
		return DefaultEnvScope
	}
	return environment
}

// NormalizeAgentPrivate validates p, nil for a version that asks for nothing.
// Production is stored as an empty environment.
func NormalizeAgentPrivate(p *AgentPrivateAccess) (*AgentPrivateAccess, *Problem) {
	if p == nil || len(p.Apps)+len(p.Connectors) == 0 {
		return nil, nil
	}
	const field = "capability_policy.private"
	if len(p.Apps) > SandboxPrivateAppsMax {
		return nil, ErrValidation(fmt.Sprintf("%s.apps has %d apps; an agent may name at most %d", field, len(p.Apps), SandboxPrivateAppsMax))
	}
	var out AgentPrivateAccess
	for i, a := range p.Apps {
		if !ValidAppSlug(a.App) {
			return nil, ErrValidation(fmt.Sprintf("%s.apps[%d].app %q is not an app name", field, i, a.App))
		}
		scope, problem := sandboxPrivateEnvironment(a.Environment)
		if problem != nil {
			return nil, problem
		}
		if a.Environment = scope; scope == DefaultEnvScope {
			a.Environment = ""
		}
		if _, twice := out.App(a.App, a.Environment); twice {
			return nil, ErrValidation(fmt.Sprintf("%s.apps names %s twice", field, a.Host()))
		}
		out.Apps = append(out.Apps, a)
	}
	connectors := make([]SandboxPrivateConnector, 0, len(p.Connectors))
	for i, c := range p.Connectors {
		if !c.ReadOnly && !c.Trusted {
			return nil, ErrValidation(fmt.Sprintf("%s.connectors[%d] must say read_only (the services refuse every change), trusted (they hold nothing an outsider wrote), or both: "+
				"Gregale cannot see what a connection reads or changes", field, i))
		}
		connectors = append(connectors, SandboxPrivateConnector{Connector: c.Connector, Services: c.Services})
	}
	normal, problem := normalizeSandboxConnectors(connectors)
	if problem != nil {
		problem.Detail = strings.ReplaceAll(problem.Detail, "private.connectors", field+".connectors")
		return nil, problem
	}
	for i, c := range normal {
		out.Connectors = append(out.Connectors, AgentPrivateConnector{Connector: c.Connector, Services: c.Services,
			ReadOnly: p.Connectors[i].ReadOnly, Trusted: p.Connectors[i].Trusted})
	}
	return &out, nil
}
