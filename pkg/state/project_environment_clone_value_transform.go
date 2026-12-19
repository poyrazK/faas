package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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
// values. Variables replaces values of captured variables; DropVariables and
// DropSecrets omit captured ones; Secrets replaces captured secrets of the
// same key or adds new ones.
type ProjectEnvironmentCloneValueOverride struct {
	Variables     map[string]string
	DropVariables []string
	DropSecrets   []string
	Secrets       []ProjectEnvironmentCloneSecretValue
	// DataAPIMCPKey, when set, is the stage's own Data API MCP key. The
	// materialization stores it with the source key's subject and modes and
	// copies the source's agent scopes to it.
	DataAPIMCPKey *ProjectEnvironmentCloneMCPKey
}

// ProjectEnvironmentCloneMCPKey is a stage's MCP server key, sealed by apid
// to the stage. SourceEnvironmentID names the source's key: "" is
// production's.
type ProjectEnvironmentCloneMCPKey struct {
	Sealed              []byte
	SourceEnvironmentID string
}

// ProjectEnvironmentCloneValueTransform decides how a stage's values differ
// from the source's (ADR-590 amendment 2026-12-18). It runs inside the
// materialization transaction once the target environment exists, so it
// must only compute: no I/O. Apps it returns no override for are copied
// unchanged.
type ProjectEnvironmentCloneValueTransform func(environmentID string, apps []ProjectEnvironmentCloneAppValues) (map[string]ProjectEnvironmentCloneValueOverride, error)

// ErrProjectEnvironmentCloneValueTransformRequired refuses a fresh
// materialization of a capture with data_api or auth logins that has no
// value transform: copied as captured, the stage would hold the source's
// signing keys and MCP key hash.
var ErrProjectEnvironmentCloneValueTransformRequired = errors.New("a stage with Data API or Auth logins needs its own keys")

// capturedCloneNewLogins reports whether any captured workload binds a
// data_api or auth login.
func capturedCloneNewLogins(records []projectCloneWorkloadRecord) bool {
	for _, record := range records {
		if record.snapshot.Bindings == nil {
			continue
		}
		for _, binding := range record.snapshot.Bindings.Postgres {
			if binding.Access == "data_api" || binding.Access == "auth" {
				return true
			}
		}
	}
	return false
}

// cloneTransformedValues applies clone.valueTransform to the captured values
// and returns the values to copy and the stage MCP keys by app. Only a
// capture with data_api or auth logins is transformed (capturedNewLogins);
// any other is copied as captured, which the previous release can publish.
func cloneTransformedValues(clone ProjectEnvironmentClone) (map[string]projectCloneWorkloadValues, map[string]ProjectEnvironmentCloneMCPKey, error) {
	if !clone.capturedNewLogins {
		return clone.capturedValues, nil, nil
	}
	if clone.valueTransform == nil {
		return nil, nil, ErrProjectEnvironmentCloneValueTransformRequired
	}
	if clone.targetEnvironmentID == "" {
		return nil, nil, ErrConflict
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
				return nil, nil, err
			}
			view.Secrets = append(view.Secrets, ProjectEnvironmentCloneSecretValue{Key: secret.Key, Ciphertext: ciphertext, Kid: secret.Kid,
				ValueHash: secret.ValueHash, SecretClass: secret.SecretClass, SecretVersion: secret.SecretVersion})
		}
		apps = append(apps, view)
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].AppID < apps[j].AppID })
	overrides, err := clone.valueTransform(clone.targetEnvironmentID, apps)
	if err != nil {
		return nil, nil, fmt.Errorf("transform stage values: %w", err)
	}
	out := make(map[string]projectCloneWorkloadValues, len(clone.capturedValues))
	keys := map[string]ProjectEnvironmentCloneMCPKey{}
	for appID, values := range clone.capturedValues {
		override, ok := overrides[appID]
		if !ok {
			out[appID] = values
			continue
		}
		changed, err := applyCloneValueOverride(appID, clone.capturedValueScopes[appID], values, override)
		if err != nil {
			return nil, nil, fmt.Errorf("transform stage values of app %s: %w", appID, err)
		}
		out[appID] = changed
		if key := override.DataAPIMCPKey; key != nil {
			if len(key.Sealed) == 0 {
				return nil, nil, ErrConflict
			}
			keys[appID] = *key
		}
	}
	for appID := range overrides {
		if _, ok := clone.capturedValues[appID]; !ok {
			return nil, nil, ErrConflict
		}
	}
	return out, keys, nil
}

