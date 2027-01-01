package apidserver

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func serviceCallersForCreate(raw *[]string) (*[]string, *api.Problem) {
	if raw == nil {
		return nil, nil
	}
	callers, err := api.NormalizeAllowedServiceCallers(*raw)
	if err != nil {
		return nil, api.ErrValidation(err.Error())
	}
	return &callers, nil
}

// serviceCallersForPatch preserves omitted, null, and array as distinct
// states. A pointer-to-slice DTO would collapse omitted and explicit null.
func serviceCallersForPatch(raw json.RawMessage) (*[]string, bool, *api.Problem) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, true, nil
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		return nil, true, api.ErrValidation(fmt.Sprintf("allowed_service_callers must be an array of app names or null: %v", err))
	}
	callers, err := api.NormalizeAllowedServiceCallers(names)
	if err != nil {
		return nil, true, api.ErrValidation(err.Error())
	}
	return &callers, true, nil
}

func serviceCallScopesForCreate(raw *api.ServiceCallerScopes) (*api.ServiceCallerScopes, *api.Problem) {
	if raw == nil {
		return nil, nil
	}
	scopes, err := api.NormalizeServiceCallerScopes(*raw)
	if err != nil {
		return nil, api.ErrValidation(err.Error())
	}
	return &scopes, nil
}

func serviceCallScopesForPatch(raw json.RawMessage) (*api.ServiceCallerScopes, bool, *api.Problem) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, true, nil
	}
	var input api.ServiceCallerScopes
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, true, api.ErrValidation(fmt.Sprintf("allowed_service_call_scopes must be an object mapping app names to methods and path_prefixes, or null: %v", err))
	}
	scopes, err := api.NormalizeServiceCallerScopes(input)
	if err != nil {
		return nil, true, api.ErrValidation(err.Error())
	}
	return &scopes, true, nil
}

// sandboxEnvironments are an app's lists of the environments that take part in
// private calls of sandboxes and hosted agents, as a create or PATCH sent them. A nil one was left
// out (ADR-20261223130000 §1, ADR-20261225075804).
type sandboxEnvironments struct{ callers, tenantCallers, targets, agentCallers *[]string }

func (l sandboxEnvironments) fields() []sandboxEnvironmentsField {
	return []sandboxEnvironmentsField{
		{"sandbox_caller_environments", l.callers, func(m *state.AppManifest) *[]string { return &m.SandboxCallerEnvironments }},
		{"tenant_sandbox_caller_environments", l.tenantCallers, func(m *state.AppManifest) *[]string { return &m.TenantSandboxCallerEnvironments }},
		{"sandbox_target_environments", l.targets, func(m *state.AppManifest) *[]string { return &m.SandboxTargetEnvironments }},
		{"agent_caller_environments", l.agentCallers, func(m *state.AppManifest) *[]string { return &m.AgentCallerEnvironments }},
	}
}

type sandboxEnvironmentsField struct {
	name   string
	sent   *[]string
	stored func(*state.AppManifest) *[]string
}

func (l sandboxEnvironments) set() bool {
	return l.callers != nil || l.tenantCallers != nil || l.targets != nil || l.agentCallers != nil
}

// normalized checks the lists that were sent and returns them as the scopes
// to store. A PATCH may select an environment; the lists are the whole app's,
// so they refuse one.
func (l sandboxEnvironments) normalized(environment string) (func(*state.AppManifest), *api.Problem) {
	scopes := map[string][]string{}
	for _, f := range l.fields() {
		if f.sent == nil {
			continue
		}
		if environment != "" {
			return nil, api.ErrValidation(f.name + " is one list for the whole app and names the environments itself; send it without ?environment=")
		}
		var problem *api.Problem
		if len(*f.sent) == 0 {
			scopes[f.name] = nil
		} else if scopes[f.name], problem = api.NormalizeSandboxEnvironments(f.name, *f.sent); problem != nil {
			return nil, problem
		}
	}
	return func(m *state.AppManifest) {
		for _, f := range l.fields() {
			if f.sent != nil {
				*f.stored(m) = scopes[f.name]
			}
		}
	}, nil
}

// changes calls add with each list that was sent, before and after.
func (l sandboxEnvironments) changes(before, after state.AppManifest, add func(field string, before, after any)) {
	for _, f := range l.fields() {
		if f.sent != nil {
			add(f.name, sandboxCallersView(*f.stored(&before)), sandboxCallersView(*f.stored(&after)))
		}
	}
}

// sandboxCallersView shows the default scope as production.
func sandboxCallersView(scopes []string) []string {
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		out = append(out, api.SandboxPrivateEnvironmentName(scope))
	}
	return out
}
