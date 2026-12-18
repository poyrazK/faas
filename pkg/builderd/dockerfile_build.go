package builderd

import (
	"errors"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// WithComposeBuildOptions sends the Compose build-time options (build.cache_from,
// network, extra_hosts, shm_size, ulimits, labels; ADR-20261208130000) and
// build.additional_contexts (ADR-20261209090000) to the builder guest. Turn it
// on once the runtime release that applies them has reached the builder image:
// an older guest drops them and its acknowledgement fails the build.
func (b *Builderd) WithComposeBuildOptions(enabled bool) *Builderd {
	b.composeBuildOptions = enabled
	return b
}

// selectDockerfileBuild picks the Compose build arguments and target for one
// build (ADR-20261019142544): the options captured on the deployment, else the
// app's current ones, the same precedence as the Dockerfile path. A reviewed
// environment source selection replaces the app's build settings and carries
// none. Only Dockerfile builds receive options; ignored reports options that a
// Railpack build drops. Without buildTimeOptions (FAAS_BUILDER_COMPOSE_BUILD_OPTIONS,
// ADR-20261208130000) the build-time options are left out, as a builder guest
// from before them would, and deferred reports that. Named contexts cannot be
// left out that way, since FROM and COPY --from would then read the name from
// a registry, so a build that declares them fails with
// errBuildContextsUnavailable instead.
func selectDockerfileBuild(app state.App, dep state.Deployment, reviewedSource bool, fw Framework, buildTimeOptions bool) (options *api.DockerfileBuildOptions, ignored, deferred bool, err error) {
	options = declaredDockerfileBuild(app, dep)
	if reviewedSource || options.IsZero() {
		return nil, false, false, nil
	}
	if fw != FrameworkDocker {
		return nil, true, false, nil
	}
	if !buildTimeOptions && len(options.Contexts) > 0 {
		return nil, false, false, errBuildContextsUnavailable
	}
	if !buildTimeOptions && options.HasBuildTimeOptions() {
		options, deferred = options.WithoutBuildTimeOptions(), true
		if options == nil {
			return nil, false, true, nil
		}
	}
	if err := options.Validate(); err != nil {
		return nil, false, false, err
	}
	return options.Clone(), false, deferred, nil
}

// errBuildContextsUnavailable fails a build with build.additional_contexts
// while the builder does not apply them yet.
var errBuildContextsUnavailable = errors.New("build.additional_contexts are not available on this platform's builders yet; remove them from the service's build or deploy again later")

// declaredDockerfileBuild returns the build options the deployment froze, else
// the app's. A deployment that froze a profile without an inline Dockerfile
// keeps its framework and Dockerfile: the app's current inline Dockerfile
// (ADR-20261207190000) is left out, so a rebuild or rollback never switches
// engine or Dockerfile under it.
func declaredDockerfileBuild(app state.App, dep state.Deployment) *api.DockerfileBuildOptions {
	profile, persisted := persistedProfile(dep)
	if persisted && profile.DockerfileBuild != nil {
		return profile.DockerfileBuild
	}
	options := app.Manifest.DockerfileBuild
	if persisted && options.InlineDockerfile() != "" {
		options = options.Clone()
		options.Inline = ""
	}
	return options
}

// hasInlineDockerfile reports a Compose build.dockerfile_inline
// (ADR-20261207190000): the build uses Docker whatever the source holds.
func hasInlineDockerfile(app state.App, dep state.Deployment) bool {
	return declaredDockerfileBuild(app, dep).InlineDockerfile() != ""
}

// shadowedBuildArgs names the build arguments a reviewed public build URL of
// the same name replaces (ADR-1665); guest-init passes the URL instead.
func shadowedBuildArgs(options *api.DockerfileBuildOptions, publicURLs map[string]string) []string {
	var names []string
	for _, name := range options.ArgNames() {
		if _, ok := publicURLs[name]; ok {
			names = append(names, name)
		}
	}
	return slices.Clip(names)
}
