package state

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func releaseStartScope(scope string) (string, bool) {
	scope = normalizedDeploymentScope(scope)
	return scope, scope == DefaultEnvScope || scope == "production"
}

func (m *MemStore) projectReleaseStartLocked(accountID, projectID string) (ProjectReleaseStart, error) {
	project, ok := m.projects[projectID]
	if !ok || project.AccountID != accountID {
		return ProjectReleaseStart{}, ErrNotFound
	}
	var rows []releaseStartRow
	for _, appID := range m.projectEnvironmentAppIDsLocked(accountID, projectID, "production") {
		app := m.apps[appID]
		row := releaseStartRow{appID: appID, slug: app.Slug, retention: app.Manifest.RevisionPinTTLSeconds}
		for _, d := range m.deployments {
			scope, production := releaseStartScope(d.Scope)
			if d.AppID == appID && production && d.Status == DeployLive && d.DeletedAt == nil && d.TrafficPercent > 0 {
				row.deployments = append(row.deployments, releaseStartDeployment{ID: d.ID, Scope: scope, Percent: d.TrafficPercent})
			}
		}
		for _, v := range m.envs {
			if v.AppID != appID {
				continue
			}
			row.variableCount++
			if scope, production := releaseStartScope(v.Scope); production {
				row.variables = append(row.variables, releaseStartValue{Scope: scope, Key: v.Key, Digest: releaseStartDigest([]byte(v.Value))})
			}
		}
		for _, v := range m.secrets {
			if v.AppID != appID {
				continue
			}
			managed := ""
			switch {
			case v.ManagedPostgresBindingID != "":
				managed = "postgres"
				row.postgresCount++
			case v.ManagedObjectStorageCredentialID != "":
				managed = "object_storage"
			default:
				row.secretCount++
			}
			if scope, production := releaseStartScope(v.Scope); production {
				row.secrets = append(row.secrets, releaseStartValue{Scope: scope, Key: v.Key,
					Digest: cmp.Or(v.ValueHash, releaseStartDigest(v.Ciphertext)), Managed: managed})
				if managed == "postgres" {
					row.postgres = append(row.postgres, memReleaseStartBinding(scope, v))
				}
			}
		}
		row.connections = m.releaseStartConnectionsLocked(appID)
		row.buckets, row.bucketClashes = m.releaseStartBucketsLocked(appID)
		row.syncs = m.releaseStartSyncsLocked(appID)
		row.bucketsCloning = m.releaseStartBucketsCloningLocked(projectID, appID)
		rows = append(rows, row)
	}
	return buildProjectReleaseStart(m.activeProjectReleaseSets[releaseKey(projectID, "production")], rows)
}

// memReleaseStartBinding reads a binding from the secret it delivers:
// MemStore holds no bindings, so its database is not known here.
func memReleaseStartBinding(scope string, v AppSecret) releaseStartBinding {
	b := releaseStartBinding{ID: v.ManagedPostgresBindingID, Scope: scope, Key: v.Key, Database: v.ManagedPostgresDatabaseID, Access: v.ManagedPostgresAccess}
	if b.Access == "data_api" || b.Access == "auth" {
		b.Blocked = ReleaseStartBindingAccess
	}
	return b
}

