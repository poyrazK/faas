package reposcan

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// resolveComposeConfigDefinitions interpolates a project's top-level configs
// with env, as Compose does, and rebases each file: from the declaring Compose
// file's directory dir to the repository root. source names the file in
// errors.
func resolveComposeConfigDefinitions(defs map[string]any, env map[string]string, dir, source string) (map[string]any, error) {
	if len(defs) == 0 {
		return nil, nil
	}
	out := make(map[string]any, len(defs))
	for name, raw := range defs {
		fields, ok := raw.(map[string]any)
		if !ok {
			out[name] = raw
			continue
		}
		fields = maps.Clone(fields)
		for _, key := range []string{"content", "file", "environment"} {
			value, ok := fields[key].(string)
			if !ok {
				continue
			}
			resolved, err := interpolateComposeString(value, env, source, "(top level)", "configs."+name+"."+key)
			if err != nil {
				return nil, err
			}
			fields[key] = resolved
		}
		if file, ok := fields["file"].(string); ok && dir != "." && dir != "" {
			if file = strings.TrimSpace(file); file != "" && !path.IsAbs(file) {
				fields["file"] = path.Join(dir, file)
			}
		}
		out[name] = fields
	}
	return out, nil
}

// composeConfigFiles reads a service's configs: a config name, or {source,
// target, mode, uid, gid}. Each source must be a top-level config declared
// with file: (a path in the uploaded source) or content: (inline text); imaged
// writes it into the service's app layer at target, /<source> by default as
// in Compose (ADR-20261206120000). environment: and external: configs name a
// variable or app secret guest-init writes at the target when the app starts
// (ADR-20261213183620). A file the source does not hold and a target the
// platform manages are left out with a warning.
func composeConfigFiles(fsys fs.FS, raw any, definitions map[string]any) ([]api.ConfigFile, []string, error) {
	if raw == nil {
		return nil, nil, nil
	}
	entries, ok := raw.([]any)
	if !ok {
		return nil, nil, fmt.Errorf("configs must be a list")
	}
	var out []api.ConfigFile
	var warnings []string
	for _, entry := range entries {
		var source, target string
		var mode uint32
		owner := false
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
				return nil, nil, fmt.Errorf("config %q: %w", source, err)
			}
			_, uid := typed["uid"]
			_, gid := typed["gid"]
			owner = uid || gid
		default:
			return nil, nil, fmt.Errorf("configs entries must be a config name or {source, target, mode}")
		}
		if source == "" {
			return nil, nil, fmt.Errorf("configs entries must name a config")
		}
		if owner {
			warnings = append(warnings, composeConfigOwnerWarning(source, mode))
		}
		definition, declared := definitions[source]
		if !declared {
			return nil, nil, fmt.Errorf("config %q is not declared under the top-level configs", source)
		}
		if target == "" {
			target = "/" + source
		}
		if problem := api.ConfigFileTargetProblem(target); problem != "" {
			if api.ConfigFileTargetReserved(target) {
				warnings = append(warnings, fmt.Sprintf("config %q ignored: %s", source, problem))
				continue
			}
			return nil, nil, fmt.Errorf("config %q: %s", source, problem)
		}
		fields, _ := definition.(map[string]any)
		if name := composeConfigVariable(source, fields); name != "" {
			if api.ValidateSecretKey(name) != nil {
				warnings = append(warnings, fmt.Sprintf("config %q ignored: %q is not a variable name; use letters, digits and '_', starting with a letter", source, name))
				continue
			}
			out = append(out, api.ConfigFile{Target: target, Mode: mode, Environment: name})
			continue
		}
		content, warning, err := composeConfigContent(fsys, source, fields)
		if err != nil {
			return nil, nil, err
		}
		if warning != "" {
			warnings = append(warnings, warning)
			continue
		}
		out = append(out, api.ConfigFile{Target: target, Mode: mode, Content: content})
	}
	if err := api.ValidateConfigFiles(out); err != nil {
		return nil, nil, err
	}
	return out, warnings, nil
}

// composeConfigOwnerWarning explains that uid and gid are not applied: the
// file is owned by root, so a mode without the world-read bit leaves it
// unreadable to a service that does not run as root.
func composeConfigOwnerWarning(source string, mode uint32) string {
	effective := api.ConfigFile{Mode: mode}.EffectiveMode()
	if effective&0o004 == 0 {
		return fmt.Sprintf("config %q: uid and gid ignored; the file is owned by root with mode %#o, so a service that does not run as root cannot read it", source, effective)
	}
	return fmt.Sprintf("config %q: uid and gid ignored; the file is owned by root and readable by the service", source)
}

// composeConfigVariable names the variable or app secret a config declared
// with environment: or external: reads (ADR-20261213183620): the
// environment name, or an external config's name: or source name.
func composeConfigVariable(source string, fields map[string]any) string {
	if name, _ := fields["environment"].(string); strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	if composeExternal(fields) {
		if name, _ := fields["name"].(string); strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
		return source
	}
	return ""
}

// composeConfigContent returns a top-level config's bytes, or a warning when
// the scan cannot read them from the source.
func composeConfigContent(fsys fs.FS, source string, fields map[string]any) ([]byte, string, error) {
	if content, ok := fields["content"].(string); ok {
		return []byte(content), "", nil
	}
	file, _ := fields["file"].(string)
	if file = strings.TrimSpace(file); file == "" {
		return nil, fmt.Sprintf("config %q ignored: only configs declared with file:, content:, environment: or external: are written", source), nil
	}
	clean := normalizeComposeRelativePath(file)
	if clean == "" || clean == "." || !fs.ValidPath(clean) || strings.HasPrefix(clean, "../") {
		return nil, fmt.Sprintf("config %q ignored: file %q is outside the source", source, file), nil
	}
	body, err := readValidFile(fsys, clean)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
		return nil, fmt.Sprintf("config %q ignored: file %s is not in the source", source, clean), nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("read config %q file %s: %w", source, clean, err)
	}
	return body, "", nil
}
