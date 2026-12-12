package api

import (
	"fmt"
	"slices"
	"strings"
)

// NormalizeAgentRunScopes checks the scopes a keyless CI run asks for
// (ADR-20261211105719 amendment 1) against its agent key's scopes and returns
// what the run token keeps. Each must be a scope the key has. The run always
// keeps agent and apps:read when the key has them: they make the key an agent
// connection. Asking for none returns nil, which is all of the key's scopes.
func NormalizeAgentRunScopes(requested, keyScopes []string) ([]string, error) {
	if len(requested) == 0 {
		return nil, nil
	}
	if len(requested) > AgentRunScopesMax {
		return nil, fmt.Errorf("at most %d scopes, got %d", AgentRunScopesMax, len(requested))
	}
	out := make([]string, 0, len(requested)+2)
	for _, s := range []string{ScopeAgent, ScopeAppsRead} {
		if slices.Contains(keyScopes, s) {
			out = append(out, s)
		}
	}
	for _, s := range requested {
		s = strings.TrimSpace(s)
		if !slices.Contains(keyScopes, s) {
			return nil, fmt.Errorf("scope %q is not one of the agent connection's scopes (%s); a run can only narrow them",
				s, strings.Join(keyScopes, ", "))
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

// NarrowAgentRunScopes is what a request made with a keyless CI run token may
// do: the agent key's current scopes that are also the run's. A run that asked
// for none (nil runScopes) gets all of the key's. Scopes the key loses after
// the exchange are lost to the run too, and scopes it gains are not gained.
func NarrowAgentRunScopes(keyScopes, runScopes []string) []string {
	if len(runScopes) == 0 {
		return keyScopes
	}
	out := make([]string, 0, len(keyScopes))
	for _, s := range keyScopes {
		if slices.Contains(runScopes, s) {
			out = append(out, s)
		}
	}
	return out
}
