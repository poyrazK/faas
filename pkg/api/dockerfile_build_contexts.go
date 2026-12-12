package api

import (
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/dockerfilebase"
	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

// Named build contexts of a Dockerfile build (ADR-20261209090000):
// build.additional_contexts.

// DockerfileBuildContext is one named context. Exactly one source is set:
// Local, a directory of the uploaded project or connected repository; Image, a
// registry image (docker-image://); URL, an HTTPS Git repository or tarball;
// or Service, the image another service of the project builds
// (ADR-20261209221722), which builderd stages as an OCI layout.
type DockerfileBuildContext struct {
	Name string `json:"name"`
	// Local is slash-separated and relative to the source root: the project
	// directory a CLI deploy uploads, or the repository root.
	Local   string `json:"local,omitempty"`
	Image   string `json:"image,omitempty"`
	URL     string `json:"url,omitempty"`
	Service string `json:"service,omitempty"`
}

// DockerfileBuildServiceContextsDir is where builderd stages the image
// archive of each service context on the builder drive, as <index>.tar by
// the context's index in DockerfileBuildOptions.Contexts.
const DockerfileBuildServiceContextsDir = "/build/service-contexts"

// DockerfileBuildServiceContextArchive is the staged archive of the service
// context at index i.
func DockerfileBuildServiceContextArchive(i int) string {
	return DockerfileBuildServiceContextsDir + "/" + strconv.Itoa(i) + ".tar"
}

// dockerfileBuildServiceName is a Compose service name.
var dockerfileBuildServiceName = lazyregexp.New(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)

// DockerfileBuildContextsDir is the directory of a staged build archive that
// holds its local contexts, one subdirectory per context, named by the
// context's index in DockerfileBuildOptions.Contexts. The builder guest moves
// it out of the build context before the build.
const DockerfileBuildContextsDir = ".gregale-build-contexts"

// dockerfileBuildContextName is a name FROM or COPY --from can use: an image
// name, optionally with a tag. It travels in a buildctl --opt key, so '=' and
// ',' are out.
var dockerfileBuildContextName = lazyregexp.New(`^[a-z0-9][a-z0-9._/:@-]*$`)

// ValidateDockerfileBuildContext checks one named context.
func ValidateDockerfileBuildContext(c DockerfileBuildContext) error {
	if len(c.Name) > DockerfileBuildRefMaxBytes || !dockerfileBuildContextName.MatchString(c.Name) {
		return fmt.Errorf("build.additional_contexts name %q must be a lowercase image name", c.Name)
	}
	sources := 0
	for _, source := range []string{c.Local, c.Image, c.URL, c.Service} {
		if source != "" {
			sources++
		}
	}
	if sources != 1 {
		return fmt.Errorf("build.additional_contexts.%s must have exactly one source", c.Name)
	}
	switch {
	case c.Local != "":
		return validateDockerfileBuildContextLocal(c)
	case c.Image != "":
		if len(c.Image) > DockerfileBuildRefMaxBytes || !dockerfileBuildRef.MatchString(c.Image) {
			return fmt.Errorf("build.additional_contexts.%s: %q is not an image reference", c.Name, c.Image)
		}
		if _, err := dockerfilebase.Canonical(c.Image); err != nil {
			return fmt.Errorf("build.additional_contexts.%s: %q is not an image reference: %w", c.Name, c.Image, err)
		}
		return nil
	case c.Service != "":
		if !dockerfileBuildServiceName.MatchString(c.Service) {
			return fmt.Errorf("build.additional_contexts.%s: %q is not a service name", c.Name, c.Service)
		}
		return nil
	default:
		return validateDockerfileBuildContextURL(c)
	}
}

func validateDockerfileBuildContextLocal(c DockerfileBuildContext) error {
	local := c.Local
	if strings.ContainsRune(local, '\x00') || strings.Contains(local, `\`) || path.IsAbs(local) || path.Clean(local) != local ||
		local == ".." || strings.HasPrefix(local, "../") {
		return fmt.Errorf("build.additional_contexts.%s: %q is not a directory inside the source", c.Name, local)
	}
	if local == DockerfileBuildContextsDir || strings.HasPrefix(local, DockerfileBuildContextsDir+"/") {
		return fmt.Errorf("build.additional_contexts.%s: %s is reserved", c.Name, DockerfileBuildContextsDir)
	}
	return nil
}

func validateDockerfileBuildContextURL(c DockerfileBuildContext) error {
	if len(c.URL) > DockerfileBuildContextURLMaxBytes || strings.IndexFunc(c.URL, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0 {
		return fmt.Errorf("build.additional_contexts.%s: the URL must be at most %d bytes without spaces", c.Name, DockerfileBuildContextURLMaxBytes)
	}
	u, err := url.Parse(c.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("build.additional_contexts.%s: %q is not an https:// URL", c.Name, c.URL)
	}
	if u.User != nil {
		return fmt.Errorf("build.additional_contexts.%s: the URL must not carry credentials", c.Name)
	}
	return nil
}

func validateDockerfileBuildContexts(contexts []DockerfileBuildContext) error {
	if len(contexts) > DockerfileBuildContextsMax {
		return fmt.Errorf("build.additional_contexts has %d contexts; the limit is %d", len(contexts), DockerfileBuildContextsMax)
	}
	for i, c := range contexts {
		if err := ValidateDockerfileBuildContext(c); err != nil {
			return err
		}
		if i > 0 && contexts[i-1].Name >= c.Name {
			return fmt.Errorf("build.additional_contexts must be sorted by name, each once (%q)", c.Name)
		}
	}
	return nil
}

// DockerfileBuildContextLocalName is the buildctl --local name of the local
// context at index i of DockerfileBuildOptions.Contexts.
func DockerfileBuildContextLocalName(i int) string {
	return "gregale-context-" + strconv.Itoa(i)
}

// LocalContextDirs returns each context's source directory by index, "" for a
// context that is not local, or nil when no context is local: what a stager
// copies under DockerfileBuildContextsDir.
func (o *DockerfileBuildOptions) LocalContextDirs() []string {
	if o == nil || !slices.ContainsFunc(o.Contexts, func(c DockerfileBuildContext) bool { return c.Local != "" }) {
		return nil
	}
	dirs := make([]string, len(o.Contexts))
	for i, c := range o.Contexts {
		dirs[i] = c.Local
	}
	return dirs
}

// ContextBuildKitArgs returns the buildctl flags for the named contexts.
// localDir maps the local context at index i to its directory in the builder;
// serviceLayout maps a service context to the OCI layout directory it was
// unpacked to and the digest of its image manifest.
func (o *DockerfileBuildOptions) ContextBuildKitArgs(localDir func(i int, c DockerfileBuildContext) string, serviceLayout func(i int, c DockerfileBuildContext) (dir, digest string)) []string {
	if o == nil {
		return nil
	}
	var argv []string
	for i, c := range o.Contexts {
		switch {
		case c.Local != "":
			name := DockerfileBuildContextLocalName(i)
			argv = append(argv, "--local", name+"="+localDir(i, c), "--opt", "context:"+c.Name+"=local:"+name)
		case c.Image != "":
			argv = append(argv, "--opt", "context:"+c.Name+"=docker-image://"+c.Image)
		case c.URL != "":
			argv = append(argv, "--opt", "context:"+c.Name+"="+c.URL)
		case c.Service != "":
			name := DockerfileBuildContextLocalName(i)
			dir, digest := serviceLayout(i, c)
			argv = append(argv, "--oci-layout", name+"="+dir, "--opt", "context:"+c.Name+"=oci-layout://"+name+"@"+digest)
		}
	}
	return argv
}

// RegistryRepositories returns the canonical repositories the build pulls
// besides its FROM images, build.cache_from and image contexts, for the build
// registry scope.
func (o *DockerfileBuildOptions) RegistryRepositories() []string {
	if o == nil {
		return nil
	}
	refs := slices.Clone(o.CacheFrom)
	for _, c := range o.Contexts {
		if c.Image != "" {
			refs = append(refs, c.Image)
		}
	}
	var repos []string
	for _, ref := range refs {
		if repo, err := dockerfilebase.Canonical(ref); err == nil && !slices.Contains(repos, repo) {
			repos = append(repos, repo)
		}
	}
	return repos
}
