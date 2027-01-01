package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

var (
	ErrProjectEnvironmentCloneManagedBindings = errors.New("state: project environment clone requires managed binding recreation")
	ErrProjectEnvironmentCloneQuota           = errors.New("state: project environment clone exceeds scoped configuration quota")
)

// ProjectEnvironmentClone describes one source-to-target environment clone.
// The scoped state rows are committed atomically by each state store.
type ProjectEnvironmentClone struct {
	AccountID                  string
	ProjectID                  string
	SourceSlug                 string
	TargetSlug                 string
	TargetProtected            bool
	ShareResources             bool
	ManagedBindingsPrepared    bool
	PreparedManagedBindingIDs  []string
	PreparedManagedSecretCount int
	// Optional preparation fence. Each source workload's effective runtime
	// value scope is checked again before any target configuration is written.
	ExpectedSourceValueScopes map[string]string
	ExpectedSourceValuesHash  string
	// A durable clone alone may materialize its reserved target. The revision
	// fences workers which lost ownership while preparing provider resources.
	CloneOperationID       string
	CloneOperationRevision int64
	sourceValueScopesJSON  []byte
	capturedValues         map[string]projectCloneWorkloadValues
	capturedValueScopes    map[string]string
	capturedPolicies       map[string]projectCloneScopedPolicies
	capturedCrons          map[string]projectCloneCrons
	// capturedEventSubscriptions are copied paused like crons.
	capturedEventSubscriptions map[string]projectCloneEventSubscriptions
	// capturedConsumers and capturedAlertRules are copied by a full clone
	// only: consumers active, alert rules paused.
	capturedConsumers  map[string]projectCloneConsumers
	capturedAlertRules map[string]projectCloneAlertRules
	// capturedStoredWorkflows are copied disabled by a full clone only.
	capturedStoredWorkflows map[string]projectCloneStoredWorkflows
	// branch makes the target an environment branch of the source, recorded in
	// the same transaction (ADR-20261031193635); branchOut receives its row.
	branch    *ProjectEnvironmentBranchCreate
	branchOut *ProjectEnvironmentBranch
	// branchManagedPostgres counts the source's managed PostgreSQL and
	// object-storage secrets. The branch's data reconciler copies the
	// databases and overlays the buckets, so they leave the branch's data
	// pending instead of refusing it.
	branchManagedPostgres int
	// pullRequestOverlay is set on a pull request's branch whose apps'
	// pr-preview values and secrets it gets (project_environment_clone_pr_branch.go).
	pullRequestOverlay bool

	// valueTransform, when set, changes the stage's copy of captured values
	// inside the materialization transaction (ADR-590 amendment 2026-12-18).
	valueTransform ProjectEnvironmentCloneValueTransform
	// capturedNewLogins reports a capture that holds a data_api or auth
	// login. Only such a capture gets the value transform: the previous
	// release refuses it outright, so it never publishes values it cannot
	// prove, and a capture it can publish is copied exactly as captured.
	capturedNewLogins bool
	// targetEnvironmentID and limits are set once the target exists.
	targetEnvironmentID string
	limits              api.Limits
}

// ProjectEnvironmentCloneResult contains non-secret copy counts.
type ProjectEnvironmentCloneResult struct {
	ConfigurationCopied    bool
	VariablesCopied        int
	SecretsCopied          int
	SecretReferencesCopied int
	ProjectSecretsCopied   int // ADR-1139
	WorkloadsCopied        int
	BindingsCopied         int
	// CacheVariablesRemoved names ("app KEY") the cache URLs apid removed
	// from the new environment after the copy (ADR-20261116192126
	// amendment 5); the store never fills it.
	CacheVariablesRemoved []string
	RoutesCopied          int
	PoliciesCopied        int
	// CronsCopied counts the crons a full clone copied paused
	// (ADR-20261104120000 amendment 2026-11-12).
	CronsCopied int
	// EventSubscriptionsCopied counts the event subscriptions a full clone
	// copied paused (ADR-20261104120000 amendment 2026-11-14).
	EventSubscriptionsCopied int
	// ConsumersCopied, ConsumerKeysCopied and AlertRulesCopied count what a
	// full clone copied (ADR-20261104120000 amendment 2026-11-28);
	// AlertRulesLeftWithSource counts the rules it could not.
	ConsumersCopied          int
	ConsumerKeysCopied       int
	AlertRulesCopied         int
	AlertRulesLeftWithSource int
	// StoredWorkflowsCopied counts the stored workflows a full clone copied
	// disabled (ADR-20261104120000 amendment 2026-11-29).
	StoredWorkflowsCopied int
	// NotCopied names the CloneLeft kinds the source has and a plain clone
	// did not copy.
	NotCopied       []string
	SharedResources []string
}

