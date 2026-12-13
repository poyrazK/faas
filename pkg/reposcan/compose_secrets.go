package reposcan

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// composeSecretFiles reads a service's secrets: a secret name, or {source,
// target, mode, uid, gid}. Each source must be a top-level secret; one
// declared with environment: NAME becomes the file /run/secrets/<target>
// holding the app secret NAME (ADR-20261023090000). One declared with file:
// reads the app secret api.ComposeFileSecretName names, which `gregale
// deploy` sets from the local file, and an external one the app secret of its
// name: or source name (ADR-20261213183620). A target outside /run/secrets is
// not written, so it is left out with a warning.
func composeSecretFiles(raw any, definitions map[string]any) ([]api.SecretFile, []string, error) {
	if raw == nil {
		return nil, nil, nil
	}
	entries, ok := raw.([]any)
	if !ok {
		return nil, nil, fmt.Errorf("secrets must be a list")
	}
	var out []api.SecretFile
	var warnings []string
	for _, entry := range entries {
		var source, target string
		var mode uint32
		switch typed := entry.(type) {
		case string:
			source = strings.TrimSpace(typed)
		case map[string]any:
			source, _ = typed["source"].(string)
			source = strings.TrimSpace(source)
			target, _ = typed["target"].(string)
			target = strings.TrimSpace(target)
			var err error
			if mode, err = composeSecretMode(typed["mode"]); err != nil {
				return nil, nil, fmt.Errorf("secret %q: %w", source, err)
			}
			if _, uid := typed["uid"]; uid {
				warnings = append(warnings, fmt.Sprintf("secret %q: uid ignored; the file is owned by the service's user", source))
			}
			if _, gid := typed["gid"]; gid {
				warnings = append(warnings, fmt.Sprintf("secret %q: gid ignored; the file is owned by the service's user", source))
			}
		default:
			return nil, nil, fmt.Errorf("secrets entries must be a secret name or {source, target, mode}")
		}
		if source == "" {
			return nil, nil, fmt.Errorf("secrets entries must name a secret")
		}
		definition, declared := definitions[source]
		if !declared {
			return nil, nil, fmt.Errorf("secret %q is not declared under the top-level secrets", source)
		}
		fields, _ := definition.(map[string]any)
		name := composeSecretAppSecret(source, fields)
		if name == "" {
			warnings = append(warnings, fmt.Sprintf("secret %q ignored: only secrets declared with environment:, file: or external: are written to /run/secrets", source))
			continue
		}
		if composeExternal(fields) && api.ValidateSecretKey(name) != nil {
			warnings = append(warnings, fmt.Sprintf("secret %q ignored: external name %q is not an app secret name; set name: to letters, digits and '_', starting with a letter", source, name))
			continue
		}
		file, inDir := composeSecretFileName(source, target)
		if !inDir {
			warnings = append(warnings, fmt.Sprintf("secret %q ignored: target %q is not a file in %s, the only directory secrets are written to", source, target, api.SecretFilesDir))
			continue
		}
		out = append(out, api.SecretFile{Secret: name, Name: file, Mode: mode})
	}
	if err := api.ValidateSecretFiles(out); err != nil {
		return nil, nil, err
	}
	return out, warnings, nil
}

// composeSecretAppSecret names the app secret a top-level secret reads, or ""
// when its declaration has no source Gregale can deliver.
func composeSecretAppSecret(source string, fields map[string]any) string {
	if name, _ := fields["environment"].(string); strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	if file, _ := fields["file"].(string); strings.TrimSpace(file) != "" {
		return api.ComposeFileSecretName(source)
	}
	if composeExternal(fields) {
		if name, _ := fields["name"].(string); strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
		return source
	}
	return ""
}

// composeExternal reads external: true (or the legacy external: {name: …}).
func composeExternal(fields map[string]any) bool {
	switch typed := fields["external"].(type) {
	case bool:
		return typed
	case map[string]any:
		return true
	}
	return false
}

// composeFileSecretKeys are the app secrets a service's file: secrets read,
// which `gregale deploy` sets, so they count as the service's variables.
func composeFileSecretKeys(files []api.SecretFile) []string {
	var keys []string
	for _, file := range files {
		if strings.HasPrefix(file.Secret, "COMPOSE_SECRET_") {
			keys = append(keys, file.Secret)
		}
	}
	return keys
}

// composeSecretFileName returns the file name under /run/secrets. Compose
// reads a relative target as a name in that directory and an absolute one
// as the path itself.
func composeSecretFileName(source, target string) (string, bool) {
	if target == "" {
		return source, true
	}
	if strings.HasPrefix(target, "/") {
		cleaned := path.Clean(target)
		if path.Dir(cleaned) != api.SecretFilesDir {
			return "", false
		}
		return path.Base(cleaned), true
	}
	if strings.Contains(target, "/") {
		return "", false
	}
	return target, true
}

// composeSecretMode reads mode as YAML decodes it: a number (0440 is octal in
// YAML), or a string of octal digits. Zero keeps Compose's default, 0444.
func composeSecretMode(raw any) (uint32, error) {
	var mode uint64
	switch typed := raw.(type) {
	case nil:
		return 0, nil
	case int:
		if typed < 0 {
			return 0, fmt.Errorf("mode must be octal permission bits such as 0440")
		}
		mode = uint64(typed)
	case uint64:
		mode = typed
	case string:
		digits := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(typed), "0o"), "0O")
		parsed, err := strconv.ParseUint(digits, 8, 32)
		if err != nil {
			return 0, fmt.Errorf("mode %q must be octal permission bits such as 0440", typed)
		}
		mode = parsed
	default:
		return 0, fmt.Errorf("mode must be octal permission bits such as 0440")
	}
	if mode > 0o777 {
		return 0, fmt.Errorf("mode %#o must be permission bits (at most 0777)", mode)
	}
	return uint32(mode), nil
}
