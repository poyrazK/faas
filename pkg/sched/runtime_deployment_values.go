package sched

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apisupabase"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/state"
)

type runtimeDeploymentValues struct {
	Snapshot    state.RuntimeAppValuesSnapshot
	APIEnv      []fcvm.APIEnvEntry
	MainSecrets sealedEnvDelivery
	ConfigFence state.RuntimeAppConfigFence
	Inputs      state.RuntimeConfigInputs
}

// releaseDiffConfig uses the primary workload inputs sent to vmmd. Project
// configuration is already precedence-filtered; a delivered secret also
// shadows a plaintext variable with the same guest key.
func (values runtimeDeploymentValues) releaseDiffConfig() *state.DeploymentRuntimeConfig {
	config := &state.DeploymentRuntimeConfig{
		Variables: make(map[string]state.DeploymentRuntimeConfigEntry),
		Secrets:   make(map[string]state.DeploymentRuntimeConfigEntry),
		Postgres:  values.releasePostgresBindings(false),
	}
	for _, row := range values.Snapshot.Inherited {
		config.Variables[row.Key] = state.DeploymentRuntimeConfigEntry{Origin: api.ReleaseDiffProjectEnvironmentConfig,
			Fingerprint: releaseConfigFingerprint("variable", values.Snapshot.AppID, row.Key, row.Value)}
	}
	for key, value := range values.Inputs.Variables {
		config.Variables[key] = state.DeploymentRuntimeConfigEntry{Origin: api.ReleaseDiffAppConfig,
			Fingerprint: releaseConfigFingerprint("variable", values.Snapshot.AppID, key, value)}
	}
	appSecrets := make(map[string]state.AppSecret, len(values.Snapshot.Secrets))
	for _, row := range values.Snapshot.Secrets {
		appSecrets[row.Key] = row
	}
	projectSecrets := make(map[string]state.ProjectEnvironmentSecret, len(values.Snapshot.InheritedSecrets))
	for _, row := range values.Snapshot.InheritedSecrets {
		projectSecrets[row.Key] = row
	}
	for _, entry := range values.MainSecrets.Entries {
		// Use the scoped version and creation identity, never secret values,
		// ciphertext, or value hashes. Including identity catches re-creation
		// at version one and changes to an alias's selected source.
		if ref, ok := values.MainSecrets.References[entry.Key]; ok {
			row, found := appSecrets[strings.TrimPrefix(ref, api.SecretRefPrefix)]
			if !found {
				return &state.DeploymentRuntimeConfig{}
			}
			config.Secrets[entry.Key] = state.DeploymentRuntimeConfigEntry{Origin: api.ReleaseDiffAppConfig,
				Fingerprint: releaseConfigFingerprint("app secret", row.AppID, row.Scope, row.Key, row.CreatedAt.UTC(), row.SecretVersion)}
		} else {
			row, found := projectSecrets[entry.Key]
			if !found {
				return &state.DeploymentRuntimeConfig{}
			}
			config.Secrets[entry.Key] = state.DeploymentRuntimeConfigEntry{Origin: api.ReleaseDiffProjectEnvironmentConfig,
				Fingerprint: releaseConfigFingerprint("project secret", row.ProjectID, row.EnvironmentSlug, row.Key, row.CreatedAt.UTC(), row.SecretVersion)}
		}
		delete(config.Variables, entry.Key)
	}
	return config
}

func (values runtimeDeploymentValues) releasePostgresBindings(migration bool) state.ReleasePostgresBindings {
	// Frozen secret sets do not carry the resource identity of the sealed row.
	if values.Snapshot.ReleaseSecretsPinned {
		return nil
	}
	rows := make(map[string]state.AppSecret, len(values.Snapshot.Secrets))
	for _, row := range values.Snapshot.Secrets {
		rows[row.Key] = row
	}
	bindings := make(state.ReleasePostgresBindings)
	for _, entry := range values.MainSecrets.Entries {
		key := entry.Key
		ref, ok := values.MainSecrets.References[key]
		if !ok {
			continue
		}
		row, found := rows[strings.TrimPrefix(ref, api.SecretRefPrefix)]
		if !found {
			return nil
		}
		if row.ManagedPostgresBindingID == "" {
			continue
		}
		if row.ManagedPostgresAccess == "" {
			return nil
		}
		if (row.ManagedPostgresAccess == "migration") != migration {
			continue
		}
		if row.ManagedPostgresDatabaseID == "" {
			return nil
		}
		bindings[key] = state.ReleasePostgresBinding{
			DatabaseID: row.ManagedPostgresDatabaseID, DatabaseName: row.ManagedPostgresDatabaseName,
			Access: row.ManagedPostgresAccess, BindingID: row.ManagedPostgresBindingID,
			CredentialGeneration: row.ManagedCredentialGeneration,
		}
	}
	return bindings
}