// ProjectEnvironmentCloneManagedBindingsError prevents provider credentials
// from being duplicated as if they were ordinary customer secrets.
type ProjectEnvironmentCloneManagedBindingsError struct {
	ManagedSecretCount int
}

func (e *ProjectEnvironmentCloneManagedBindingsError) Error() string {
	return fmt.Sprintf("%v: %d managed secret target(s)", ErrProjectEnvironmentCloneManagedBindings, e.ManagedSecretCount)
}

func (e *ProjectEnvironmentCloneManagedBindingsError) Unwrap() error {
	return ErrProjectEnvironmentCloneManagedBindings
}

// ProjectEnvironmentCloneQuotaError identifies the workload and resource cap
// that would be exceeded before any target rows are written.
type ProjectEnvironmentCloneQuotaError struct {
	WorkloadSlug string
	Resource     string
	Limit        int
	Observed     int
}

func (e *ProjectEnvironmentCloneQuotaError) Error() string {
	return fmt.Sprintf("%v: workload=%s resource=%s limit=%d observed=%d", ErrProjectEnvironmentCloneQuota, e.WorkloadSlug, e.Resource, e.Limit, e.Observed)
}

func (e *ProjectEnvironmentCloneQuotaError) Unwrap() error {
	return ErrProjectEnvironmentCloneQuota
}