func (m *MemStore) releaseStartBucketsLocked(appID string) (bindings []releaseStartBucket, clashes []string) {
	keys := map[string]int{}
	binding := func(c ObjectS3Credential) bool {
		return c.Status == ObjectS3CredentialStatusActive && c.RotationParentID == "" && c.URL == nil
	}
	for _, c := range m.objectS3Credentials {
		if binding(c) {
			keys[c.BucketID]++
		}
	}
	for _, c := range m.objectS3Credentials {
		scope, production := releaseStartScope(c.ManagedScope)
		if c.ManagedAppID != appID || !production || !binding(c) {
			continue
		}
		b := m.objectBuckets[c.BucketID]
		bindings = append(bindings, releaseStartBucket{ID: c.ID, Scope: scope, Key: c.ManagedPrefix, Bucket: b.ID, Name: b.Name, Permission: c.Permission,
			KeyPrefix: c.KeyPrefix, Keyless: c.Keyless, Ready: b.State == "ready", BucketKeys: keys[c.BucketID]})
	}
	for _, d := range m.objectBuckets {
		if !releaseStartMovesBucket(d, appID) {
			continue
		}
		for _, p := range m.objectBuckets {
			if p.AppID == appID && p.Name == d.Name && p.Scope == "production" && p.State != "deleted" {
				clashes = append(clashes, d.Name)
			}
		}
	}
	slices.Sort(clashes)
	return bindings, clashes
}

// releaseStartBucketsCloningLocked matches the query's buckets_cloning.
func (m *MemStore) releaseStartBucketsCloningLocked(projectID, appID string) bool {
	cloning := false
	for _, op := range m.projectEnvironmentCloneOperations {
		_, production := releaseStartScope(op.SourceEnvironment)
		cloning = cloning || op.ProjectID == projectID && production &&
			!slices.Contains([]string{CloneOperationReady, CloneOperationFailed, CloneOperationCompensated}, op.Status)
	}
	for id, b := range m.objectBuckets {
		if _, fenced := m.objectWriteFences[id]; releaseStartMovesBucket(b, appID) && (cloning || fenced) {
			return true
		}
	}
	return false
}

// releaseStartMovesBucket reports whether a start moves b to production.
func releaseStartMovesBucket(b ObjectBucket, appID string) bool {
	return b.AppID == appID && b.Scope == DefaultEnvScope && b.State != "deleting" && b.State != "deleted"
}

func (m *MemStore) releaseStartSyncsLocked(appID string) (out []releaseStartSync) {
	for id, y := range m.secretSyncs {
		if y.AppID == appID && (y.Scope == DefaultEnvScope || y.Scope == "production") {
			out = append(out, releaseStartSync{ID: id, Scope: y.Scope, Source: y.SourceRef, Running: m.secretSyncLeases[id].until.After(time.Now())})
		}
	}
	return out
}

// moveReleaseStartSyncsLocked makes the app's default syncs write production.
func (m *MemStore) moveReleaseStartSyncsLocked(app ProjectReleaseStartApp) {
	target := SecretSyncAppTarget(app.AppID, "production")
	for _, item := range app.Syncs {
		y := m.secretSyncs[item.ID]
		y.Scope, y.UpdatedAt = "production", time.Now().UTC()
		m.secretSyncs[item.ID] = y
		delete(m.secretSyncLeases, item.ID)
		for ref, owner := range m.secretSyncKeys {
			if owner.syncID == item.ID {
				delete(m.secretSyncKeys, ref)
				m.secretSyncKeys[memSecretSyncKeyRef{target, ref.key}] = memSecretSyncKey{syncID: item.ID, target: target}
			}
		}
	}
}

func (m *MemStore) releaseStartConnectionsLocked(appID string) []string {
	found := map[string]bool{}
	for key, p := range m.bindingReleasePolicies {
		if _, production := releaseStartScope(key.scope); key.appID == appID && production && p.Mode == "enforce" {
			found["binding_policy"] = true
		}
	}
	return slices.Sorted(maps.Keys(found))
}

func (m *MemStore) ProjectReleaseStart(_ context.Context, accountID, projectID string) (ProjectReleaseStart, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.projectReleaseStartLocked(accountID, projectID)
}

