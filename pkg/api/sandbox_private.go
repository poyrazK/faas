package api

import (
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

// Private access of a sandbox session (ADR-20261223130000): calls to the
// account's internal apps by name, and to other sessions of a named group.
const (
	// SandboxPrivateGroupLabel is the label of a group session's name:
	// <name>.sandbox.internal. No app environment a session names may use it.
	SandboxPrivateGroupLabel = "sandbox"
	// SandboxPrivateGroupWildcard tells the guest that group names resolve.
	SandboxPrivateGroupWildcard = "*.sandbox.internal"
	// SandboxConnectorLabel is the label of a connector's service:
	// <service>.<connector>.connector.internal (ADR-20261226073706).
	SandboxConnectorLabel = "connector"
	// SandboxCallerHeader carries the calling session's id to an app. The
	// gateway sets it and removes any a guest sent.
	SandboxCallerHeader = "X-Faas-Caller-Sandbox"
)

// Codes of refused private access.
const (
	// CodeSandboxPrivateDisabled: private app calls or groups are not
	// switched on for this installation.
	CodeSandboxPrivateDisabled = "sandbox_private_disabled"
	// CodeSandboxPrivateUnavailable: the session's node or guest could not
	// start private access; the session ends with the reason.
	CodeSandboxPrivateUnavailable = "sandbox_private_unavailable"
	// CodeSandboxPrivateDenied: a session's private call was refused, or its
	// target cannot take it.
	CodeSandboxPrivateDenied = "sandbox_private_denied"
	// CodeSandboxPrivateNameTaken: another session of the group that has not
	// ended holds the name.
	CodeSandboxPrivateNameTaken = "sandbox_private_name_taken"
	// CodeSandboxPrivateGroupFull: the group holds SandboxPrivateGroupMax
	// sessions.
	CodeSandboxPrivateGroupFull = "sandbox_private_group_full"
)

// SandboxPrivateAppPorts are the ports an internal app answers a session on:
// 80, and the service proxy's own so an app's URL works unchanged.
var SandboxPrivateAppPorts = []int{80, 10081}

// SandboxPrivate is what a session may reach privately.
type SandboxPrivate struct {
	// Apps are the internal apps the session may call. Each must also list
	// the environment in its own sandbox_caller_environments.
	Apps []SandboxPrivateApp `json:"apps,omitempty"`
	// Group and Name join the session to a group of the account's sessions,
	// which reach it at <name>.sandbox.internal on any TCP port.
	Group string `json:"group,omitempty"`
	Name  string `json:"name,omitempty"`
	// Connectors are services of the account's own network the session may
	// reach through a connector that runs there (ADR-20261226073706).
	Connectors []SandboxPrivateConnector `json:"connectors,omitempty"`
}

// SandboxPrivateConnector is a connector and the services of it a session may
// reach.
type SandboxPrivateConnector struct {
	Connector string   `json:"connector"`
	Services  []string `json:"services"`
	// Hosts are the names the session connects to, in the order of Services,
	// in answers only.
	Hosts []string `json:"hosts,omitempty"`
}

// SandboxPrivateApp is one app environment a session may call.
type SandboxPrivateApp struct {
	App string `json:"app"`
	// Environment is the app's environment; empty is production.
	Environment string `json:"environment,omitempty"`
	// Host is the name the session calls, in answers only.
	Host string `json:"host,omitempty"`
}

var sandboxPrivateNameRe = lazyregexp.New(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidSandboxPrivateName reports whether s can be a group or a session's
// name in one: a DNS label.
func ValidSandboxPrivateName(s string) bool { return sandboxPrivateNameRe.MatchString(s) }

// SandboxPrivateAppHost is the name a session calls an app environment by.
func SandboxPrivateAppHost(app, environment string) string {
	if environment == "" || environment == DefaultEnvScope {
		return app + ".internal"
	}
	return app + "." + environment + ".internal"
}

// NormalizeSandboxPrivate validates p and fills in the defaults. It returns
// nil for a request that asks for nothing.
func NormalizeSandboxPrivate(p *SandboxPrivate) (*SandboxPrivate, *Problem) {
	if p == nil || len(p.Apps) == 0 && p.Group == "" && p.Name == "" && len(p.Connectors) == 0 {
		return nil, nil
	}
	if len(p.Apps) > SandboxPrivateAppsMax {
		return nil, ErrValidation(fmt.Sprintf("private.apps has %d apps; a session may name at most %d", len(p.Apps), SandboxPrivateAppsMax))
	}
	out := &SandboxPrivate{Group: p.Group, Name: p.Name}
	for i, a := range p.Apps {
		if !ValidAppSlug(a.App) {
			return nil, ErrValidation(fmt.Sprintf("private.apps[%d].app %q is not an app name", i, a.App))
		}
		environment, problem := sandboxPrivateEnvironment(a.Environment)
		if problem != nil {
			return nil, problem
		}
		grant := SandboxPrivateApp{App: a.App, Environment: environment, Host: SandboxPrivateAppHost(a.App, environment)}
		if slices.Contains(out.Apps, grant) {
			return nil, ErrValidation(fmt.Sprintf("private.apps names %s twice", grant.Host))
		}
		out.Apps = append(out.Apps, grant)
	}
	if (p.Group == "") != (p.Name == "") {
		return nil, ErrValidation("private.group and private.name go together")
	}
	if p.Group != "" && (!ValidSandboxPrivateName(p.Group) || !ValidSandboxPrivateName(p.Name)) {
		return nil, ErrValidation("private.group and private.name are 1 to 63 lowercase letters, digits and inner hyphens")
	}
	var problem *Problem
	out.Connectors, problem = normalizeSandboxConnectors(p.Connectors)
	if problem != nil {
		return nil, problem
	}
	return out, nil
}

// sandboxPrivateEnvironment returns the stored scope of an environment name.
func sandboxPrivateEnvironment(name string) (string, *Problem) {
	if name == "" || name == sandboxProductionEnvironment {
		return DefaultEnvScope, nil
	}
	if problem := ValidateScope(name); problem != nil {
		return "", problem
	}
	if name == SandboxPrivateGroupLabel || name == PreviewEnvScope {
		return "", ErrValidation(fmt.Sprintf("sandboxes cannot call the environment %q", name))
	}
	return name, nil
}

const sandboxProductionEnvironment = "production"

// SandboxPrivateEnvironmentName is a stored scope as the API shows it.
func SandboxPrivateEnvironmentName(scope string) string {
	if scope == DefaultEnvScope {
		return sandboxProductionEnvironment
	}
	return scope
}

// NormalizeSandboxCallerEnvironments validates an app's
// sandbox_caller_environments: the environments that accept calls from
// sandbox sessions. It sorts them, drops repeats and returns production as
// the default scope.
func NormalizeSandboxCallerEnvironments(names []string) ([]string, *Problem) {
	if len(names) > SandboxCallerEnvironmentsMax {
		return nil, ErrValidation(fmt.Sprintf("sandbox_caller_environments has %d environments; an app may list at most %d", len(names), SandboxCallerEnvironmentsMax))
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		environment, problem := sandboxPrivateEnvironment(name)
		if problem != nil {
			return nil, problem
		}
		out = append(out, environment)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}
