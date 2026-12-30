package state

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// RuntimeConfigInputs contains the non-secret values actually sent to vmmd
// and the versions of sealed values, never secret plaintext or ciphertext.
// Boundary is observed before reading the boot inputs, not inferred from the
// instance's admission/readiness time. Restores inherit the captured inputs.
type RuntimeConfigInputs struct {
	Scope                 string                `json:"scope"`
	Boundary              time.Time             `json:"boundary"`
	Variables             map[string]string     `json:"variables"`
	SecretVersions        map[string]int64      `json:"secret_versions"`
	SecretRefs            map[string]string     `json:"secret_refs"`
	SidecarSecretVersions map[string]int64      `json:"sidecar_secret_versions,omitempty"`
	AllSecrets            bool                  `json:"all_secrets"`
	ProjectConfig         *RuntimeProjectConfig `json:"project_config,omitempty"`
	// Nil denotes a receipt without inherited sealed input evidence.
	InheritedSecretKeys []string `json:"inherited_secret_keys,omitzero"`
}

type RuntimeConfigReceiptStore interface {
	RecordInstanceRuntimeConfigReceipt(context.Context, string, string, RuntimeConfigInputs) error
	InstanceRuntimeConfigReceipt(context.Context, string) (RuntimeConfigInputs, bool, error)
	SnapshotRuntimeConfigReceipt(context.Context, string) (RuntimeConfigInputs, bool, error)
	RuntimeConfigInputsFresh(context.Context, string, RuntimeConfigInputs) (bool, error)
	RuntimeConfigReceiptRequired(context.Context, string, string) (bool, error)
}

// RuntimeConfigReceiptPublisher makes readiness and its input evidence visible
// in one transaction, so a concurrent refresh cannot see a ready VM without
// its acknowledgement and retire a candidate that has just booted.
type RuntimeConfigReceiptPublisher interface {
	PublishInstanceRuntimeWithConfig(context.Context, string, string, string, string, int, string, RuntimeConfigInputs) (Instance, error)
}

func cloneRuntimeConfigInputs(inputs RuntimeConfigInputs) RuntimeConfigInputs {
	inputs.Variables, inputs.SecretVersions = maps.Clone(inputs.Variables), maps.Clone(inputs.SecretVersions)
	inputs.SecretRefs = maps.Clone(inputs.SecretRefs)
	inputs.SidecarSecretVersions = maps.Clone(inputs.SidecarSecretVersions)
	inputs.InheritedSecretKeys = slices.Clone(inputs.InheritedSecretKeys)
	if inputs.ProjectConfig != nil {
		config := *inputs.ProjectConfig
		inputs.ProjectConfig = &config
	}
	return inputs
}

func validateRuntimeConfigInputs(inputs RuntimeConfigInputs) error {
	if api.ValidateScope(inputs.Scope) != nil || inputs.Boundary.Before(time.Unix(0, 0)) || inputs.ProjectConfig != nil && !inputs.ProjectConfig.valid() {
		return ErrInvalidArgument
	}
	for key := range inputs.Variables {
		if api.ValidateEnvKey(key) != nil {
			return ErrInvalidArgument
		}
	}
	if inputs.InheritedSecretKeys != nil && inputs.ProjectConfig == nil {
		return ErrInvalidArgument
	}
	for _, key := range inputs.InheritedSecretKeys {
		if api.ValidateEnvKey(key) != nil {
			return ErrInvalidArgument
		}
	}
	for key, ref := range inputs.SecretRefs {
		if api.ValidateEnvKey(key) != nil || !ValidSecretReference(ref) {
			return ErrInvalidArgument
		}
	}
	for ref, version := range inputs.SecretVersions {
		scope, key, ok := strings.Cut(ref, "/")
		if !ok || api.ValidateScope(scope) != nil || api.ValidateEnvKey(key) != nil || version < 1 {
			return ErrInvalidArgument
		}
	}
	for ref, version := range inputs.SidecarSecretVersions {
		if version < 1 || inputs.SecretVersions[ref] != version {
			return ErrInvalidArgument
		}
	}
	for _, value := range []any{inputs.Variables, inputs.SecretVersions, inputs.SecretRefs, inputs.SidecarSecretVersions, inputs.InheritedSecretKeys} {
		raw, err := json.Marshal(value)
		if err != nil || len(raw) > api.EnvironmentGitOpsMaxDefinitionBytes {
			return ErrInvalidArgument
		}
	}
	return nil
}

type instanceRuntimeConfigReceipt struct {
	WakeID string
	Inputs RuntimeConfigInputs
}

func (m *MemStore) runtimeConfigReceiptRequiredLocked(appID, scope string) bool {
	for _, memory := range m.environmentGitOps {
		if memory.source.EnvironmentSlug != normalizedDeploymentScope(scope) {
			continue
		}
		for resource, id := range memory.resources {
			if id != appID {
				continue
			}
			for _, owner := range memory.owners {
				if owner.Resource == resource && owner.Manager == memory.source.ID && (strings.HasPrefix(owner.Path, "variables/") || strings.HasPrefix(owner.Path, "secret_refs/")) {
					return true
				}
			}
		}
		for _, effect := range memory.runtime {
			if effect.AppID == appID && effect.CompletedAt == nil {
				return true
			}
		}
	}
	return len(m.environmentSecretRefsLocked(appID, scope)) > 0 || len(m.environmentSecretSuppressionsLocked(appID, scope)) > 0
}

