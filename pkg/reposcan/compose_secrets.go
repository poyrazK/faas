package reposcan

import (
	"fmt"
	"io/fs"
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
//
// fileSources maps each file: secret's app secret to its file, relative to the
// source root, for `gregale deploy` to read. A file: or external: secret the
// platform cannot hold (over the count, a bad name, a file outside the source,
// a name another secret already maps to) is left out with a warning: these
// keys used to be ignored, so they never fail the scan.
func composeSecretFiles(raw any, definitions map[string]any) ([]api.SecretFile, map[string]string, []string, error) {
	if raw == nil {
		return nil, nil, nil, nil
	}
	entries, ok := raw.([]any)
	if !ok {
		return nil, nil, nil, fmt.Errorf("secrets must be a list")
	}
	var out []api.SecretFile
	var warnings []string
	fileSources := map[string]string{}
	keySource := map[string]string{}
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
				return nil, nil, nil, fmt.Errorf("secret %q: %w", source, err)
			}
			if _, uid := typed["uid"]; uid {
				warnings = append(warnings, fmt.Sprintf("secret %q: uid ignored; the file is owned by the service's user", source))
			}
			if _, gid := typed["gid"]; gid {
				warnings = append(warnings, fmt.Sprintf("secret %q: gid ignored; the file is owned by the service's user", source))
			}
		default:
			return nil, nil, nil, fmt.Errorf("secrets entries must be a secret name or {source, target, mode}")
		}
		if source == "" {
			return nil, nil, nil, fmt.Errorf("secrets entries must name a secret")
		}
		definition, declared := definitions[source]
		if !declared {
			return nil, nil, nil, fmt.Errorf("secret %q is not declared under the top-level secrets", source)
		}
		fields, _ := definition.(map[string]any)
		name := composeSecretAppSecret(source, fields)
		if name == "" {
			warnings = append(warnings, fmt.Sprintf("secret %q ignored: only secrets declared with environment:, file: or external: are written to /run/secrets", source))
			continue
		}
		file, inDir := composeSecretFileName(source, target)
		if !inDir {
			warnings = append(warnings, fmt.Sprintf("secret %q ignored: target %q is not a file in %s, the only directory secrets are written to", source, target, api.SecretFilesDir))
			continue
		}
		if composeSecretNewSource(fields) {
			if warning := composeNewSecretProblem(source, name, file, fields, out, keySource); warning != "" {
				warnings = append(warnings, warning)
				continue
			}
			if rel := composeSecretSourceFile(fields); rel != "" {
				fileSources[name] = rel
			}
			keySource[name] = source
		}
		out = append(out, api.SecretFile{Secret: name, Name: file, Mode: mode})
	}
	if err := api.ValidateSecretFiles(out); err != nil {
		return nil, nil, nil, err
	}
	if len(fileSources) == 0 {
		fileSources = nil
	}
	return out, fileSources, warnings, nil
}

// composeSecretNewSource reports a file: or external: declaration, the
// sources ADR-20261213183620 added; environment: wins when both are set.
func composeSecretNewSource(fields map[string]any) bool {
	if name, _ := fields["environment"].(string); strings.TrimSpace(name) != "" {
		return false
	}
	return true
}

// composeSecretSourceFile is a file: secret's file relative to the source
// root, or "" for an external one.
func composeSecretSourceFile(fields map[string]any) string {
	file, _ := fields["file"].(string)
	return normalizeComposeRelativePath(file)
}

// composeNewSecretProblem says why a file: or external: secret is left out,
// or "" when it can be written.
func composeNewSecretProblem(source, name, file string, fields map[string]any, out []api.SecretFile, keySource map[string]string) string {
	if problem := api.ValidateSecretKey(name); problem != nil {
		if composeExternal(fields) {
			return fmt.Sprintf("secret %q ignored: external name %q is not an app secret name; set name: to letters, digits and '_', starting with a letter", source, name)
		}
		return fmt.Sprintf("secret %q ignored: its app secret %s is not a valid name: %s; use a shorter secret name", source, name, problem.Detail)
	}
	if raw, _ := fields["file"].(string); strings.TrimSpace(raw) != "" {
		rel := composeSecretSourceFile(fields)
		if rel == "" || rel == "." || path.IsAbs(strings.TrimSpace(raw)) || !fs.ValidPath(rel) {
			return fmt.Sprintf("secret %q ignored: file %q is outside the source; keep secret files inside the project", source, raw)
		}
	}
	if other, taken := keySource[name]; taken && other != source {
		return fmt.Sprintf("secret %q ignored: it maps to the app secret %s like secret %q; rename one of them", source, name, other)
	}
	if len(out) >= api.SecretFilesMax {
		return fmt.Sprintf("secret %q ignored: a service writes at most %d secret files", source, api.SecretFilesMax)
	}
	for _, existing := range out {
		if existing.Name == file {
			return fmt.Sprintf("secret %q ignored: secret file %q is already declared", source, file)
		}
	}
	return ""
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