func (m *MemStore) CloneProjectEnvironment(ctx context.Context, clone ProjectEnvironmentClone, limits api.Limits) (ProjectEnvironment, ProjectEnvironmentCloneResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	project, ok := m.projects[clone.ProjectID]
	if !ok || project.AccountID != clone.AccountID {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrNotFound
	}
	if err := m.checkProjectEnvironmentCloneReservationLocked(clone); err != nil {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
	}
	source, err := m.projectEnvironmentBySlugLocked(clone.ProjectID, clone.SourceSlug)
	if err != nil {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
	}
	if _, err := m.projectEnvironmentBySlugLocked(clone.ProjectID, clone.TargetSlug); err == nil {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrConflict
	}
	if clone.countsTowardEnvironmentLimit() {
		if err := m.checkProjectEnvironmentLimitLocked(clone.ProjectID); err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
	}
	apps := m.projectCloneAppsLocked(clone.ProjectID, clone.SourceSlug)
	if clone.CloneOperationID != "" {
		var records []projectCloneWorkloadRecord
		clone.capturedValueScopes = map[string]string{}
		for _, record := range m.projectEnvironmentCloneWorkloads[clone.CloneOperationID] {
			record, err := copyCloneWorkloadRecord(record)
			if err != nil {
				return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
			}
			records = append(records, record)
			clone.capturedValueScopes[record.AppID] = record.SourceScope
		}
		clone.capturedValues, err = capturedCloneValues(records)
		if err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
		clone.capturedPolicies, err = capturedCloneScopedPolicies(records)
		if err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
		clone.capturedCrons = capturedCloneCrons(records)
		clone.capturedEventSubscriptions = capturedCloneEventSubscriptions(records)
		clone.capturedConsumers = capturedCloneConsumers(records)
		clone.capturedAlertRules = capturedCloneAlertRules(records)
		clone.capturedStoredWorkflows = capturedCloneStoredWorkflows(records)
		if err := m.checkCloneCronQuotaLocked(clone.capturedCrons, limits); err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
		if err := m.checkCloneConsumerKeyQuotaLocked(clone.capturedConsumers, limits); err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
		if err := m.checkCloneAlertRuleQuotaLocked(clone.capturedAlertRules, limits); err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
		if err := m.checkCloneStoredWorkflowQuotaLocked(clone.capturedStoredWorkflows, limits); err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
	} else if clone.branch != nil {
		if err := m.captureBranchAutomationLocked(&clone, apps); err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
		if err := m.checkCloneCronQuotaLocked(clone.capturedCrons, limits); err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
	}
	valueScopes, err := m.projectCloneValueScopesLocked(apps, clone)
	if err != nil {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
	}
	if clone.ExpectedSourceValuesHash != "" {
		var hash string
		if clone.capturedValues != nil {
			hash, err = clone.capturedValuesHash(valueScopes)
		} else {
			hash, err = m.projectCloneValuesHashLocked(valueScopes)
		}
		if err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
		if hash != clone.ExpectedSourceValuesHash {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrProjectEnvironmentCloneSourceChanged
		}
	}
	for _, env := range m.envs {
		if _, ok := apps[env.AppID]; ok && env.Scope == clone.TargetSlug {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrProjectEnvironmentCloneTargetValues
		}
	}
	preparedBindings := make(map[string]struct{}, len(clone.PreparedManagedBindingIDs))
	for _, id := range clone.PreparedManagedBindingIDs {
		preparedBindings[id] = struct{}{}
	}
	if clone.ManagedBindingsPrepared && len(preparedBindings) != len(clone.PreparedManagedBindingIDs) {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrConflict
	}
	if clone.ManagedBindingsPrepared {
		sourceBindings := map[string]struct{}{}
		for _, secret := range m.secrets {
			if _, ok := apps[secret.AppID]; !ok || secret.Scope != valueScopes[secret.AppID] {
				continue
			}
			if secret.ManagedPostgresBindingID != "" {
				sourceBindings[secret.ManagedPostgresBindingID] = struct{}{}
			}
			if secret.ManagedObjectStorageCredentialID != "" {
				sourceBindings[secret.ManagedObjectStorageCredentialID] = struct{}{}
			}
		}
		if clone.capturedValues != nil {
			sourceBindings = map[string]struct{}{}
			for _, values := range clone.capturedValues {
				for _, secret := range values.Secrets {
					if id := cloneSecretManagedID(secret); id != "" {
						sourceBindings[id] = struct{}{}
					}
				}
			}
		}
		if len(sourceBindings) != len(preparedBindings) {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrConflict
		}
		if clone.CloneOperationID != "" {
			if err := m.checkCapturedClonePostgresPreparationsLocked(clone); err != nil {
				return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
			}
			if err := m.checkCapturedCloneObjectPreparationsLocked(clone); err != nil {
				return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
			}
		}
	}
	preparedSecrets := 0
	preparedSecretBindings := map[string]struct{}{}
	for _, secret := range m.secrets {
		if _, ok := apps[secret.AppID]; !ok || secret.Scope != clone.TargetSlug {
			continue
		}
		if !clone.ManagedBindingsPrepared || (secret.ManagedPostgresBindingID == "") == (secret.ManagedObjectStorageCredentialID == "") {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrProjectEnvironmentCloneTargetValues
		}
		preparedID := secret.ManagedPostgresBindingID
		if preparedID == "" {
			preparedID = secret.ManagedObjectStorageCredentialID
		}
		if _, ok := preparedBindings[preparedID]; !ok {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrConflict
		}
		preparedSecretBindings[preparedID] = struct{}{}
		preparedSecrets++
	}
	if preparedSecrets != clone.PreparedManagedSecretCount || len(preparedSecretBindings) != len(preparedBindings) {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrConflict
	}
	if clone.ManagedBindingsPrepared && len(preparedBindings) == 0 {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrConflict
	}
	managed := m.projectCloneManagedSecretCountLocked(apps, valueScopes)
	if clone.capturedValues != nil {
		managed = 0
		for _, values := range clone.capturedValues {
			for _, secret := range values.Secrets {
				if cloneSecretManagedID(secret) != "" {
					managed++
				}
			}
		}
	}
	if clone.branch != nil && !clone.branch.RefuseManagedData && managed > 0 && !clone.ShareResources && !clone.ManagedBindingsPrepared {
		postgres, objects := m.projectCloneManagedSecretKindsLocked(apps, valueScopes)
		if objects > 0 && environmentBranchEgressContained(clone.branch.EgressMode) && !clone.branch.ContainedObjects {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrProjectEnvironmentBranchContainedObjects
		}
		clone.branchManagedPostgres, managed = postgres+objects, 0
	}
	if managed > 0 && !clone.ShareResources && !clone.ManagedBindingsPrepared {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, &ProjectEnvironmentCloneManagedBindingsError{ManagedSecretCount: managed}
	}
	pullRequest := clone.pullRequestBranch()
	overlay := pullRequest && m.pullRequestBranchOverlayLocked(clone.ProjectID)
	if err := m.checkProjectCloneQuotaLocked(apps, valueScopes, clone.ManagedBindingsPrepared, limits, clone.capturedValues, pullRequest, overlay); err != nil {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
	}
	if err := m.validateProjectCloneTrafficPoliciesLocked(apps, clone.SourceSlug, clone.TargetSlug); err != nil {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
	}
	settings := make(map[string]ProjectEnvironmentWorkloadSettings, len(apps))
	var capturedRecords []projectCloneWorkloadRecord
	var frozenConfig *projectCloneProjectConfig
	if clone.CloneOperationID != "" && len(m.projectEnvironmentCloneWorkloads[clone.CloneOperationID]) != len(apps) {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrConflict
	}
	for appID := range apps {
		var captured ProjectEnvironmentWorkloadSettings
		if clone.CloneOperationID != "" {
			record, ok := m.projectEnvironmentCloneWorkloads[clone.CloneOperationID][appID]
			if !ok {
				return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrConflict
			}
			record, err = copyCloneWorkloadRecord(record)
			if err == nil {
				captured, err = cloneWorkloadSettings(record.snapshot.Settings)
				capturedRecords = append(capturedRecords, record)
			}
		} else if specID := m.projectEnvironmentWorkloadHeads[workloadSpecHeadKey(source.ID, appID)]; specID != "" {
			spec := m.projectEnvironmentWorkloadSpecs[specID]
			hash, hashErr := WorkloadSettingsHash(spec.Settings)
			if hashErr != nil || hash != spec.Hash {
				return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrConflict
			}
			captured, err = cloneWorkloadSettings(spec.Settings)
		} else {
			captured, err = WorkloadSettingsFromApp(m.apps[appID])
			if policy, found := m.projectEnvironmentRoutePolicies[projectEnvironmentRoutePolicyKey(appID, clone.SourceSlug)]; found {
				captured.OnlyAllowDeclaredRoutes, captured.DeclaredRoutes = policy.OnlyAllowDeclaredRoutes, cloneDeclaredRoutes(policy.DeclaredRoutes)
			}
		}
		if err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
		settings[appID] = captured
	}
	if len(capturedRecords) > 0 {
		config, err := capturedCloneProjectConfig(capturedRecords)
		if err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
		frozenConfig = &config
	}
	var flagSnapshot projectCloneFeatureFlags
	if clone.CloneOperationID != "" {
		if frozenConfig == nil || frozenConfig.FeatureFlags == nil || frozenConfig.FeatureFlags.SourceEnvironmentID != source.ID {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, ErrConflict
		}
		flagSnapshot = *frozenConfig.FeatureFlags
	} else {
		flagSnapshot, err = captureCloneFeatureFlags(m.latestFeatureFlagsLocked(FeatureFlagScope{AccountID: clone.AccountID, ProjectID: clone.ProjectID, EnvironmentID: source.ID}))
		if err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
	}
	now := time.Now().UTC()
	var branch ProjectEnvironmentBranch
	if clone.branch != nil {
		branch, err = m.prepareProjectEnvironmentBranchLocked(*clone.branch, source, now, clone.branchManagedPostgres > 0)
		if err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
	}
	created := ProjectEnvironment{
		ID: newID(), AccountID: clone.AccountID, ProjectID: clone.ProjectID,
		Slug: clone.TargetSlug, Protected: clone.TargetProtected,
		CreatedAt: now, UpdatedAt: now,
	}
	change := memTrafficPolicyChange{Environments: map[string]ProjectEnvironment{created.ID: created}, Policies: make(map[string]ProjectEnvironmentEdgePolicy)}
	for appID := range apps {
		if policy, present := m.projectEnvironmentEdgePolicies[projectEnvironmentRoutePolicyKey(appID, clone.SourceSlug)]; present {
			policy.EnvironmentSlug, policy.CreatedAt, policy.UpdatedAt = clone.TargetSlug, now, now
			change.Policies[projectEnvironmentRoutePolicyKey(appID, clone.TargetSlug)] = policy
		}
	}
	if err := m.validateMemTrafficPolicyChangeLocked(ctx, clone.AccountID, change); err != nil {
		return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
	}
	m.projectEnvironments[created.ID] = created
	if clone.branch != nil {
		branch.EnvironmentID, branch.Slug = created.ID, created.Slug
		m.projectEnvironmentBranches[created.ID] = branch
		if clone.branchOut != nil {
			*clone.branchOut = branch
		}
	}
	m.copyCloneFeatureFlagsLocked(created, flagSnapshot)
	for appID, captured := range settings {
		if clone.branch != nil {
			captured.MinInstances = 0 // a branch keeps no warm floor (ADR-20261031193635)
		}
		hash, _ := WorkloadSettingsHash(captured) // validated before any target writes
		spec := ProjectEnvironmentWorkloadSpec{
			ID: newID(), AccountID: clone.AccountID, ProjectID: clone.ProjectID,
			EnvironmentID: created.ID, EnvironmentSlug: created.Slug, AppID: appID,
			Revision: 1, Hash: hash, Settings: captured, CreatedAt: now,
		}
		m.projectEnvironmentWorkloadSpecs[spec.ID] = spec
		m.putWorkloadSpecHeadLocked(spec)
		// A legacy production identity must not become stage-only merely
		// because its first desired head was created by this clone.
		if clone.SourceSlug == "production" && clone.CloneOperationID == "" &&
			m.projectEnvironmentWorkloadHeads[workloadSpecHeadKey(source.ID, appID)] == "" {
			admitted := spec
			admitted.ID, admitted.EnvironmentID, admitted.EnvironmentSlug = newID(), source.ID, source.Slug
			admitted.Revision = m.nextWorkloadSpecRevisionLocked(source.ID, appID)
			m.projectEnvironmentWorkloadSpecs[admitted.ID] = admitted
			m.putWorkloadSpecHeadLocked(admitted)
		}
	}
	result := m.copyProjectEnvironmentConfigLocked(clone, created.CreatedAt, frozenConfig)
	result.WorkloadsCopied = len(apps)
	if clone.countsTowardEnvironmentLimit() {
		result.NotCopied = m.plainCloneLeftBehindLocked(clone, source, apps)
	}
	if clone.capturedValues != nil {
		result.VariablesCopied, result.SecretsCopied = m.copyCapturedCloneValuesLocked(clone, created.CreatedAt)
	} else {
		result.VariablesCopied = m.copyProjectEnvironmentVariablesLocked(apps, valueScopes, clone.TargetSlug, created.CreatedAt)
		switch {
		case overlay:
			// A pull request's branch: pr-preview values over production's,
			// and pr-preview secrets in place of production's.
			preview := previewValueScopes(apps)
			result.VariablesCopied += m.copyProjectEnvironmentVariablesLocked(apps, preview, clone.TargetSlug, created.CreatedAt)
			result.SecretsCopied = m.copyProjectEnvironmentSecretsLocked(apps, preview, clone.TargetSlug, created.CreatedAt)
		case !pullRequest:
			result.SecretsCopied = m.copyProjectEnvironmentSecretsLocked(apps, valueScopes, clone.TargetSlug, created.CreatedAt)
		}
	}
	if clone.capturedValues == nil {
		if !pullRequest {
			result.ProjectSecretsCopied = m.copyProjectEnvironmentSharedSecretsLocked(clone, created)
			result.SecretReferencesCopied = m.copyProjectEnvironmentSecretReferencesLocked(apps, source.ID, created, now)
		}
		m.copyProjectEnvironmentSecretSuppressionsLocked(apps, source.ID, created, now)
	} else if len(capturedRecords) > 0 {
		// A durable clone writes the shared secrets it captured
		// (ADR-20261104120000 amendment 2026-11-21).
		shared, err := capturedCloneSharedSecrets(capturedRecords)
		if err != nil {
			return ProjectEnvironment{}, ProjectEnvironmentCloneResult{}, err
		}
		if shared != nil {
			result.ProjectSecretsCopied, result.SecretReferencesCopied = m.materializeCloneSharedSecretsLocked(clone, created, *shared, now)
		}
	}
	if clone.capturedPolicies == nil && clone.branch != nil {
		// A branch's paused automation (captureBranchAutomationLocked).
		m.copyCapturedCronsLocked(clone, created, created.CreatedAt, &result)
		m.copyCapturedEventSubscriptionsLocked(clone, created, created.CreatedAt, &result)
	}
	if clone.capturedPolicies != nil {
		m.copyCapturedScopedPoliciesLocked(clone, created.CreatedAt, &result)
		m.copyCapturedCronsLocked(clone, created, created.CreatedAt, &result)
		m.copyCapturedEventSubscriptionsLocked(clone, created, created.CreatedAt, &result)
		m.copyCapturedConsumersLocked(clone, created, created.CreatedAt, &result)
		m.copyCapturedAlertRulesLocked(clone, created, created.CreatedAt, &result)
		m.copyCapturedStoredWorkflowsLocked(clone, created, created.CreatedAt, &result)
		if result.RoutesCopied < result.WorkloadsCopied {
			result.SharedResources = append(result.SharedResources, "routes")
		}
		result.SharedResources = append(result.SharedResources, "policies")
		return created, result, nil
	}
	for appID := range apps {
		policy, copyable := m.projectCloneRoutePolicyLocked(appID, clone.SourceSlug)
		if !copyable {
			continue // The app-wide OpenAPI document is not cloneable route structure.
		}
		policy.EnvironmentSlug, policy.CreatedAt, policy.UpdatedAt = clone.TargetSlug, created.CreatedAt, created.CreatedAt
		policy.DeclaredRoutes = cloneDeclaredRoutes(policy.DeclaredRoutes)
		m.projectEnvironmentRoutePolicies[projectEnvironmentRoutePolicyKey(appID, clone.TargetSlug)] = policy
		result.RoutesCopied++
	}
	if result.RoutesCopied < result.WorkloadsCopied {
		result.SharedResources = append(result.SharedResources, "routes")
	}
	for appID := range apps {
		policy, ok := m.projectEnvironmentEdgePolicies[projectEnvironmentRoutePolicyKey(appID, clone.SourceSlug)]
		if !ok {
			continue
		}
		policy.EnvironmentSlug, policy.CreatedAt, policy.UpdatedAt = clone.TargetSlug, created.CreatedAt, created.CreatedAt
		policy.Rules = cloneProjectEnvironmentEdgeRules(policy.Rules)
		m.projectEnvironmentEdgePolicies[projectEnvironmentRoutePolicyKey(appID, clone.TargetSlug)] = policy
		result.PoliciesCopied++
	}
	// Only headers and CORS can be environment-owned in this slice. Other
	// edge-rule kinds remain application-wide even after an explicit clone.
	result.SharedResources = append(result.SharedResources, "policies")
	return created, result, nil
}