func releaseConfigFingerprint(parts ...any) string {
	raw, _ := json.Marshal(parts)
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func runtimeValuesHaveEphemeralSecrets(snapshot state.RuntimeAppValuesSnapshot) bool {
	for _, row := range snapshot.Secrets {
		if row.SecretClass == state.SecretClassEphemeral {
			return true
		}
	}
	return false
}

func (e *Engine) loadRuntimeDeploymentValues(ctx context.Context, app state.App, dep state.Deployment) (runtimeDeploymentValues, error) {
	return e.loadRuntimeDeploymentValuesForTask(ctx, app, dep, false)
}

func (e *Engine) loadRuntimeDeploymentValuesForTask(ctx context.Context, app state.App, dep state.Deployment, release bool) (runtimeDeploymentValues, error) {
	reads := e.readRuntimeDeploymentInputs(ctx, app.AccountID, dep)
	if reads.snapshotErr == nil {
		if err := apisupabase.CheckBinding(ctx, e.store, app, reads.snapshot); err != nil {
			return runtimeDeploymentValues{}, err
		}
	}
	return buildRuntimeDeploymentValues(app, dep, reads, release)
}

// buildRuntimeDeploymentValues checks and assembles the values from their
// three reads. It reads nothing, so the owner cache can keep the reads and
// build fresh values, with their own maps and slices, for every wake.
func buildRuntimeDeploymentValues(app state.App, dep state.Deployment, reads runtimeDeploymentInputs, release bool) (runtimeDeploymentValues, error) {
	accountID := app.AccountID
	if reads.boundaryErr != nil {
		return runtimeDeploymentValues{}, reads.boundaryErr
	}
	boundary := reads.boundary
	if !reads.stamped {
		boundary = time.Unix(0, 0).UTC()
	}
	snapshot, err := reads.snapshot, reads.snapshotErr
	if err != nil {
		return runtimeDeploymentValues{}, fmt.Errorf("read owned deployment values: %w", err)
	}
	if !snapshot.MatchesRuntimeInputs(app, dep) || snapshot.AccountID != accountID || snapshot.AppID != dep.AppID || snapshot.DeploymentID != dep.ID ||
		snapshot.Scope != normalizedDeploymentScope(dep.Scope) || api.ValidateScope(snapshot.Scope) != nil ||
		!sameRuntimeJSON(snapshot.SecretGrants.OverrideEnvSecrets, dep.OverrideEnvSecrets) ||
		!sameRuntimeJSON(snapshot.SecretGrants.Sidecars, dep.Sidecars) || snapshot.SecretGrants.ReloadSignal != dep.SecretReloadSignal {
		return runtimeDeploymentValues{}, fmt.Errorf("deployment runtime value owner or grants changed: %w", state.ErrConflict)
	}
	var refs map[string]string
	if len(snapshot.SecretGrants.OverrideEnvSecrets) > 0 {
		if err := json.Unmarshal(snapshot.SecretGrants.OverrideEnvSecrets, &refs); err != nil {
			return runtimeDeploymentValues{}, fmt.Errorf("decode runtime secret grants: %w", err)
		}
	}
	for key, ref := range refs {
		if api.ValidateEnvKey(key) != nil || !strings.HasPrefix(ref, api.SecretRefPrefix) || !api.SecretRefNameRe.MatchString(strings.TrimPrefix(ref, api.SecretRefPrefix)) {
			return runtimeDeploymentValues{}, fmt.Errorf("invalid runtime secret grant: %w", state.ErrConflict)
		}
	}
	result := runtimeDeploymentValues{Snapshot: snapshot, Inputs: state.RuntimeConfigInputs{Scope: snapshot.Scope, Boundary: boundary, ProjectConfig: snapshot.ProjectConfig, Variables: map[string]string{}, SecretVersions: map[string]int64{}}}
	// ADR-1136: project environment variables sit below the app's own rows,
	// which the state layer already removed from Inherited. Their version is
	// observation metadata. Freshness still compares the app rows and the
	// existing scope boundary.
	for _, row := range snapshot.Inherited {
		result.APIEnv = append(result.APIEnv, fcvm.APIEnvEntry{Key: row.Key, Value: row.Value})
	}
	keys := map[string]bool{}
	for _, row := range snapshot.Values {
		if row.AccountID != accountID || row.AppID != dep.AppID || row.Scope != snapshot.Scope || api.ValidateEnvKey(row.Key) != nil || keys[row.Key] {
			return runtimeDeploymentValues{}, fmt.Errorf("invalid runtime environment projection: %w", state.ErrConflict)
		}
		keys[row.Key] = true
		result.Inputs.Variables[row.Key] = row.Value
		if row.UpdatedAt.After(result.Inputs.Boundary) {
			result.Inputs.Boundary = row.UpdatedAt
		}
		result.APIEnv = append(result.APIEnv, fcvm.APIEnvEntry{Key: row.Key, Value: row.Value})
	}
	// The intent was read for normalizedDeploymentScope(dep.Scope), which the
	// check above requires snapshot.Scope to equal.
	intent := reads.intent
	if reads.intentErr != nil {
		return runtimeDeploymentValues{}, reads.intentErr
	}
	result.MainSecrets, err = sealedEnvDeliveryFromRowsWithIntent(snapshot.Secrets, accountID, dep.AppID, snapshot.Scope, refs, release, intent, true)
	if err != nil {
		return runtimeDeploymentValues{}, err
	}
	// ADR-1139: an explicit secret selection is a least-privilege grant and
	// inherits nothing; otherwise project secrets go first so vmmd lets the
	// app's own entries win. Only the inherited key names enter the receipt.
	inheritedCount := 0
	if len(refs) == 0 {
		appSecretCount := len(result.MainSecrets.Entries)
		result.MainSecrets.Entries = withInheritedProjectSecrets(snapshot.InheritedSecrets, result.MainSecrets.Entries)
		inheritedCount = len(result.MainSecrets.Entries) - appSecretCount
	}
	if result.Inputs.ProjectConfig != nil {
		result.Inputs.InheritedSecretKeys = make([]string, 0, inheritedCount)
		for _, entry := range result.MainSecrets.Entries[:inheritedCount] {
			result.Inputs.InheritedSecretKeys = append(result.Inputs.InheritedSecretKeys, entry.Key)
		}
		slices.Sort(result.Inputs.InheritedSecretKeys)
	}
	result.MainSecrets.Fence, err = state.NewRuntimeAppSecretFence(snapshot)
	if err != nil {
		return runtimeDeploymentValues{}, fmt.Errorf("capture runtime secret delivery owner: %w", err)
	}
	result.ConfigFence, err = state.NewRuntimeAppConfigFence(snapshot)
	if err != nil {
		return runtimeDeploymentValues{}, fmt.Errorf("capture runtime configuration: %w", err)
	}
	return result, nil
}

// withInheritedProjectSecrets prepends the inherited project secrets the app
// does not deliver itself. Each entry names its single source key, so vmmd
// refuses an envelope that holds anything else.
func withInheritedProjectSecrets(inherited []state.ProjectEnvironmentSecret, own []fcvm.SealedEnvEntry) []fcvm.SealedEnvEntry {
	if len(inherited) == 0 {
		return own
	}
	delivered := make(map[string]bool, len(own))
	for _, entry := range own {
		delivered[entry.Key] = true
	}
	entries := make([]fcvm.SealedEnvEntry, 0, len(inherited)+len(own))
	for _, secret := range inherited {
		// build.ssh keys are build-only (ADR-20261207173000).
		if delivered[secret.Key] || api.IsBuildOnlySecretKey(secret.Key) {
			continue
		}
		entries = append(entries, fcvm.SealedEnvEntry{Key: secret.Key, Ciphertext: append([]byte(nil), secret.Ciphertext...), SourceKey: secret.Key})
	}
	return append(entries, own...)
}

func sameRuntimeJSON(a, b []byte) bool {
	normalize := func(raw []byte) ([]byte, error) {
		if len(raw) == 0 {
			raw = []byte("null")
		}
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return json.Marshal(value)
	}
	left, le := normalize(a)
	right, re := normalize(b)
	return le == nil && re == nil && bytes.Equal(left, right)
}

// sameRuntimeValuesSnapshot compares the owned configuration selected for a
// paused restore, excluding mutable observations. Plaintext is compared only
// in memory and is never included in an error or log.
func sameRuntimeValuesSnapshot(a, b state.RuntimeAppValuesSnapshot) bool {
	left, leftErr := state.NewRuntimeAppConfigFence(a)
	right, rightErr := state.NewRuntimeAppConfigFence(b)
	return leftErr == nil && rightErr == nil && left == right
}

// runtimeDeploymentInputs are the three independent reads behind
// loadRuntimeDeploymentValuesForTask. They run concurrently, one round trip
// on the wake path instead of three in a row; the caller checks their errors
// in the order the reads used to run, so the result is unchanged.
type runtimeDeploymentInputs struct {
	boundary    time.Time
	stamped     bool
	boundaryErr error
	snapshot    state.RuntimeAppValuesSnapshot
	snapshotErr error
	intent      state.AppEnvironmentSecretIntent
	intentErr   error
}

func (e *Engine) readRuntimeDeploymentInputs(ctx context.Context, accountID string, dep state.Deployment) runtimeDeploymentInputs {
	var in runtimeDeploymentInputs
	concurrently(
		func() {
			in.boundary, in.stamped, in.boundaryErr = state.RuntimeConfigChangedAtForScope(ctx, e.store, dep.AppID, dep.Scope)
		},
		func() {
			in.snapshot, in.snapshotErr = e.store.RuntimeAppValuesForDeployment(ctx, accountID, dep.AppID, dep.ID)
		},
		func() {
			if reader, ok := e.store.(state.AppEnvironmentSecretIntentReader); ok {
				in.intent, in.intentErr = reader.AppEnvironmentSecretIntent(ctx, accountID, dep.AppID, normalizedDeploymentScope(dep.Scope))
			}
		},
	)
	return in
}

// concurrently runs fns at once and returns when all have finished. Each fn
// writes only its own results.
func concurrently(fns ...func()) {
	if len(fns) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, fn := range fns[1:] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}
	fns[0]()
	wg.Wait()
}