// applyCloneValueOverride returns values with override applied. It never adds
// variables and never touches managed credentials; the caller checks the
// result against the plan's quotas.
func applyCloneValueOverride(appID, scope string, values projectCloneWorkloadValues, override ProjectEnvironmentCloneValueOverride) (projectCloneWorkloadValues, error) {
	dropVariable := map[string]bool{}
	for _, key := range override.DropVariables {
		if _, both := override.Variables[key]; both {
			return projectCloneWorkloadValues{}, ErrConflict
		}
		dropVariable[key] = true
	}
	out := projectCloneWorkloadValues{Variables: []projectCloneVariable{}}
	seen := map[string]bool{}
	for _, v := range values.Variables {
		if dropVariable[v.Key] {
			seen[v.Key] = true
			continue
		}
		if value, ok := override.Variables[v.Key]; ok {
			v.Value = value
			seen[v.Key] = true
		}
		out.Variables = append(out.Variables, v)
	}
	if len(seen) != len(override.Variables)+len(dropVariable) {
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
	return out, nil
}

func sealedCloneSecret(appID, scope string, value ProjectEnvironmentCloneSecretValue) projectCloneSecret {
	return projectCloneSecret{AppID: appID, Scope: scope, Key: value.Key, Ciphertext: fmt.Sprintf("\\x%x", value.Ciphertext), Kid: value.Kid,
		ValueHash: value.ValueHash, SecretClass: value.SecretClass, SecretVersion: value.SecretVersion}
}

// cloneValueTransformDigest is the digest of how target's customer values
// differ from captured's, ignoring app and scope; "" when they match.
// Managed credentials are left out: their preparations prove them. The
// materialization transaction records it for each app it changed, and
// publication accepts a stage whose values differ from the capture only by
// exactly that digest (ADR-590 amendment 2026-12-18).
func cloneValueTransformDigest(captured, target projectCloneWorkloadValues) (string, error) {
	type secret struct {
		Ciphertext    string `json:"ciphertext"`
		Kid           string `json:"kid"`
		ValueHash     string `json:"value_hash"`
		SecretClass   string `json:"secret_class"`
		SecretVersion int64  `json:"secret_version"`
	}
	type entry struct {
		Kind   string  `json:"kind"`
		Key    string  `json:"key"`
		Value  *string `json:"value"`
		Secret *secret `json:"secret"`
	}
	variables := func(values projectCloneWorkloadValues) (map[string]string, error) {
		out := make(map[string]string, len(values.Variables))
		for _, v := range values.Variables {
			if _, dup := out[v.Key]; dup {
				return nil, ErrConflict
			}
			out[v.Key] = v.Value
		}
		return out, nil
	}
	secrets := func(values projectCloneWorkloadValues) (map[string]secret, error) {
		out := make(map[string]secret, len(values.Secrets))
		for _, s := range values.Secrets {
			if cloneSecretManagedID(s) != "" {
				continue
			}
			if _, dup := out[s.Key]; dup {
				return nil, ErrConflict
			}
			out[s.Key] = secret{Ciphertext: s.Ciphertext, Kid: s.Kid, ValueHash: s.ValueHash, SecretClass: s.SecretClass, SecretVersion: s.SecretVersion}
		}
		return out, nil
	}
	beforeVars, err := variables(captured)
	if err != nil {
		return "", err
	}
	afterVars, err := variables(target)
	if err != nil {
		return "", err
	}
	beforeSecrets, err := secrets(captured)
	if err != nil {
		return "", err
	}
	afterSecrets, err := secrets(target)
	if err != nil {
		return "", err
	}
	var diff []entry
	for key := range unionKeys(beforeVars, afterVars) {
		before, had := beforeVars[key]
		after, has := afterVars[key]
		if had == has && before == after {
			continue
		}
		e := entry{Kind: "variable", Key: key}
		if has {
			e.Value = &after
		}
		diff = append(diff, e)
	}
	for key := range unionKeys(beforeSecrets, afterSecrets) {
		before, had := beforeSecrets[key]
		after, has := afterSecrets[key]
		if had == has && before == after {
			continue
		}
		e := entry{Kind: "secret", Key: key}
		if has {
			e.Secret = &after
		}
		diff = append(diff, e)
	}
	if len(diff) == 0 {
		return "", nil
	}
	sort.Slice(diff, func(i, j int) bool {
		if diff[i].Kind != diff[j].Kind {
			return diff[i].Kind < diff[j].Kind
		}
		return diff[i].Key < diff[j].Key
	})
	raw, err := json.Marshal(diff)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func unionKeys[V any](a, b map[string]V) map[string]struct{} {
	out := make(map[string]struct{}, len(a)+len(b))
	for k := range a {
		out[k] = struct{}{}
	}
	for k := range b {
		out[k] = struct{}{}
	}
	return out
}

// transformedCloneTargetValues is expected with its customer values taken
// from target, when target's differ from the capture by exactly the recorded
// digest. Managed credentials stay expected's, so they are still proven by
// their preparations.
func transformedCloneTargetValues(expected, target projectCloneWorkloadValues, digest string) (projectCloneWorkloadValues, bool) {
	if digest == "" {
		return expected, false
	}
	got, err := cloneValueTransformDigest(expected, target)
	if err != nil || got != digest {
		return expected, false
	}
	out := projectCloneWorkloadValues{Variables: append([]projectCloneVariable{}, target.Variables...)}
	for _, secret := range expected.Secrets {
		if cloneSecretManagedID(secret) != "" {
			out.Secrets = append(out.Secrets, secret)
		}
	}
	for _, secret := range target.Secrets {
		if cloneSecretManagedID(secret) == "" {
			out.Secrets = append(out.Secrets, secret)
		}
	}
	return out, true
}
