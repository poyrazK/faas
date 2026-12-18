package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

// Resolve the workload before inspecting the archive or freezing an inline
// Dockerfile. Keep the original app for settings writes and compensation.
// Reviewed releases already resolved their pinned workload in reviewedEnvironmentApp.
func (s *server) sourceBuildApp(ctx context.Context, app state.App, req *api.CreateDeploymentRequest) (state.App, *api.Problem) {
	if req.ExpectedReview != nil && req.ExpectedReview.EnvironmentID != "" {
		return app, nil
	}
	resolved, err := state.ResolveAppForEnvironment(ctx, s.store, app, req.Scope)
	if err != nil {
		return state.App{}, api.ErrCapacity("could not load environment workload settings")
	}
	return resolved, nil
}

// sourceDockerfileBuild is a gregale.yaml build: section resolved against the
// uploaded source (ADR-20261026152731): the Dockerfile it selects, relative
// to the source root, and the build arguments, target and secrets.
type sourceDockerfileBuild struct {
	path    string
	options *api.DockerfileBuildOptions
}

// An inline Compose build follows the app even on reviewed source deploys
// that do not adopt a new manifest from the repository.
func inlineSourceBuild(app state.App) *api.DockerfileBuildOptions {
	options := app.Manifest.DockerfileBuild
	if options.InlineDockerfile() == "" || app.Manifest.ProjectImage != "" || app.Type == state.AppTypeFunction {
		return nil
	}
	return options
}

// resolveSourceDockerfileBuild returns the Dockerfile build a manifest
// declares, after checking that the selected Dockerfile exists under the
// source root and passes the stateless checks. ok is false without a build:
// section.
func resolveSourceDockerfileBuild(sourcePath, sourceRoot string, app state.App, manifest *gregalemanifest.Manifest) (build sourceDockerfileBuild, ok bool, problem *api.Problem) {
	if manifest == nil || manifest.Build == nil {
		// A Compose build.dockerfile_inline (ADR-20261207190000) is the
		// app's Dockerfile build on every deploy path; freezing it here
		// gives the deployment its docker profile and registry scope. The
		// accept-time check (scanForAppStatefulShapeAtRoot) read its text.
		if inline := inlineSourceBuild(app); inline != nil {
			return sourceDockerfileBuild{options: inline.Clone()}, true, nil
		}
		return sourceDockerfileBuild{}, false, nil
	}
	if app.Type == state.AppTypeFunction {
		return sourceDockerfileBuild{}, false, api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid,
			"Invalid manifest", "build: applies to app deploys; functions build from the platform runtime")
	}
	path := manifest.Build.DockerfilePath()
	if problem := scanForStatefulShapeWithDockerfileAtRoot(sourcePath, true, sourceRoot, path); problem != nil {
		return sourceDockerfileBuild{}, false, problem
	}
	return sourceDockerfileBuild{path: path, options: manifest.Build.Options()}, true, nil
}
