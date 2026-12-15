package state

import "fmt"

// SelectAppSecretsForDelivery applies the binding privilege boundary before
// ciphertext reaches a workload. The release flag comes from a persisted task
// kind. An explicit serving reference cannot opt into migration credentials.
// Release tasks receive migration bindings even when the serving allowlist
// restricts ordinary secrets. Build-only secrets (ADR-20261209114649) never
// reach a workload: they are skipped, explicit references included, without
// an error, so flagging a referenced secret build-only stops its delivery on
// the next start instead of failing it.
func SelectAppSecretsForDelivery(rows []AppSecret, requested map[string]string, release bool) ([]AppSecret, error) {
	return selectAppSecrets(rows, requested, release, false)
}

// CheckBuildSecretSource applies the delivery policy to a secret a build
// reads: migration credentials stay release-only, and build-only secrets are
// allowed.
func CheckBuildSecretSource(row AppSecret, source, ref string) error {
	_, err := selectAppSecrets([]AppSecret{row}, map[string]string{source: ref}, false, true)
	return err
}

// BuildOnlySecretKeys returns the keys of rows flagged build-only.
func BuildOnlySecretKeys(rows []AppSecret) map[string]bool {
	keys := map[string]bool{}
	for _, row := range rows {
		if row.SecretClass == SecretClassBuild {
			keys[row.Key] = true
		}
	}
	return keys
}

func selectAppSecrets(rows []AppSecret, requested map[string]string, release, build bool) ([]AppSecret, error) {
	selected := make([]AppSecret, 0, len(rows))
	found := make(map[string]bool, len(rows))
	for _, row := range rows {
		migration := false
		if row.ManagedPostgresBindingID != "" {
			switch row.ManagedPostgresAccess {
			case "read_write", "read_only", "data_api", "auth", "session":
			case "migration":
				migration = true
			default:
				return nil, fmt.Errorf("managed PostgreSQL secret %q has unavailable access metadata", row.Key)
			}
		}
		_, explicit := requested[row.Key]
		if row.SecretClass == SecretClassBuild && !build {
			found[row.Key] = true
			continue
		}
		if migration && !release {
			if explicit {
				return nil, fmt.Errorf("secret %q is restricted to release tasks", row.Key)
			}
			continue
		}
		if len(requested) > 0 && !explicit && (!release || !migration) {
			continue
		}
		selected = append(selected, row)
		found[row.Key] = true
	}
	for key := range requested {
		if !found[key] {
			return nil, fmt.Errorf("missing app_secrets row for %q", key)
		}
	}
	return selected, nil
}
