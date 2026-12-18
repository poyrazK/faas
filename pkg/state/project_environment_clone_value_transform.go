package state

import (
	"fmt"
	"sort"
)

// ProjectEnvironmentCloneSecretValue is one sealed app secret as a full
// clone copies it. Ciphertext stays sealed; only apid can open it.
type ProjectEnvironmentCloneSecretValue struct {
	Key           string
	Ciphertext    []byte
	Kid           string
	ValueHash     string
	SecretClass   string
	SecretVersion int64
}

// ProjectEnvironmentCloneAppValues is one app's captured values: its
// variables and the secrets the clone copies as sealed values. Managed
// credentials are absent: their owners issue the stage's own.
type ProjectEnvironmentCloneAppValues struct {
	AppID     string
	Variables map[string]string
	Secrets   []ProjectEnvironmentCloneSecretValue
}

// ProjectEnvironmentCloneValueOverride changes the stage's copy of one app's
// values. Variables replaces values of captured variables; DropSecrets omits
// captured secrets; Secrets replaces captured secrets of the same key or adds
// new ones.
type ProjectEnvironmentCloneValueOverride struct {
	Variables   map[string]string
	DropSecrets []string
	Secrets     []ProjectEnvironmentCloneSecretValue
}

// ProjectEnvironmentCloneValueTransform decides how a stage's values differ
// from the source's (ADR-590 amendment 2026-12-18). It runs inside the
// materialization transaction once the target environment exists, so it
// must only compute: no I/O. Apps it returns no override for are copied
// unchanged.
type ProjectEnvironmentCloneValueTransform func(environmentID string, apps []ProjectEnvironmentCloneAppValues) (map[string]ProjectEnvironmentCloneValueOverride, error)

// cloneTransformedValues applies clone.valueTransform to the captured values
// and returns the values to copy. Without a transform it returns them as
// captured.
func cloneTransformedValues(clone ProjectEnvironmentClone) (map[string]projectCloneWorkloadValues, error) {
	if clone.valueTransform == nil {
		return clone.capturedValues, nil
	}
	if clone.targetEnvironmentID == "" {
		return nil, ErrConflict
	}
	apps := make([]ProjectEnvironmentCloneAppValues, 0, len(clone.capturedValues))
	for appID, values := range clone.capturedValues {
		view := ProjectEnvironmentCloneAppValues{AppID: appID, Variables: map[string]string{}}
		for _, v := range values.Variables {
			view.Variables[v.Key] = v.Value
		}
		for _, secret := range values.Secrets {
			if cloneSecretManagedID(secret) != "" {
				continue
			}
			ciphertext, err := cloneSecretCiphertext(secret)
			if err != nil {
				return nil, err
			}
			view.Secrets = append(view.Secrets, ProjectEnvironmentCloneSecretValue{Key: secret.Key, Ciphertext: ciphertext, Kid: secret.Kid,
				ValueHash: secret.ValueHash, SecretClass: secret.SecretClass, SecretVersion: secret.SecretVersion})
		}
		apps = append(apps, view)
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].AppID < apps[j].AppID })
	overrides, err := clone.valueTransform(clone.targetEnvironmentID, apps)
	if err != nil {
		return nil, fmt.Errorf("transform stage values: %w", err)
	}
	out := make(map[string]projectCloneWorkloadValues, len(clone.capturedValues))
	for appID, values := range clone.capturedValues {
		override, ok := overrides[appID]
		if !ok {
			out[appID] = values
			continue
		}
		changed, err := applyCloneValueOverride(appID, clone.capturedValueScopes[appID], values, override, clone.secretCountMax)
		if err != nil {
			return nil, fmt.Errorf("transform stage values of app %s: %w", appID, err)
		}
		out[appID] = changed
	}
	for appID := range overrides {
		if _, ok := clone.capturedValues[appID]; !ok {
			return nil, ErrConflict
		}
	}
	return out, nil
}

// applyCloneValueOverride returns values with override applied. It never adds
// variables, never touches managed credentials and refuses a result over the
// plan's secret count.
func applyCloneValueOverride(appID, scope string, values projectCloneWorkloadValues, override ProjectEnvironmentCloneValueOverride, secretCountMax int) (projectCloneWorkloadValues, error) {
	out := projectCloneWorkloadValues{Variables: append([]projectCloneVariable{}, values.Variables...)}
	seen := map[string]bool{}
	for i, v := range out.Variables {
		if value, ok := override.Variables[v.Key]; ok {
			out.Variables[i].Value = value
			seen[v.Key] = true
		}
	}
	if len(seen) != len(override.Variables) {
		return projectCloneWorkloadValues{}, ErrConflict
	}
	drop, replace := map[string]bool{}, map[string]ProjectEnvironmentCloneSecretValue{}
	for _, key := range override.DropSecrets {
		drop[key] = true
	}
	for _, secret := range override.Secrets {
		if secret.Key == "" || len(secret.Ciphertext) == 0 || secret.Kid == "" || secret.ValueHash == "" || drop[secret.Key] {
			return projectCloneWorkloadValues{}, ErrConflict
		}
		if _, dup := replace[secret.Key]; dup {
			return projectCloneWorkloadValues{}, ErrConflict
		}
		replace[secret.Key] = secret
	}
	captured := map[string]bool{}
	for _, secret := range values.Secrets {
		captured[secret.Key] = true
		if cloneSecretManagedID(secret) != "" {
			if drop[secret.Key] || replace[secret.Key].Key != "" {
				return projectCloneWorkloadValues{}, ErrConflict
			}
			out.Secrets = append(out.Secrets, secret)
			continue
		}
		if drop[secret.Key] {
			continue
		}
		if next, ok := replace[secret.Key]; ok {
			out.Secrets = append(out.Secrets, sealedCloneSecret(secret.AppID, secret.Scope, next))
			continue
		}
		out.Secrets = append(out.Secrets, secret)
	}
	for key := range drop {
		if !captured[key] {
			return projectCloneWorkloadValues{}, ErrConflict
		}
	}
	keys := make([]string, 0, len(replace))
	for key := range replace {
		if !captured[key] {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		out.Secrets = append(out.Secrets, sealedCloneSecret(appID, scope, replace[key]))
	}
	if secretCountMax > 0 && len(out.Secrets) > len(values.Secrets) && len(out.Secrets) > secretCountMax {
		return projectCloneWorkloadValues{}, &ProjectEnvironmentCloneQuotaError{Resource: "secrets", Limit: secretCountMax, Observed: len(out.Secrets)}
	}
	return out, nil
}

func sealedCloneSecret(appID, scope string, value ProjectEnvironmentCloneSecretValue) projectCloneSecret {
	return projectCloneSecret{AppID: appID, Scope: scope, Key: value.Key, Ciphertext: fmt.Sprintf("\\x%x", value.Ciphertext), Kid: value.Kid,
		ValueHash: value.ValueHash, SecretClass: value.SecretClass, SecretVersion: value.SecretVersion}
}
