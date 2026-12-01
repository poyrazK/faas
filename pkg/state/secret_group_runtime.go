// adr: 20261130214124
package state

import (
	"encoding/json"
	"time"
)

// Secret group link targets, which are also the layers of a runtime snapshot
// (ADR-20261130214124 §4).
const (
	SecretGroupTargetEnvironment = "environment"
	SecretGroupTargetApp         = "app"
)

// SecretGroupSource is the Source of an inherited value from a secret group.
func SecretGroupSource(group string) string { return "group:" + group }

// runtimeGroupSecret is one linked secret group value a deployment reads.
type runtimeGroupSecret struct {
	Layer, Group string
	Secret       ProjectEnvironmentSecret
}

// withSecretGroupValues merges linked secret group values into the inherited
// project secrets, lowest precedence first: groups linked to the project
// environment, then the project environment's own secrets, then groups linked
// to the app and scope (ADR-20261130214124 §4). Any variable wins over a group
// value, so keys the app or its project environment set as variables stay
// out, and keys the app sets as secrets stay out as for project secrets. The
// result is sorted by key.
func withSecretGroupValues(snapshot RuntimeAppValuesSnapshot, project []ProjectEnvironmentSecret, groups []runtimeGroupSecret) []ProjectEnvironmentSecret {
	if len(groups) == 0 {
		return project
	}
	variables := make(map[string]bool, len(snapshot.Inherited))
	for _, row := range snapshot.Inherited {
		variables[row.Key] = true
	}
	merged := make(map[string]ProjectEnvironmentSecret, len(project)+len(groups))
	layer := func(name string) {
		for _, row := range groups {
			if row.Layer != name || variables[row.Secret.Key] {
				continue
			}
			secret := row.Secret
			secret.Ciphertext = append([]byte(nil), secret.Ciphertext...)
			secret.Source = SecretGroupSource(row.Group)
			merged[secret.Key] = secret
		}
	}
	layer(SecretGroupTargetEnvironment)
	for _, row := range project {
		merged[row.Key] = row
	}
	layer(SecretGroupTargetApp)
	rows := make([]ProjectEnvironmentSecret, 0, len(merged))
	for _, row := range merged {
		rows = append(rows, row)
	}
	return inheritedProjectSecrets(snapshot, rows)
}

// decodeSecretGroupValues reads ReadRuntimeAppValuesForDeployment's
// group_secrets column.
func decodeSecretGroupValues(snapshot RuntimeAppValuesSnapshot, projectID string, raw []byte) ([]runtimeGroupSecret, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var values []struct {
		Layer         string    `json:"layer"`
		Group         string    `json:"group"`
		Key           string    `json:"key"`
		Ciphertext    []byte    `json:"ciphertext"`
		Kid           string    `json:"kid"`
		ValueHash     string    `json:"value_hash"`
		SecretVersion int64     `json:"secret_version"`
		CreatedAt     time.Time `json:"created_at"`
		UpdatedAt     time.Time `json:"updated_at"`
	}
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, ErrConflict
	}
	rows := make([]runtimeGroupSecret, 0, len(values))
	for _, value := range values {
		if value.Layer != SecretGroupTargetEnvironment && value.Layer != SecretGroupTargetApp {
			return nil, ErrConflict
		}
		rows = append(rows, runtimeGroupSecret{Layer: value.Layer, Group: value.Group, Secret: ProjectEnvironmentSecret{
			AccountID: snapshot.AccountID, ProjectID: projectID, EnvironmentSlug: workloadEnvironmentSlug(snapshot.Scope),
			Key: value.Key, Ciphertext: value.Ciphertext, Kid: value.Kid, ValueHash: value.ValueHash,
			SecretVersion: value.SecretVersion, CreatedAt: value.CreatedAt.UTC(), UpdatedAt: value.UpdatedAt.UTC(),
		}})
	}
	return rows, nil
}

// runtimeSecretGroupValuesLocked mirrors the group_secrets column.
func (m *MemStore) runtimeSecretGroupValuesLocked(snapshot RuntimeAppValuesSnapshot) []runtimeGroupSecret {
	app := m.apps[snapshot.AppID]
	environment := workloadEnvironmentSlug(snapshot.Scope)
	var rows []runtimeGroupSecret
	for _, link := range m.secretGroupLinksSortedLocked() {
		if link.AccountID != snapshot.AccountID {
			continue
		}
		reaches := false
		switch link.Target.Kind {
		case SecretGroupTargetEnvironment:
			reaches = inheritsProjectEnvironment(app) && link.Target.ProjectID == app.ProjectID && link.Target.EnvironmentSlug == environment
		case SecretGroupTargetApp:
			reaches = link.Target.AppID == snapshot.AppID && link.Target.Scope == snapshot.Scope
		}
		group, ok := m.secretGroups[link.GroupID]
		if !reaches || !ok || group.AccountID != snapshot.AccountID {
			continue
		}
		for _, value := range m.secretGroupValuesLocked(group.ID) {
			rows = append(rows, runtimeGroupSecret{Layer: link.Target.Kind, Group: group.Name, Secret: ProjectEnvironmentSecret{
				AccountID: snapshot.AccountID, ProjectID: app.ProjectID, EnvironmentSlug: environment,
				Key: value.Key, Ciphertext: value.Ciphertext, Kid: value.Kid, ValueHash: value.ValueHash,
				SecretVersion: value.SecretVersion, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
			}})
		}
	}
	return rows
}
