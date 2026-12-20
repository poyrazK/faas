package reposcan

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
)

// composeBuildContexts reads build.additional_contexts (ADR-20261209090000)
// in the map or list form. A local path is relative to the service's build
// context, buildContext, and must stay inside the source; an image is
// docker-image://<ref>; a URL is an https:// Git repository or tarball. Like
// the other build options, an entry the builder cannot use is left out with a
// warning and never fails the scan. service:<name> reads the image another
// Compose service runs (ADR-20261209221722): a name that is not a service
// of the project, or the service itself, fails the scan, since the build
// would otherwise read something else under that name.
func composeBuildContexts(fsys fs.FS, raw any, buildContext string, serviceImage composeServiceImage) ([]api.DockerfileBuildContext, []string, error) {
	declared, warnings := composeBuildContextEntries(raw)
	var contexts []api.DockerfileBuildContext
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		c, err := composeBuildContext(fsys, name, declared[name], buildContext, serviceImage)
		var refused *composeServiceContextError
		if errors.As(err, &refused) {
			return nil, nil, fmt.Errorf("build.additional_contexts.%s: %w", name, refused)
		}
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
	return contexts, warnings, nil
}

// composeServiceImage resolves service:<name> to the image that service runs,
// or to the service itself when it is built from source: its build then
// precedes this one and hands over its image. It returns a
// *composeServiceContextError for a reference the scan refuses.
type composeServiceImage func(name string) (image, service string, err error)

// composeServiceContextError is a service:<name> the scan refuses.
type composeServiceContextError struct{ reason string }

func (e *composeServiceContextError) Error() string { return e.reason }

// composeServiceImageOf reads the image the Compose service name runs, as the
// scan reads it: interpolated with the service's own values. ok is false for
// a name the project does not declare or leaves out by its profiles.
func composeServiceImageOf(services map[string]composeCandidate, name string, active composeProfiles, env map[string]string, src string) (image string, builds, ok bool, err error) {
	s, declared := services[name]
	if !declared || !active.enables(s.Profiles) {
		return "", false, false, nil
	}
	if err := interpolateComposeCandidate(&s, env, src, name); err != nil {
		return "", false, true, err
	}
	if s.Build != nil {
		return "", true, true, nil
	}
	if s.Image == "" {
		return "", false, true, nil
	}
	ref, err := oci.ParseReference(s.Image)
	if err != nil || strings.HasSuffix(s.Image, ":") {
		return "", false, true, fmt.Errorf("the service's image reference is invalid")
	}
	return ref.String(), false, true, nil
}

// composeServiceImageResolver resolves service:<name> for the service self
// against the project's services. lookup returns the named service's
// interpolated image and whether it builds, or ok=false when the project has
// no such active service.
func composeServiceImageResolver(self string, lookup func(name string) (image string, builds, ok bool, err error)) composeServiceImage {
	return func(name string) (string, string, error) {
		if name == "" {
			return "", "", &composeServiceContextError{"service: names no service"}
		}
		if name == self {
			return "", "", &composeServiceContextError{fmt.Sprintf("service:%s is this service; a build cannot read its own image", name)}
		}
		image, builds, ok, err := lookup(name)
		switch {
		case err != nil:
			return "", "", &composeServiceContextError{fmt.Sprintf("service:%s: %v", name, err)}
		case !ok:
			return "", "", &composeServiceContextError{fmt.Sprintf("service:%s names no active service of this project", name)}
		case builds:
			return "", name, nil
		case image == "":
			return "", "", &composeServiceContextError{fmt.Sprintf("service:%s has no image", name)}
		}
		return image, "", nil
	}
}

// markComposeImageExports sets ExportImage on each built service another
// service's build reads as service:<name>, so its build keeps the image for
// them (ADR-20261209221722).
func markComposeImageExports(seeds []workloadSeed) error {
	referenced, dependedOn := map[string]bool{}, map[string]bool{}
	for _, s := range seeds {
		for _, name := range s.dockerfileBuild.ServiceContexts() {
			referenced[name] = true
		}
		for _, name := range s.dependsOn {
			dependedOn[name] = true
		}
	}
	for i := range seeds {
		if !referenced[seeds[i].name] {
			continue
		}
		delete(referenced, seeds[i].name)
		if seeds[i].image != "" {
			return fmt.Errorf("%s: a build reads its image as service:%s, but it does not build one", seeds[i].name, seeds[i].name)
		}
		options := seeds[i].dockerfileBuild.Clone()
		if options == nil {
			options = &api.DockerfileBuildOptions{}
		}
		options.ExportImage = true
		options.BuildOnly = composeBaseOnly(seeds[i], dependedOn)
		seeds[i].dockerfileBuild = options
	}
	if missing := slices.Sorted(maps.Keys(referenced)); len(missing) > 0 {
		return fmt.Errorf("service:%s names a service this project does not build", missing[0])
	}
	return nil
}

// composeBaseOnly reports a service other builds read whose image never
// serves: scaled to zero, or with no ports, no expose, no command or entrypoint, no
// healthcheck, no schedule, and nothing that depends on it. Compose would
// start it and let it exit; Gregale builds it and runs nothing
// (ADR-20261209221722 amendment 2).
func composeBaseOnly(s workloadSeed, dependedOn map[string]bool) bool {
	if s.scaledToZero {
		return true
	}
	return len(s.ports) == 0 && s.internalPorts == nil && len(s.command) == 0 && (s.imageProcess == nil || s.imageProcess.Entrypoint == nil) && s.healthcheck == nil &&
		s.readinessCheck == nil && s.schedule == "" && len(s.schedules) == 0 && !dependedOn[s.name]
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

func composeBuildContext(fsys fs.FS, name, source, buildContext string, serviceImage composeServiceImage) (api.DockerfileBuildContext, error) {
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
		if serviceImage == nil {
			return c, errors.New("service: contexts are read only from a Compose project")
		}
		image, service, err := serviceImage(strings.TrimSpace(strings.TrimPrefix(source, "service:")))
		if err != nil {
			return c, err
		}
		c.Image, c.Service = image, service
		return c, nil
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
