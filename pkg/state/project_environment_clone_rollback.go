package state

import "context"

// RollbackProjectEnvironmentClone removes an environment created by a failed
// clone saga. It refuses to remove an environment with deployments,
// resource-managed secrets, or scoped anomaly rules.
func (m *MemStore) RollbackProjectEnvironmentClone(_ context.Context, accountID, projectID, slug string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	project, ok := m.projects[projectID]
	if !ok || project.AccountID != accountID {
		return ErrNotFound
	}
	var environmentID string
	for id, candidate := range m.projectEnvironments {
		if candidate.AccountID == accountID && candidate.ProjectID == projectID && candidate.Slug == slug {
			environmentID = id
			break
		}
	}
	if environmentID == "" {
		return ErrNotFound
	}
	if slug == "production" {
		return ErrConflict
	}

	for _, app := range m.apps {
		if app.ProjectID != projectID {
			continue
		}
		for _, deployment := range m.deployments {
			if deployment.AppID == app.ID && normalizedDeploymentScope(deployment.Scope) == slug {
				return ErrConflict
			}
		}
		for key, secret := range m.secrets {
			if key.AppID == app.ID && secret.Scope == slug &&
				(secret.ManagedPostgresBindingID != "" || secret.ManagedObjectStorageCredentialID != "") {
				return ErrConflict
			}
		}
	}

	for _, rule := range m.alertRules {
		if rule.EnvironmentScopeID == environmentID {
			return ErrConflict
		}
	}

	if err := m.validateEnvironmentInvocationCleanupLocked(environmentID); err != nil {
		return err
	}

	m.deleteEnvironmentInvocationsLocked(environmentID)

	for key, env := range m.envs {
		if env.Scope == slug {
			if app, ok := m.apps[key.AppID]; ok && app.ProjectID == projectID {
				delete(m.envs, key)
			}
		}
	}
	for key, secret := range m.secrets {
		if secret.Scope == slug {
			if app, ok := m.apps[key.AppID]; ok && app.ProjectID == projectID {
				m.deleteRuntimeAppSecretLocked(key)
			}
		}
	}
	m.deleteEnvironmentWorkloadSpecsLocked(environmentID)
	m.deleteRuntimeScalingEnvironmentLocked(environmentID)
	delete(m.featureFlagVersions, environmentID)
	m.deleteEnvironmentSecretRefsLocked("", environmentID)
	delete(m.projectEnvironmentSecretChanges, environmentID)
	m.deleteSecretRotationPoliciesOfEnvironmentLocked(m.projectEnvironments[environmentID])
	delete(m.projectEnvironments, environmentID)
	delete(m.projectEnvironmentConfigs, projectEnvironmentConfigKey(projectID, slug))
	m.deleteProjectEnvironmentSecretsLocked(projectID, slug)
	for key, policy := range m.projectEnvironmentRoutePolicies {
		if policy.ProjectID == projectID && policy.EnvironmentSlug == slug {
			delete(m.projectEnvironmentRoutePolicies, key)
		}
	}
	for id, approval := range m.projectEnvironmentApprovals {
		if approval.AccountID == accountID && approval.ProjectSlug == project.Slug && approval.EnvironmentSlug == slug {
			delete(m.projectEnvironmentApprovals, id)
		}
	}
	return nil
}
