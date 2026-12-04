package reconcile

import (
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// ProjectSafeReleaseApps selects the ordinary source path or an all-image
// HTTP release. Validation never modifies the serving application settings.
func ProjectSafeReleaseApps(existing []state.App, scan reposcan.Result, migrate, workers bool) ([]state.App, error) {
	if !ProjectReleaseHasImages(scan) {
		return ProjectSafeSourceApps(existing, scan, migrate, workers)
	}
	if migrate || workers || len(scan.Managed) != 0 {
		return nil, fmt.Errorf("atomic image releases require existing HTTP image workloads without migrations, workers or managed resource changes")
	}
	byKey := make(map[string]state.App, len(existing))
	for _, app := range existing {
		if app.PreviewOfSlug == "" {
			byKey[app.RootDir+"\x00"+app.WorkloadName] = app
		}
	}
	if len(byKey) == 0 || len(byKey) != len(scan.Workloads) {
		return nil, fmt.Errorf("atomic image releases require unchanged project membership")
	}
	names := workloadNameSet(scan.Workloads)
	apps := make([]state.App, 0, len(byKey))
	for _, workload := range scan.Workloads {
		key := workload.RootDir + "\x00" + workload.Name
		app, ok := byKey[key]
		if !ok {
			return nil, fmt.Errorf("atomic image release workload %q is not an existing project member", workload.Name)
		}
		_, err := pinnedProjectReleaseImage(app, workload, names)
		if err != nil {
			return nil, err
		}
		apps = append(apps, app)
		delete(byKey, key)
	}
	return apps, nil
}

// ProjectReleaseHasImages identifies releases that need pinned-image admission.
func ProjectReleaseHasImages(scan reposcan.Result) bool {
	return slices.ContainsFunc(scan.Workloads, func(w reposcan.Workload) bool { return w.Image != "" })
}

// PinnedProjectReleaseImage revalidates an atomic image candidate against the
// fresh application settings returned by the deployment admission checks.
func PinnedProjectReleaseImage(app state.App, w reposcan.Workload, workloads []reposcan.Workload) (string, error) {
	return pinnedProjectReleaseImage(app, w, workloadNameSet(workloads))
}

func pinnedProjectReleaseImage(app state.App, w reposcan.Workload, names map[string]struct{}) (string, error) {
	if app.WorkloadClass != state.WorkloadClassHTTP || (app.Manifest.ExecutionMode != "" && app.Manifest.ExecutionMode != api.ExecutionModeRequest) || len(w.ReleaseCommand) != 0 ||
		w.ReleaseCommandShell || !api.ValidDeploymentImage(w.Image) {
		return "", fmt.Errorf("atomic image release workload %q needs an existing HTTP image, an immutable digest and no release command", w.Name)
	}
	declared, err := oci.ParseReference(app.Manifest.ProjectImage)
	requested, parseErr := oci.ParseReference(w.Image)
	if err != nil || parseErr != nil || requested.Registry != declared.Registry || requested.Repository != declared.Repository {
		return "", fmt.Errorf("atomic image release workload %q must use its configured image repository", w.Name)
	}
	imageManifest := state.AppManifest{}
	applyProjectImage(&imageManifest, w)
	if !slices.Equal(imageManifest.ProjectImageCommand, app.Manifest.ProjectImageCommand) {
		return "", fmt.Errorf("atomic image release workload %q cannot change its image command", w.Name)
	}
	for _, field := range diffFieldsChanged(app, w, resolveStartCommand(w), names) {
		if field != "image" && field != "source" {
			return "", fmt.Errorf("atomic image release workload %q cannot change %s", w.Name, field)
		}
	}
	return requested.String(), nil
}
