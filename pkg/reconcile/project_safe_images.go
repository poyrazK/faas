package reconcile

import (
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// ProjectReleaseSources says where an atomic release's image workloads get
// their artifact (ADR-20261019120004 amendment 1). Keys are workload names,
// lowercased.
type ProjectReleaseSources struct {
	// LocalImages names the workloads `deploy --local-images` uploads.
	LocalImages map[string]bool
	// ImagePins maps a workload whose image is a tag to the digest the CLI
	// resolved it to when it planned the release.
	ImagePins map[string]api.ProjectImagePin
	// DatastoresVerified says the caller checked the project's Compose
	// datastores against the current release: each one it provides is
	// already bound, none was added or removed (amendment 2). Without it a
	// release that declares datastores is refused.
	DatastoresVerified bool
}

// errUnverifiedDatastores refuses an atomic release whose datastores no
// caller checked.
var errUnverifiedDatastores = fmt.Errorf("atomic releases of a project with datastores need every datastore already provided and unchanged")

// NewProjectReleaseSources builds the lookup from request fields.
func NewProjectReleaseSources(localImages []string, pins map[string]api.ProjectImagePin) ProjectReleaseSources {
	out := ProjectReleaseSources{}
	if len(localImages) > 0 {
		out.LocalImages = make(map[string]bool, len(localImages))
		for _, name := range localImages {
			out.LocalImages[strings.ToLower(name)] = true
		}
	}
	if len(pins) > 0 {
		out.ImagePins = make(map[string]api.ProjectImagePin, len(pins))
		for name, pin := range pins {
			out.ImagePins[strings.ToLower(name)] = pin
		}
	}
	return out
}

func (s ProjectReleaseSources) local(w reposcan.Workload) bool {
	return s.LocalImages[strings.ToLower(w.Name)]
}

// ProjectSafeReleaseApps selects the apps of an atomic project release. A
// release without image workloads takes the source path unchanged; otherwise
// each workload is checked by where its artifact comes from — source, a
// registry image or a local upload — and every candidate shares one cutover.
// Validation never modifies the serving application settings.
func ProjectSafeReleaseApps(existing []state.App, scan reposcan.Result, migrate, workers bool, sources ProjectReleaseSources) ([]state.App, error) {
	if len(scan.Managed) > 0 {
		// Datastores are not release members: a verified release leaves
		// them exactly as they are (ADR-20261019120004 amendment 2).
		if !sources.DatastoresVerified {
			return nil, errUnverifiedDatastores
		}
		scan.Managed = nil
	}
	if !ProjectReleaseHasImages(scan) {
		return ProjectSafeSourceApps(existing, scan, migrate, workers)
	}
	// Pins, uploads and the apply's per-workload lookups go by name, so each
	// workload of an image release needs its own.
	seen := make(map[string]bool, len(scan.Workloads))
	for _, w := range scan.Workloads {
		name := strings.ToLower(w.Name)
		if seen[name] {
			return nil, fmt.Errorf("atomic image releases need unique service names; %q appears twice", w.Name)
		}
		seen[name] = true
	}
	for name, pin := range sources.ImagePins {
		if !slices.ContainsFunc(scan.Workloads, func(w reposcan.Workload) bool { return strings.EqualFold(w.Name, name) && w.Image != "" }) {
			return nil, fmt.Errorf("image pin %q names no image workload of this release", name)
		}
		if sources.LocalImages[strings.ToLower(name)] {
			return nil, fmt.Errorf("image pin %q names a service whose image is uploaded from this machine", name)
		}
		if !api.ValidDeploymentImage(pin.Digest) {
			return nil, fmt.Errorf("image pin for %q must be an immutable digest reference", name)
		}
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
			return nil, fmt.Errorf("atomic release workload %q is not an existing project member", workload.Name)
		}
		var err error
		if workload.Image == "" {
			err = safeSourceWorkload(app, workload, names, migrate, workers)
		} else {
			_, err = projectReleaseImage(app, workload, names, sources, migrate, workers)
		}
		if err != nil {
			return nil, err
		}
		apps = append(apps, app)
		delete(byKey, key)
	}
	return apps, nil
}

// ProjectReleaseHasImages identifies releases that need image admission.
func ProjectReleaseHasImages(scan reposcan.Result) bool {
	return slices.ContainsFunc(scan.Workloads, func(w reposcan.Workload) bool { return w.Image != "" })
}

