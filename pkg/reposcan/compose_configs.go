package reposcan

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// composeConfigFiles reads a service's configs: a config name, or {source,
// target, mode, uid, gid}. Each source must be a top-level config declared
// with file: (a path in the uploaded source) or content: (inline text); imaged
// writes it into the service's app layer at target, /<source> by default as
// in Compose (ADR-20261206120000). environment: and external: configs are not
// in the source, so they are left out with a warning, as is a file the source
// does not hold.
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
			if _, uid := typed["uid"]; uid {
				warnings = append(warnings, fmt.Sprintf("config %q: uid ignored; the file is owned by root and readable by the service", source))
			}
			if _, gid := typed["gid"]; gid {
				warnings = append(warnings, fmt.Sprintf("config %q: gid ignored; the file is owned by root and readable by the service", source))
			}
		default:
			return nil, nil, fmt.Errorf("configs entries must be a config name or {source, target, mode}")
		}
		if source == "" {
			return nil, nil, fmt.Errorf("configs entries must name a config")
		}
		definition, declared := definitions[source]
		if !declared {
			return nil, nil, fmt.Errorf("config %q is not declared under the top-level configs", source)
		}
		if target == "" {
			target = "/" + source
		}
		if problem := api.ConfigFileTargetProblem(target); problem != "" {
			return nil, nil, fmt.Errorf("config %q: %s", source, problem)
		}
		fields, _ := definition.(map[string]any)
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

// composeConfigContent returns a top-level config's bytes, or a warning when
// the scan cannot read them from the source.
func composeConfigContent(fsys fs.FS, source string, fields map[string]any) ([]byte, string, error) {
	if content, ok := fields["content"].(string); ok {
		return []byte(content), "", nil
	}
	file, _ := fields["file"].(string)
	if file = strings.TrimSpace(file); file == "" {
		return nil, fmt.Sprintf("config %q ignored: only configs declared with file: or content: are written; "+
			"environment and external configs are not in the source", source), nil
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