func (m *MemStore) RuntimeConfigReceiptRequired(_ context.Context, appID, scope string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runtimeConfigReceiptRequiredLocked(appID, scope), nil
}

func (m *MemStore) runtimeConfigInputsFreshLocked(appID string, inputs RuntimeConfigInputs) bool {
	boundary, _ := m.environmentRuntimeChangedAtLocked(appID, inputs.Scope)
	// PostgreSQL stores these timestamps at microsecond precision. Match that
	// precision in memory so persisted restore receipts remain fresh when the
	// source change stamp had sub-microsecond bits that were truncated on write.
	if boundary.Truncate(time.Microsecond).After(inputs.Boundary.Truncate(time.Microsecond)) {
		return false
	}
	variables := map[string]string{}
	for _, row := range m.envs {
		if row.AppID == appID && row.Scope == inputs.Scope {
			variables[row.Key] = row.Value
		}
	}
	if !maps.Equal(inputs.Variables, variables) {
		return false
	}
	var scopedSecrets []AppSecret
	for _, row := range m.secrets {
		if row.AppID == appID && row.Scope == inputs.Scope {
			scopedSecrets = append(scopedSecrets, row)
		}
	}
	eligible, err := SelectAppSecretsForDelivery(scopedSecrets, nil, false)
	if err != nil {
		return false
	}
	current := make(map[string]int64, len(eligible))
	for _, row := range eligible {
		current[row.Scope+"/"+row.Key] = row.DeliveryVersion
	}
	managed := m.environmentSecretRefsLocked(appID, inputs.Scope)
	suppressed := m.environmentSecretSuppressionsLocked(appID, inputs.Scope)
	// A wake leaves the key of a reference that names a build-only secret
	// unset, the same as a suppressed key (ADR-20261209114649).
	buildOnly := BuildOnlySecretKeys(scopedSecrets)
	for key, ref := range managed {
		if buildOnly[strings.TrimPrefix(ref, api.SecretRefPrefix)] {
			delete(managed, key)
			suppressed = append(suppressed, key)
		}
	}
	for _, key := range suppressed {
		if _, delivered := inputs.SecretRefs[key]; delivered {
			return false
		}
	}
	for key, ref := range managed {
		if _, shadowed := variables[key]; shadowed {
			return false
		}
		if inputs.SecretRefs[key] != ref {
			return false
		}
	}
	selected := map[string]int64{}
	for _, ref := range inputs.SecretRefs {
		name := strings.TrimPrefix(ref, api.SecretRefPrefix)
		version, exists := current[inputs.Scope+"/"+name]
		if !exists || inputs.SecretVersions[inputs.Scope+"/"+name] != version {
			return false
		}
		selected[inputs.Scope+"/"+name] = version
	}
	// Primary suppressions do not revoke a sidecar's explicit secret access.
	// Extra delivered versions still require evidence of that sidecar delivery.
	maps.Copy(selected, inputs.SidecarSecretVersions)
	if len(suppressed) > 0 && !maps.Equal(inputs.SecretVersions, selected) {
		return false
	}
	if inputs.AllSecrets {
		if len(inputs.SecretRefs) == 0 && len(managed) == 0 && len(suppressed) == 0 {
			if !maps.Equal(inputs.SecretVersions, current) {
				return false
			}
		} else {
			refs := map[string]string{}
			for ref := range current {
				_, name, _ := strings.Cut(ref, "/")
				refs[name] = api.SecretRefPrefix + name
			}
			for _, key := range suppressed {
				delete(refs, key)
			}
			maps.Copy(refs, managed)
			if !maps.Equal(inputs.SecretRefs, refs) {
				return false
			}
		}
	}
	for ref, version := range inputs.SecretVersions {
		if current[ref] != version {
			return false
		}
	}
	return true
}

func (m *MemStore) RuntimeConfigInputsFresh(_ context.Context, appID string, inputs RuntimeConfigInputs) (bool, error) {
	if err := validateRuntimeConfigInputs(inputs); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runtimeConfigInputsFreshLocked(appID, inputs), nil
}

func (m *MemStore) RecordInstanceRuntimeConfigReceipt(_ context.Context, instanceID, wakeID string, inputs RuntimeConfigInputs) error {
	if err := validateRuntimeConfigInputs(inputs); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deployments[m.instances[instanceID].DeploymentID].EnvironmentWorkloadHeld() {
		return ErrConflict
	}
	return m.recordInstanceRuntimeConfigReceiptLocked(instanceID, wakeID, inputs)
}

