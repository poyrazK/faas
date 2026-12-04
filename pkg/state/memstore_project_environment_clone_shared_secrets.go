// adr: 590
package state

import (
	"bytes"
	"time"
)

// cloneSharedSecretsLocked reads an environment's shared secrets and every
// project app's references and suppressions in it; it mirrors
// readCloneSharedSecretsDB.
func (m *MemStore) cloneSharedSecretsLocked(accountID, projectID, environment string) (projectCloneSharedSecrets, error) {
	env, err := m.projectEnvironmentBySlugLocked(projectID, environment)
	if err != nil {
		return projectCloneSharedSecrets{}, err
	}
	out := projectCloneSharedSecrets{}
	for _, s := range m.projectEnvironmentSecretsLocked(projectID, environment) {
		if s.AccountID != accountID {
			continue
		}
		out.Secrets = append(out.Secrets, projectCloneSharedSecret{Key: s.Key, Ciphertext: bytes.Clone(s.Ciphertext), Kid: s.Kid, ValueHash: s.ValueHash, SecretVersion: s.SecretVersion})
	}
	projectApp := func(appID string) bool {
		app, ok := m.apps[appID]
		return ok && app.ProjectID == projectID && app.AccountID == accountID && app.Status != AppDeleted && app.PreviewOfSlug == ""
	}
	for key, row := range m.appEnvironmentSecretRefs {
		if key.EnvironmentID == env.ID && projectApp(key.AppID) {
			out.Refs = append(out.Refs, projectCloneSecretRef{AppID: key.AppID, Key: key.Key, SecretName: row.Ref})
		}
	}
	for key := range m.appEnvironmentSecretSuppressions {
		if key.EnvironmentID == env.ID && projectApp(key.AppID) {
			out.Suppressions = append(out.Suppressions, projectCloneSecretSuppression{AppID: key.AppID, Key: key.Key})
		}
	}
	out.GroupLinks = m.environmentSecretGroupIDsLocked(accountID, projectID, environment)
	return normalizeCloneSharedSecrets(out)
}

// environmentSecretGroupIDsLocked lists the groups linked to an environment;
// it mirrors ReadProjectEnvironmentCloneSecretGroupLinks.
func (m *MemStore) environmentSecretGroupIDsLocked(accountID, projectID, environment string) []string {
	var ids []string
	for _, link := range m.secretGroupLinks {
		if link.AccountID == accountID && link.Target.Kind == SecretGroupTargetEnvironment &&
			link.Target.ProjectID == projectID && link.Target.EnvironmentSlug == environment {
			ids = append(ids, link.GroupID)
		}
	}
	return ids
}

// linkCloneSecretGroupsLocked links the target environment to the captured
// groups, in captured (ID) order; it mirrors linkCloneSecretGroupsTx. A
// group deleted since capture, already linked, or giving a key another
// linked group already gives the target is skipped (ADR-20261130214124
// amendment 1).
func (m *MemStore) linkCloneSecretGroupsLocked(clone ProjectEnvironmentClone, groupIDs []string, now time.Time) {
	// Captured IDs are canonical (hyphenated); MemStore keys may be compact.
	byCanonical := make(map[string]string, len(m.secretGroups))
	for id := range m.secretGroups {
		byCanonical[canonicalMemUUID(id)] = id
	}
	target := SecretGroupLinkTarget{Kind: SecretGroupTargetEnvironment, ProjectID: clone.ProjectID, EnvironmentSlug: clone.TargetSlug}
	for _, captured := range groupIDs {
		groupID, ok := byCanonical[canonicalMemUUID(captured)]
		if !ok || m.secretGroups[groupID].AccountID != clone.AccountID || m.secretGroupLinkedToLocked(groupID, target) {
			continue
		}
		if m.secretGroupConflictsAtLocked(groupID, target) {
			continue
		}
		if m.secretGroupLinks == nil {
			m.secretGroupLinks = map[string]SecretGroupLink{}
		}
		link := SecretGroupLink{ID: newID(), GroupID: groupID, AccountID: clone.AccountID, Target: target, CreatedAt: now}
		m.secretGroupLinks[link.ID] = link
		m.secretGroupLinkChangedLocked(link, true)
	}
}

// materializeCloneSharedSecretsLocked writes captured shared secrets,
// references and suppressions into the target environment; it mirrors
// materializeCloneSharedSecretsTx.
func (m *MemStore) materializeCloneSharedSecretsLocked(clone ProjectEnvironmentClone, target ProjectEnvironment, captured projectCloneSharedSecrets, now time.Time) (secrets, refs int) {
	for _, s := range captured.Secrets {
		if m.projectEnvironmentSecrets == nil {
			m.projectEnvironmentSecrets = map[string]ProjectEnvironmentSecret{}
		}
		m.projectEnvironmentSecrets[projectEnvironmentSecretKey(clone.ProjectID, target.Slug, s.Key)] = ProjectEnvironmentSecret{
			AccountID: clone.AccountID, ProjectID: clone.ProjectID, EnvironmentSlug: target.Slug, Key: s.Key,
			Ciphertext: bytes.Clone(s.Ciphertext), Kid: s.Kid, ValueHash: s.ValueHash, SecretVersion: s.SecretVersion, CreatedAt: now, UpdatedAt: now}
		m.recordProjectEnvironmentSecretChangeLocked(target.ID, s.Key, "added", now)
		m.advanceProjectSharedSecretGenerationLocked(clone.ProjectID, target.Slug)
	}
	if len(captured.Secrets) > 0 {
		m.projectRuntimeChangeLocked(clone.ProjectID, target.Slug, now)
	}
	for _, r := range captured.Refs {
		app, ok := m.eventSubscriptionAppLocked(r.AppID)
		if !ok {
			continue
		}
		if m.appEnvironmentSecretRefs == nil {
			m.appEnvironmentSecretRefs = map[environmentSecretRefKey]environmentSecretRef{}
		}
		m.appEnvironmentSecretRefs[environmentSecretRefKey{app.ID, target.ID, r.Key}] = environmentSecretRef{Ref: r.SecretName, UpdatedAt: now}
		m.markEnvironmentRuntimeChangedAndSnapshotsLocked(app.ID, target.Slug, now)
		refs++
	}
	for _, s := range captured.Suppressions {
		app, ok := m.eventSubscriptionAppLocked(s.AppID)
		if !ok {
			continue
		}
		if m.appEnvironmentSecretSuppressions == nil {
			m.appEnvironmentSecretSuppressions = map[environmentSecretRefKey]time.Time{}
		}
		m.appEnvironmentSecretSuppressions[environmentSecretRefKey{app.ID, target.ID, s.Key}] = now
		m.markEnvironmentRuntimeChangedAndSnapshotsLocked(app.ID, target.Slug, now)
	}
	m.linkCloneSecretGroupsLocked(clone, captured.GroupLinks, now)
	return len(captured.Secrets), refs
}

// verifyCloneSharedSecretsPublicationLocked proves the stage holds exactly
// the captured shared secrets.
func (m *MemStore) verifyCloneSharedSecretsPublicationLocked(op ProjectEnvironmentCloneOperation, records []projectCloneWorkloadRecord) error {
	if len(records) == 0 {
		return nil
	}
	captured, err := capturedCloneSharedSecrets(records)
	if err != nil || captured == nil {
		return err
	}
	target, err := m.cloneSharedSecretsLocked(op.AccountID, op.ProjectID, op.TargetEnvironment)
	if err != nil {
		return err
	}
	return validateCloneSharedSecretsProof(captured, target)
}