// PinnedProjectReleaseImage revalidates a registry image candidate against the
// fresh application settings returned by the deployment admission checks and
// returns the digest reference to deploy. A local image workload returns ""
// and deploys its upload.
func PinnedProjectReleaseImage(app state.App, w reposcan.Workload, workloads []reposcan.Workload, sources ProjectReleaseSources, migrate, workers bool) (string, error) {
	return projectReleaseImage(app, w, workloadNameSet(workloads), sources, migrate, workers)
}

func projectReleaseImage(app state.App, w reposcan.Workload, names map[string]struct{}, sources ProjectReleaseSources, migrate, workers bool) (string, error) {
	worker := workers && app.Manifest.ExecutionMode == api.ExecutionModeWorker
	if !worker && (app.WorkloadClass != state.WorkloadClassHTTP || (app.Manifest.ExecutionMode != "" && app.Manifest.ExecutionMode != api.ExecutionModeRequest)) {
		return "", fmt.Errorf("atomic release image workload %q must be an existing HTTP service, or a worker with --workers", w.Name)
	}
	if (len(w.ReleaseCommand) != 0 || w.ReleaseCommandShell) && !migrate {
		return "", fmt.Errorf("atomic release image workload %q has a release command; release it with --migrate", w.Name)
	}
	local := sources.local(w)
	if local && app.Manifest.ProjectImage == "" {
		return "", fmt.Errorf("atomic release workload %q switches from source to an image", w.Name)
	}
	var candidate string
	if !local {
		var err error
		if candidate, err = pinnedRegistryImage(app, w, sources); err != nil {
			return "", err
		}
	}
	imageManifest := state.AppManifest{}
	applyProjectImage(&imageManifest, w)
	if !slices.Equal(imageManifest.ProjectImageCommand, app.Manifest.ProjectImageCommand) {
		return "", fmt.Errorf("atomic release image workload %q cannot change its image command", w.Name)
	}
	for _, field := range diffFieldsChanged(app, w, startCommandFor(app, w), names) {
		if field != "image" && field != "source" {
			return "", fmt.Errorf("atomic release image workload %q cannot change %s", w.Name, field)
		}
	}
	return candidate, nil
}

// pinnedRegistryImage is the digest a registry image workload deploys: its
// own digest reference, or the pin the CLI resolved its tag to. Either must
// stay in the app's configured registry and repository.
func pinnedRegistryImage(app state.App, w reposcan.Workload, sources ProjectReleaseSources) (string, error) {
	pin, pinned := sources.ImagePins[strings.ToLower(w.Name)]
	// A pin applies only to the image it was resolved from: the CLI scans
	// its local copy, the server the uploaded one, and the two can differ
	// (an excluded .env changing ${TAG}, another file selection).
	if pinned && pin.Image != w.Image {
		return "", fmt.Errorf("atomic release image workload %q: the CLI pinned %s, but the uploaded Compose file names %s; deploy the same files you planned", w.Name, pin.Image, w.Image)
	}
	candidate := w.Image
	if api.ValidDeploymentImage(w.Image) {
		if pinned && pin.Digest != w.Image {
			return "", fmt.Errorf("atomic release image workload %q is already a digest; its pin must match it", w.Name)
		}
	} else {
		if !pinned {
			return "", fmt.Errorf("atomic release image workload %q uses a tag; update the CLI so it pins the tag to a digest, or reference the image by digest", w.Name)
		}
		tag, tagErr := oci.ParseReference(w.Image)
		pinRef, pinErr := oci.ParseReference(pin.Digest)
		if tagErr != nil || pinErr != nil || tag.Registry != pinRef.Registry || tag.Repository != pinRef.Repository {
			return "", fmt.Errorf("atomic release image workload %q: the pin is not an image of %s", w.Name, w.Image)
		}
		candidate = pin.Digest
	}
	declared, err := oci.ParseReference(app.Manifest.ProjectImage)
	requested, parseErr := oci.ParseReference(candidate)
	if err != nil || parseErr != nil || requested.Registry != declared.Registry || requested.Repository != declared.Repository {
		return "", fmt.Errorf("atomic release image workload %q must use its configured image repository", w.Name)
	}
	return requested.String(), nil
}
