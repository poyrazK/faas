package reposcan

import (
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// composeBuildContexts reads build.additional_contexts (ADR-20261209090000)
// in the map or list form. A local path is relative to the service's build
// context, buildContext, and must stay inside the source; an image is
// docker-image://<ref>; a URL is an https:// Git repository or tarball. Like
// the other build options, an entry the builder cannot use is left out with a
// warning and never fails the scan.
func composeBuildContexts(fsys fs.FS, raw any, buildContext string) ([]api.DockerfileBuildContext, []string) {
	declared, warnings := composeBuildContextEntries(raw)
	var contexts []api.DockerfileBuildContext
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		c, err := composeBuildContext(fsys, name, declared[name], buildContext)
		if err == nil {
			err = api.ValidateDockerfileBuildContext(c)
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("build.additional_contexts.%s ignored: %v", name, err))
			continue
		}
		if len(contexts) == api.DockerfileBuildContextsMax {
			warnings = append(warnings, fmt.Sprintf("build.additional_contexts.%s ignored: a build takes at most %d contexts", name, api.DockerfileBuildContextsMax))
			continue
		}
		contexts = append(contexts, c)
	}
	return contexts, warnings
}

// composeBuildContextEntries reads the map form (name: source) and the list
// form (- name=source).
func composeBuildContextEntries(raw any) (map[string]string, []string) {
	entries := map[string]string{}
	var warnings []string
	switch v := raw.(type) {
	case nil:
	case map[string]any:
		for name, value := range v {
			source, ok := value.(string)
			if !ok {
				warnings = append(warnings, fmt.Sprintf("build.additional_contexts.%s ignored: the source must be a string", name))
				continue
			}
			entries[name] = strings.TrimSpace(source)
		}
	case []any:
		for _, item := range v {
			entry, _ := item.(string)
			name, source, ok := strings.Cut(entry, "=")
			if !ok || strings.TrimSpace(name) == "" {
				warnings = append(warnings, fmt.Sprintf("build.additional_contexts entry %q ignored: write name=source", fmt.Sprint(item)))
				continue
			}
			entries[strings.TrimSpace(name)] = strings.TrimSpace(source)
		}
	default:
		warnings = append(warnings, "build.additional_contexts ignored: write a mapping of name: source or a list of name=source")
	}
	return entries, warnings
}

func composeBuildContext(fsys fs.FS, name, source, buildContext string) (api.DockerfileBuildContext, error) {
	c := api.DockerfileBuildContext{Name: name}
	switch {
	case source == "":
		return c, fmt.Errorf("the source is empty")
	case strings.HasPrefix(source, "docker-image://"):
		c.Image = strings.TrimPrefix(source, "docker-image://")
		return c, nil
	case strings.HasPrefix(source, "https://"):
		c.URL = source
		return c, nil
	case strings.HasPrefix(source, "service:"):
		return c, fmt.Errorf("another service's image (service:) is not supported yet")
	case strings.Contains(source, "://") || strings.HasPrefix(source, "git@"):
		return c, fmt.Errorf("%q is not supported; use a directory of the source, docker-image://<image> or an https:// URL", source)
	case path.IsAbs(source):
		return c, fmt.Errorf("%q is outside the uploaded source; use a path relative to the build context", source)
	}
	local := path.Join(buildContext, source)
	if local == ".." || strings.HasPrefix(local, "../") {
		return c, fmt.Errorf("%q is outside the uploaded project or repository", source)
	}
	info, err := fs.Stat(fsys, local)
	if err != nil || !info.IsDir() {
		return c, fmt.Errorf("%q is not a directory in the source", source)
	}
	c.Local = local
	return c, nil
}
