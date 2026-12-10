package api

import (
	"fmt"
	"slices"
)

// App-agent tokens use the existing app-bound deploy-token principal. They
// cannot acquire account administration or a global resource-management scope.
func NormalizeAppAgentScopes(requested []string) ([]string, error) {
	if slices.Contains(requested, ScopeLogsRead) {
		if !IsAppLogsOnlyScope(requested) {
			return nil, fmt.Errorf("%s must be the only app token scope", ScopeLogsRead)
		}
		return []string{ScopeLogsRead}, nil
	}
	if len(requested) == 0 {
		requested = []string{ScopeAgent, ScopeAppsRead, ScopeDeployWrite}
	}
	if !slices.Contains(requested, ScopeAgent) {
		requested = append(slices.Clone(requested), ScopeAgent)
	}
	// Inspecting preview responses is explicit and is available only on the
	// app-bound token path. Account-wide key normalization never accepts it.
	inspect := slices.Contains(requested, ScopePreviewsRequest)
	if inspect {
		requested = slices.DeleteFunc(slices.Clone(requested), func(scope string) bool { return scope == ScopePreviewsRequest })
	}
	scopes, err := NormalizeCreateKeyScopes(requested)
	if err != nil {
		return nil, err
	}
	if inspect {
		scopes = append(scopes, ScopePreviewsRequest)
	}
	return scopes, ValidateDeployTokenScopes(scopes)
}

// IsAppLogsOnlyScope reports whether a credential has exactly the dedicated
// runtime logs permission, not a combination with metadata or writes.
func IsAppLogsOnlyScope(scopes []string) bool {
	return len(scopes) == 1 && scopes[0] == ScopeLogsRead
}

func ValidateDeployTokenScopes(scopes []string) error {
	if IsAppLogsOnlyScope(scopes) {
		return nil
	}
	agent := slices.Contains(scopes, ScopeAgent)
	for _, scope := range scopes {
		if scope == ScopeDeployWrite {
			continue
		}
		if agent && slices.Contains([]string{ScopeAgent, ScopeAppsRead, ScopeEnvWrite, ScopeSecretsRequest, ScopeStorageManage, ScopeUsageRead, ScopePreviewsRequest}, scope) {
			continue
		}
		return fmt.Errorf("unsupported app-bound token scope %q", scope)
	}
	if agent && !slices.Contains(scopes, ScopeAppsRead) {
		return fmt.Errorf("app-agent tokens require apps:read")
	}
	if len(scopes) == 0 {
		return fmt.Errorf("app-bound tokens require at least one scope")
	}
	return nil
}