func (m *MemStore) CopyProjectReleaseStartValues(_ context.Context, accountID, projectID string, planned ProjectReleaseStart, replace bool) (ProjectReleaseStartCopy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	plan, err := m.projectReleaseStartLocked(accountID, projectID)
	if err != nil {
		return ProjectReleaseStartCopy{}, err
	}
	if !plan.copyable(planned, replace) {
		return ProjectReleaseStartCopy{}, ErrConflict
	}
	var copied ProjectReleaseStartCopy
	now := time.Now().UTC()
	for _, app := range plan.Apps {
		for _, key := range app.ChangedVariables {
			delete(m.envs, envKey{app.AppID, "production", key})
		}
		for _, key := range app.ChangedSecrets {
			delete(m.secrets, secretKey{app.AppID, "production", key})
		}
		for _, key := range app.Variables {
			target := envKey{app.AppID, "production", key}
			if _, exists := m.envs[target]; exists {
				continue
			}
			v := m.envs[envKey{app.AppID, DefaultEnvScope, key}]
			v.Scope, v.CreatedAt, v.UpdatedAt = "production", now, now
			m.envs[target] = v
			copied.Variables = append(copied.Variables, ProjectReleaseStartKey{app.AppID, key})
		}
		for _, key := range app.Secrets {
			target := secretKey{app.AppID, "production", key}
			if _, exists := m.secrets[target]; exists {
				continue
			}
			v := m.secrets[secretKey{app.AppID, DefaultEnvScope, key}]
			m.secrets[target] = AppSecret{AccountID: v.AccountID, AppID: v.AppID, Scope: "production", Key: key, SecretClass: v.SecretClass,
				Ciphertext: slices.Clone(v.Ciphertext), Kid: v.Kid, ValueHash: v.ValueHash, SecretVersion: v.SecretVersion,
				DeliveryVersion: 1, DeliveryStatus: SecretDeliveryPending, UpdatedAt: now}
			copied.Secrets = append(copied.Secrets, ProjectReleaseStartKey{app.AppID, key})
		}
	}
	return copied, nil
}

func (m *MemStore) PublishFirstProjectRelease(ctx context.Context, accountID, projectID, hash string, ttlSeconds int, members []ProjectReleaseMember) (ProjectReleaseSet, error) {
	if !validReleaseTTL(ttlSeconds) || len(members) == 0 || len(members) > api.ProjectReleaseSetMaxMembers {
		return ProjectReleaseSet{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return ProjectReleaseSet{}, err
	}
	plan, err := m.projectReleaseStartLocked(accountID, projectID)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if !plan.publishable(hash) {
		return ProjectReleaseSet{}, ErrConflict
	}
	expectedActive := ""
	release, err := m.publishGuardedProjectReleaseSetLocked(ctx, accountID, projectID, "production", &expectedActive, nil, ttlSeconds, members)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	for id, b := range m.objectBuckets {
		if slices.ContainsFunc(plan.Apps, func(a ProjectReleaseStartApp) bool { return releaseStartMovesBucket(b, a.AppID) }) {
			b.Scope = "production"
			m.objectBuckets[id] = b
		}
	}
	for _, app := range plan.Apps {
		m.moveReleaseStartSyncsLocked(app)
	}
	for _, member := range release.Members {
		for id, d := range m.deployments {
			if d.AppID == member.AppID && normalizedDeploymentScope(d.Scope) == DefaultEnvScope && d.Status == DeployLive {
				m.retireServingSiblingLocked(id, d, member.DeploymentID)
			}
		}
	}
	return release, nil
}

func (m *MemStore) DiscardProjectReleaseStartValues(_ context.Context, accountID, projectID string, copied ProjectReleaseStartCopy) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	plan, err := m.projectReleaseStartLocked(accountID, projectID)
	if err != nil {
		return err
	}
	if plan.ActiveReleaseID != "" {
		return ErrConflict
	}
	for _, key := range copied.BucketKeys {
		if _, err := m.revokeObjectS3ComputeBindingLocked(accountID, key.BucketID, key.ID); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	for _, c := range copied.Variables {
		delete(m.envs, envKey{c.AppID, "production", c.Key})
	}
	for _, c := range copied.Secrets {
		delete(m.secrets, secretKey{c.AppID, "production", c.Key})
	}
	return nil
}