func (m *MemStore) recordInstanceRuntimeConfigReceiptLocked(instanceID, wakeID string, inputs RuntimeConfigInputs) error {
	instance, exists := m.instances[instanceID]
	if !exists {
		return ErrConflict
	}
	if err := m.checkInstanceRuntimeConfigReceiptLocked(instance, wakeID, inputs); err != nil {
		return err
	}
	m.installInstanceRuntimeConfigReceiptLocked(instanceID, wakeID, inputs)
	return nil
}

func (m *MemStore) checkInstanceRuntimeConfigReceiptLocked(instance Instance, wakeID string, inputs RuntimeConfigInputs) error {
	deployment := m.deployments[instance.DeploymentID]
	if instance.WakeID != wakeID || instance.State != string(StateRunning) || normalizedDeploymentScope(deployment.Scope) != inputs.Scope {
		return ErrConflict
	}
	if prior, exists := m.instanceRuntimeConfigReceipts[instance.ID]; exists && prior.WakeID == wakeID {
		if prior.Inputs.Scope != inputs.Scope || !prior.Inputs.Boundary.Equal(inputs.Boundary) || prior.Inputs.AllSecrets != inputs.AllSecrets ||
			!maps.Equal(prior.Inputs.Variables, inputs.Variables) || !maps.Equal(prior.Inputs.SecretVersions, inputs.SecretVersions) || !maps.Equal(prior.Inputs.SecretRefs, inputs.SecretRefs) ||
			!maps.Equal(prior.Inputs.SidecarSecretVersions, inputs.SidecarSecretVersions) ||
			prior.Inputs.ProjectConfig != nil && inputs.ProjectConfig != nil && *prior.Inputs.ProjectConfig != *inputs.ProjectConfig ||
			prior.Inputs.InheritedSecretKeys != nil && inputs.InheritedSecretKeys != nil && !slices.Equal(prior.Inputs.InheritedSecretKeys, inputs.InheritedSecretKeys) {
			return ErrConflict
		}
		return nil
	}
	return nil
}

func (m *MemStore) installInstanceRuntimeConfigReceiptLocked(instanceID, wakeID string, inputs RuntimeConfigInputs) {
	if m.instanceRuntimeConfigReceipts == nil {
		m.instanceRuntimeConfigReceipts = map[string]instanceRuntimeConfigReceipt{}
	}
	if prior := m.instanceRuntimeConfigReceipts[instanceID]; prior.WakeID == wakeID {
		if inputs.ProjectConfig == nil {
			inputs.ProjectConfig = prior.Inputs.ProjectConfig
		}
		if inputs.InheritedSecretKeys == nil {
			inputs.InheritedSecretKeys = prior.Inputs.InheritedSecretKeys
		}
	}
	m.instanceRuntimeConfigReceipts[instanceID] = instanceRuntimeConfigReceipt{WakeID: wakeID, Inputs: cloneRuntimeConfigInputs(inputs)}
}

func (m *MemStore) PublishInstanceRuntimeWithConfig(ctx context.Context, id, expectedState, netns, hostIP string, uid int, wakeID string, inputs RuntimeConfigInputs) (Instance, error) {
	if err := validateRuntimeConfigInputs(inputs); err != nil {
		return Instance{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	instance, exists := m.instances[id]
	deployment := m.deployments[instance.DeploymentID]
	if !exists || instance.State != expectedState || instance.WakeID != wakeID || normalizedDeploymentScope(deployment.Scope) != inputs.Scope {
		return Instance{}, ErrConflict
	}
	if err := validateWorkerInstanceMutation(instance, string(StateRunning), instance.Mode); err != nil {
		return Instance{}, err
	}
	prior := instance
	instance.State, instance.Netns, instance.HostIP, instance.GuestUID, instance.StartedAt = string(StateRunning), netns, hostIP, uid, time.Now().UTC()
	if err := m.checkInstanceRuntimeConfigReceiptLocked(instance, wakeID, inputs); err != nil {
		return Instance{}, err
	}
	if err := m.guardInstanceRuntimeTransitionLocked(ctx, prior, instance); err != nil {
		return Instance{}, err
	}
	m.instances[id] = instance
	m.installInstanceRuntimeConfigReceiptLocked(id, wakeID, inputs)
	return instance, nil
}

func (m *MemStore) instanceRuntimeConfigInputsLocked(id string) (RuntimeConfigInputs, bool) {
	proof, exists := m.instanceRuntimeConfigReceipts[id]
	instance := m.instances[id]
	return proof.Inputs, exists && instance.WakeID == proof.WakeID
}

func (m *MemStore) InstanceRuntimeConfigReceipt(_ context.Context, id string) (RuntimeConfigInputs, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inputs, exists := m.instanceRuntimeConfigInputsLocked(id)
	return cloneRuntimeConfigInputs(inputs), exists, nil
}

func (m *MemStore) SnapshotRuntimeConfigReceipt(_ context.Context, id string) (RuntimeConfigInputs, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inputs, exists := m.snapshotRuntimeConfigReceipts[id]
	return cloneRuntimeConfigInputs(inputs), exists, nil
}
