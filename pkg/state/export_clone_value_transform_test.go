package state

// CloneValueTransformDigestForTest and CloneTransformedTargetMatchesForTest
// expose the ADR-590 amendment 2026-12-18 publication proof. Values are
// (key, value) pairs; secrets are key -> ciphertext, with "managed:" keys
// standing for a managed credential.
func CloneValueTransformDigestForTest(capturedVars, targetVars, capturedSecrets, targetSecrets map[string]string) (string, error) {
	return cloneValueTransformDigest(testCloneValues(capturedVars, capturedSecrets), testCloneValues(targetVars, targetSecrets))
}

func CloneTransformedTargetMatchesForTest(expectedVars, targetVars, expectedSecrets, targetSecrets map[string]string, digest string) bool {
	expected, target := testCloneValues(expectedVars, expectedSecrets), testCloneValues(targetVars, targetSecrets)
	overlay, ok := transformedCloneTargetValues(expected, target, digest)
	if !ok {
		return false
	}
	scopes := map[string]string{"app": "stage"}
	want, err := projectCloneValuesHash(scopes, overlay.Variables, overlay.Secrets)
	if err != nil {
		return false
	}
	got, err := projectCloneValuesHash(scopes, target.Variables, target.Secrets)
	return err == nil && got == want
}

func testCloneValues(variables, secrets map[string]string) projectCloneWorkloadValues {
	var out projectCloneWorkloadValues
	for key, value := range variables {
		out.Variables = append(out.Variables, projectCloneVariable{AppID: "app", Scope: "stage", Key: key, Value: value})
	}
	for key, ciphertext := range secrets {
		secret := projectCloneSecret{AppID: "app", Scope: "stage", Key: key, Ciphertext: ciphertext, Kid: "kid", ValueHash: "hash", SecretClass: "persistent", SecretVersion: 1}
		if len(key) > 8 && key[:8] == "managed:" {
			secret.Key, secret.ManagedPostgresBindingID = key[8:], "binding"
		}
		out.Secrets = append(out.Secrets, secret)
	}
	return out
}

// CloneTransformedVariablesForTest runs cloneTransformedValues on one app
// "app" with variables and returns the stage's variables.
func CloneTransformedVariablesForTest(newLogins bool, transform ProjectEnvironmentCloneValueTransform, variables map[string]string) (map[string]string, error) {
	clone := ProjectEnvironmentClone{capturedValues: map[string]projectCloneWorkloadValues{"app": testCloneValues(variables, nil)},
		capturedValueScopes: map[string]string{"app": "production"}, capturedNewLogins: newLogins, valueTransform: transform, targetEnvironmentID: "env"}
	out, _, err := cloneTransformedValues(clone)
	if err != nil {
		return nil, err
	}
	got := map[string]string{}
	for _, v := range out["app"].Variables {
		got[v.Key] = v.Value
	}
	return got, nil
}