func (m *MemStore) projectCloneRoutePolicyLocked(appID, source string) (ProjectEnvironmentRoutePolicy, bool) {
	app := m.apps[appID]
	policy, ok := m.projectEnvironmentRoutePolicies[projectEnvironmentRoutePolicyKey(appID, source)]
	if !ok {
		policy.OnlyAllowDeclaredRoutes, policy.DeclaredRoutes = app.OnlyAllowDeclaredRoutes, app.DeclaredRoutes
	}
	policy.AccountID, policy.ProjectID, policy.AppID = app.AccountID, app.ProjectID, app.ID
	return policy, !policy.OnlyAllowDeclaredRoutes || len(policy.DeclaredRoutes) != 0
}

func (m *MemStore) validateProjectCloneTrafficPoliciesLocked(apps map[string]string, source, target string) error {
	for appID := range apps {
		if policy, copyable := m.projectCloneRoutePolicyLocked(appID, source); copyable {
			policy.EnvironmentSlug = target
			if err := validateMemTrafficProjection("environment_route_policy", environmentRouteTrafficProjection(policy)); err != nil {
				return err
			}
		}
		if policy, ok := m.projectEnvironmentEdgePolicies[projectEnvironmentRoutePolicyKey(appID, source)]; ok {
			policy.EnvironmentSlug = target
			if err := validateMemTrafficProjection("environment_edge_policy", environmentEdgeTrafficProjection(policy)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *MemStore) projectCloneAppsLocked(projectID, source string) map[string]string {
	apps := map[string]string{}
	for _, id := range m.projectEnvironmentAppIDsLocked(m.projects[projectID].AccountID, projectID, source) {
		apps[id] = m.apps[id].Slug
	}
	return apps
}

func (m *MemStore) projectCloneManagedSecretCountLocked(apps map[string]string, scopes map[string]string) int {
	count := 0
	for _, secret := range m.secrets {
		if _, ok := apps[secret.AppID]; ok && secret.Scope == scopes[secret.AppID] &&
			(secret.ManagedPostgresBindingID != "" || secret.ManagedObjectStorageCredentialID != "") {
			count++
		}
	}
	return count
}

func (m *MemStore) checkProjectCloneQuotaLocked(apps map[string]string, scopes map[string]string, managedBindingsPrepared bool, limits api.Limits, captured map[string]projectCloneWorkloadValues, pullRequest, overlay bool) error {
	for appID, slug := range apps {
		source := scopes[appID]
		secretCount, sourceSecrets, envCount, sourceEnv := 0, 0, 0, 0
		for _, secret := range m.secrets {
			if secret.AppID == appID {
				secretCount++
				if secret.Scope == source {
					sourceSecrets++
				}
			}
		}
		for _, env := range m.envs {
			if env.AppID == appID {
				envCount++
				if env.Scope == source {
					sourceEnv++
				}
			}
		}
		for key := range m.appEnvironmentSecretRefs {
			if key.AppID == appID {
				envCount++
				if environment := m.projectEnvironments[key.EnvironmentID]; environment.Slug == source {
					sourceEnv++
				}
			}
		}
		if captured != nil {
			if err := checkCapturedCloneQuota(slug, captured[appID], secretCount, envCount, managedBindingsPrepared, limits); err != nil {
				return err
			}
			continue
		}
		if pullRequest {
			// A pull request's branch copies no secret and no reference.
			sourceSecrets, sourceEnv = m.pullRequestBranchQuotaLocked(appID, source, overlay)
		}
		observedSecrets := secretCount + sourceSecrets
		if managedBindingsPrepared && !pullRequest {
			for _, secret := range m.secrets {
				if secret.AppID == appID && secret.Scope == source && (secret.ManagedPostgresBindingID != "" || secret.ManagedObjectStorageCredentialID != "") {
					observedSecrets--
				}
			}
		}
		if limits.SecretCountMax > 0 && observedSecrets > limits.SecretCountMax {
			return &ProjectEnvironmentCloneQuotaError{WorkloadSlug: slug, Resource: "secrets", Limit: limits.SecretCountMax, Observed: observedSecrets}
		}
		if limits.EnvVarsMax > 0 && envCount+sourceEnv > limits.EnvVarsMax {
			return &ProjectEnvironmentCloneQuotaError{WorkloadSlug: slug, Resource: "variables", Limit: limits.EnvVarsMax, Observed: envCount + sourceEnv}
		}
		observedSuppressions := m.environmentSecretSuppressionCountLocked(appID) + len(m.environmentSecretSuppressionsLocked(appID, source))
		if observedSuppressions > api.EnvironmentSecretReferenceSuppressionsMaxPerApp {
			return &ProjectEnvironmentCloneQuotaError{WorkloadSlug: slug, Resource: "secret_reference_suppressions", Limit: api.EnvironmentSecretReferenceSuppressionsMaxPerApp, Observed: observedSuppressions}
		}
	}
	return nil
}

// A clone gets its own catalog identity and reference intent. Git source,
// ownership, overrides and runtime receipts belong to the original environment.
func (m *MemStore) copyProjectEnvironmentSecretReferencesLocked(apps map[string]string, sourceID string, target ProjectEnvironment, now time.Time) int {
	rows := map[environmentSecretRefKey]environmentSecretRef{}
	for key, row := range m.appEnvironmentSecretRefs {
		if _, ok := apps[key.AppID]; ok && key.EnvironmentID == sourceID {
			rows[environmentSecretRefKey{key.AppID, target.ID, key.Key}] = environmentSecretRef{Ref: row.Ref, UpdatedAt: now}
		}
	}
	for key, row := range rows {
		m.appEnvironmentSecretRefs[key] = row
		m.markEnvironmentSecretIntentChangedLocked(key.AppID, target.Slug, now)
	}
	return len(rows)
}

func (m *MemStore) copyProjectEnvironmentSecretSuppressionsLocked(apps map[string]string, sourceID string, target ProjectEnvironment, now time.Time) {
	rows := map[environmentSecretRefKey]time.Time{}
	for key := range m.appEnvironmentSecretSuppressions {
		if _, ok := apps[key.AppID]; ok && key.EnvironmentID == sourceID {
			rows[environmentSecretRefKey{key.AppID, target.ID, key.Key}] = now
		}
	}
	for key := range rows {
		m.appEnvironmentSecretSuppressions[key] = now
		m.markEnvironmentSecretIntentChangedLocked(key.AppID, target.Slug, now)
	}
}

func (m *MemStore) copyProjectEnvironmentConfigLocked(clone ProjectEnvironmentClone, now time.Time, frozen *projectCloneProjectConfig) ProjectEnvironmentCloneResult {
	if frozen != nil {
		config := ProjectEnvironmentConfig{ID: newID(), AccountID: clone.AccountID, ProjectID: clone.ProjectID,
			EnvironmentSlug: clone.TargetSlug, Version: 1, ConfigHash: frozen.Hash,
			Values: append([]byte(nil), frozen.Values...), CreatedAt: now}
		before := m.latestProjectEnvironmentConfigValuesLocked(clone.ProjectID, clone.TargetSlug)
		m.projectEnvironmentConfigs[projectEnvironmentConfigKey(clone.ProjectID, clone.TargetSlug)] = []ProjectEnvironmentConfig{config}
		m.projectConfigRuntimeChangeLocked(clone.ProjectID, clone.TargetSlug, before, config.Values, now)
		return ProjectEnvironmentCloneResult{ConfigurationCopied: true}
	}
	source := m.projectEnvironmentConfigs[projectEnvironmentConfigKey(clone.ProjectID, clone.SourceSlug)]
	if len(source) == 0 {
		return ProjectEnvironmentCloneResult{}
	}
	config := cloneProjectEnvironmentConfig(source[len(source)-1])
	config.ID, config.EnvironmentSlug, config.Version, config.CreatedAt = newID(), clone.TargetSlug, 1, now
	before := m.latestProjectEnvironmentConfigValuesLocked(clone.ProjectID, clone.TargetSlug)
	m.projectEnvironmentConfigs[projectEnvironmentConfigKey(clone.ProjectID, clone.TargetSlug)] = []ProjectEnvironmentConfig{config}
	m.projectConfigRuntimeChangeLocked(clone.ProjectID, clone.TargetSlug, before, config.Values, now)
	return ProjectEnvironmentCloneResult{ConfigurationCopied: true}
}

func (m *MemStore) copyProjectEnvironmentVariablesLocked(apps map[string]string, scopes map[string]string, target string, now time.Time) int {
	rows := make([]AppEnv, 0)
	for _, env := range m.envs {
		if _, ok := apps[env.AppID]; ok && env.Scope == scopes[env.AppID] {
			rows = append(rows, env)
		}
	}
	for _, env := range rows {
		env.Scope, env.CreatedAt, env.UpdatedAt = target, now, now
		m.envs[envKey{AppID: env.AppID, Scope: target, Key: env.Key}] = env
	}
	return len(rows)
}

func (m *MemStore) copyProjectEnvironmentSecretsLocked(apps map[string]string, scopes map[string]string, target string, now time.Time) int {
	rows := make([]AppSecret, 0)
	for _, secret := range m.secrets {
		if _, ok := apps[secret.AppID]; ok && secret.Scope == scopes[secret.AppID] &&
			secret.ManagedPostgresBindingID == "" && secret.ManagedObjectStorageCredentialID == "" {
			rows = append(rows, secret)
		}
	}
	for _, secret := range rows {
		secret.Scope, secret.CreatedAt, secret.UpdatedAt = target, now, now
		secret.Ciphertext = append([]byte(nil), secret.Ciphertext...)
		// The secret's known customer revision follows the clone. Runtime
		// delivery does not: the new scope must be started independently.
		secret.DeliveryVersion = 1
		secret.DeliveredVersion = 0
		secret.DeliveryStatus = SecretDeliveryPending
		secret.LastDeliveryAttemptAt = nil
		secret.LastDeliveredAt = nil
		secret.LastDeliveryErrorCode = ""
		secret.LastDeliveredWakeID = ""
		secret.LastDeliveredInstanceID = ""
		m.secrets[secretKey{AppID: secret.AppID, Scope: target, Key: secret.Key}] = secret
	}
	return len(rows)
}
