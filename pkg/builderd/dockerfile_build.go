package builderd

import (
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// selectDockerfileBuild picks the Compose build arguments and target for one
// build (ADR-20261019142544): the options captured on the deployment, else the
// app's current ones, the same precedence as the Dockerfile path. A reviewed
// environment source selection replaces the app's build settings and carries
// none. Only Dockerfile builds receive options; ignored reports options that a
// Railpack build drops.
func selectDockerfileBuild(app state.App, dep state.Deployment, reviewedSource bool, fw Framework) (options *api.DockerfileBuildOptions, ignored bool, err error) {
	options = declaredDockerfileBuild(app, dep)
	if reviewedSource || options.IsZero() {
		return nil, false, nil
	}
	if fw != FrameworkDocker {
		return nil, true, nil
	}
	if err := options.Validate(); err != nil {
		return nil, false, err
	}
	return options.Clone(), false, nil
}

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
