package main

// `gregale deploy --local-images` deploys a Compose project from images on
// this machine (ADR-20261130140000). Services with `build:` are built by
// local Docker, and `image:` tags that exist only locally are used as they
// are. Each image is saved, converted like `--local-image`, and staged for
// the project before the apply, which deploys them together with the rest of
// the project.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
)

// composeLocalImage is one Compose service deployed from a local image.
type composeLocalImage struct {
	service string
	image   string // local image name to save
	build   bool   // built by `docker compose build`
}

// localImagesConflicts are deploy flags --local-images cannot be combined
// with: other image or source selections, and the single-app previews.
// Atomic project releases and the project --dry-run/--diff preview work
// with it (ADR-20261130140000 amendment 1).
var localImagesConflicts = []string{
	"local-image", "image-archive", "image", "tarball", "repo", "repository", "template", "github",
	"plan", "server-diff", "resume-upload-id",
}

func localImagesFlagProblem(explicit map[string]bool) error {
	var conflicts []string
	for _, f := range localImagesConflicts {
		if explicit[f] {
			conflicts = append(conflicts, "--"+f)
		}
	}
	if len(conflicts) == 0 {
		return nil
	}
	sort.Strings(conflicts)
	return fmt.Errorf("--local-images cannot be combined with %s", strings.Join(conflicts, ", "))
}

// dockerClient is the Docker CLI to run; GREGALE_DOCKER selects a compatible
// client such as podman.
func dockerClient() (string, error) {
	bin := strings.TrimSpace(os.Getenv("GREGALE_DOCKER"))
	if bin == "" {
		bin = "docker"
	}
	if _, err := exec.LookPath(bin); err != nil {
		return "", fmt.Errorf("%s was not found; --local-images builds and saves images with local Docker", bin)
	}
	return bin, nil
}

// runDocker runs the Docker CLI in dir and returns its stdout.
func runDocker(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return runDockerEnv(ctx, dir, nil, args...)
}

// composeBuildEnv builds for linux/amd64, the only platform Gregale runs:
// on an Apple Silicon Mac Docker otherwise builds arm64 images the upload
// refuses. A service's own `platform:` and a DOCKER_DEFAULT_PLATFORM the
// user set still win.
func composeBuildEnv() []string {
	if os.Getenv("DOCKER_DEFAULT_PLATFORM") != "" {
		return nil
	}
	return []string{"DOCKER_DEFAULT_PLATFORM=linux/amd64"}
}

// runDockerEnv is runDocker with extra environment variables.
func runDockerEnv(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	bin, err := dockerClient()
	if err != nil {
		return nil, err
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // argv only, no shell; the binary is the customer's Docker client.
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return nil, fmt.Errorf("%s %s: %s", bin, strings.Join(args, " "), detail)
	}
	return stdout.Bytes(), nil
}

// composeConfig is the part of `docker compose config --format json` the
// planner reads.
type composeConfig struct {
	Name     string `json:"name"`
	Services map[string]struct {
		Image string          `json:"image"`
		Build json.RawMessage `json:"build"`
	} `json:"services"`
}

// composeServiceSelected applies --only and --exclude to a service name.
func composeServiceSelected(name string, only, exclude []string) bool {
	match := func(list []string) bool {
		for _, item := range list {
			if strings.EqualFold(strings.TrimSpace(item), name) {
				return true
			}
		}
		return false
	}
	if len(only) > 0 && !match(only) {
		return false
	}
	return !match(exclude)
}

// localImageInspector reports whether image exists locally and was never
// pulled from or pushed to a registry. Tests replace it.
var localImageInspector = func(ctx context.Context, dir, image string) bool {
	out, err := runDocker(ctx, dir, "image", "inspect", "--format", "{{json .RepoDigests}}", image)
	if err != nil {
		return false // not present locally: imaged pulls it as before
	}
	var digests []string
	if json.Unmarshal(bytes.TrimSpace(out), &digests) != nil {
		return false
	}
	return localOnlyRepoDigests(digests)
}

// localOnlyRepoDigests reports whether an image's repo digests show it was
// never pulled from or pushed to a registry: Docker lists none, and Podman
// lists only localhost/ ones for images it built.
func localOnlyRepoDigests(digests []string) bool {
	for _, d := range digests {
		if !strings.HasPrefix(d, "localhost/") {
			return false
		}
	}
	return true
}

// planComposeLocalImages lists the services --local-images supplies: every
// selected service with build:, and every selected image: service whose tag
// exists only locally. Datastores stay managed.
func planComposeLocalImages(ctx context.Context, dir string, cfg composeConfig, only, exclude []string) []composeLocalImage {
	names := make([]string, 0, len(cfg.Services))
	for name := range cfg.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []composeLocalImage
	for _, name := range names {
		if !composeServiceSelected(name, only, exclude) {
			continue
		}
		svc := cfg.Services[name]
		built := len(svc.Build) > 0 && string(svc.Build) != "null"
		switch {
		case built:
			image := svc.Image
			if image == "" {
				// Compose names a built image <project>-<service>.
				image = cfg.Name + "-" + name
			}
			out = append(out, composeLocalImage{service: name, image: image, build: true})
		case svc.Image != "" && !reposcan.IsDatastoreImage(svc.Image) && localImageInspector(ctx, dir, svc.Image):
			out = append(out, composeLocalImage{service: name, image: svc.Image})
		}
	}
	return out
}

// prepareComposeLocalImages reads the Compose file in dir, builds the
// services that build, and returns the services to supply from local Docker.
func prepareComposeLocalImages(ctx context.Context, dir string, only, exclude []string) ([]composeLocalImage, error) {
	return composeLocalImagesIn(ctx, dir, only, exclude, true)
}

// previewComposeLocalImages lists the services --local-images would supply
// for a --dry-run or --diff preview, without building or uploading anything.
func previewComposeLocalImages(ctx context.Context, dir string, only, exclude []string) ([]composeLocalImage, error) {
	return composeLocalImagesIn(ctx, dir, only, exclude, false)
}

func composeLocalImagesIn(ctx context.Context, dir string, only, exclude []string, build bool) ([]composeLocalImage, error) {
	file := composeFileIn(dir)
	if file == "" {
		return nil, fmt.Errorf("--local-images needs a Compose file (%s) in %s", strings.Join(composeFileNames, ", "), dir)
	}
	raw, err := runDocker(ctx, dir, "compose", "-f", file, "config", "--format", "json")
	if err != nil {
		return nil, err
	}
	var cfg composeConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("read docker compose config: %w", err)
	}
	images := planComposeLocalImages(ctx, dir, cfg, only, exclude)
	if len(images) == 0 {
		return nil, errors.New("--local-images found no service to supply: no selected service has build:, and no image: tag exists only on this machine")
	}
	if !build {
		return images, nil
	}
	var builds []string
	for _, img := range images {
		if img.build {
			builds = append(builds, img.service)
		}
	}
	if len(builds) > 0 {
		if !jsonOutput {
			PrintProgress(osStderr, "building %s with docker compose", strings.Join(builds, ", "))
		}
		if _, err := runDockerEnv(ctx, dir, composeBuildEnv(), append([]string{"compose", "-f", file, "build"}, builds...)...); err != nil {
			return nil, err
		}
	}
	return images, nil
}

// localImagesScanContext names the local-image services on the scan, with
// no uploads yet: nothing is uploaded until the plan shows the server
// supports them. The images also ride on ctx for the preview's plan check.
func localImagesScanContext(ctx context.Context, images []composeLocalImage) context.Context {
	names := make(map[string]string, len(images))
	for _, img := range images {
		names[img.service] = ""
	}
	ctx = context.WithValue(ctx, localImagesContextKey{}, images)
	return api.ContextWithProjectLocalImages(ctx, names)
}

type localImagesContextKey struct{}

// previewLocalImages are the services a --local-images scan named.
func previewLocalImages(ctx context.Context) []composeLocalImage {
	images, _ := ctx.Value(localImagesContextKey{}).([]composeLocalImage)
	return images
}

// localImagesPlanProblem refuses a plan that does not mark every
// local-image service, which an apid without --local-images returns.
func localImagesPlanProblem(plan api.PlanResponse, images []composeLocalImage) error {
	marked := map[string]bool{}
	for _, w := range plan.Workloads {
		if w.ImageSource == api.PlanImageSourceLocalUpload {
			marked[strings.ToLower(w.Name)] = true
		}
	}
	var missing []string
	for _, img := range images {
		if !marked[strings.ToLower(img.service)] {
			missing = append(missing, img.service)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("this Gregale server did not accept %s as local images, so nothing was uploaded; it may not support --local-images yet", strings.Join(missing, ", "))
}

// stageComposeLocalImages saves, converts and uploads each image, staged for
// the plan's project. It returns each service's upload ID; on failure it
// cancels the uploads it opened.
func stageComposeLocalImages(ctx context.Context, client *Client, plan api.PlanResponse, images []composeLocalImage) (map[string]string, error) {
	appSlugs := make(map[string]string, len(plan.Workloads))
	for _, w := range plan.Workloads {
		appSlugs[strings.ToLower(w.Name)] = w.AppSlug
	}
	uploads := make(map[string]string, len(images))
	ok := false
	defer func() {
		if ok {
			return
		}
		for _, id := range uploads {
			_ = client.CancelProjectImageUpload(context.WithoutCancel(ctx), id)
		}
	}()
	for _, image := range images {
		id, err := stageComposeLocalImage(ctx, client, plan.ProjectSlug, appSlugs[strings.ToLower(image.service)], image)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", image.service, err)
		}
		uploads[image.service] = id
	}
	ok = true
	return uploads, nil
}

// releaseUnusedLocalImages cancels staged uploads the apply did not deploy,
// so their bytes stop counting against the account's open-upload budget: all
// of them when apid refused the apply, else those of services whose result
// is an error. A transport error leaves them for the reaper, since the apply
// may still have committed them.
func releaseUnusedLocalImages(ctx context.Context, client *Client, plan api.PlanResponse, uploads map[string]string, apply api.ApplyResponse, applyErr error) {
	if len(uploads) == 0 {
		return
	}
	cancel := func(id string) { _ = client.CancelProjectImageUpload(context.WithoutCancel(ctx), id) }
	if applyErr != nil {
		var apiErr *APIError
		if errors.As(applyErr, &apiErr) {
			cancelStagedLocalImages(ctx, client, uploads)
		}
		return
	}
	failed := map[string]bool{}
	for _, b := range apply.Builds {
		if b.Error != "" {
			failed[b.Slug] = true
		}
	}
	for _, w := range plan.Workloads {
		if id := uploads[w.Name]; id != "" && failed[w.AppSlug] {
			cancel(id)
		}
	}
}

// cancelStagedLocalImages cancels every staged upload, best effort.
func cancelStagedLocalImages(ctx context.Context, client *Client, uploads map[string]string) {
	for _, id := range uploads {
		_ = client.CancelProjectImageUpload(context.WithoutCancel(ctx), id)
	}
}

// stageComposeLocalImage uploads one service's image. When the service's app
// already exists, it first leaves out the layers the app's previous uploaded
// image has (as `--local-image` does); the apply rebuilds the full archive.
func stageComposeLocalImage(ctx context.Context, client *Client, project, appSlug string, image composeLocalImage) (string, error) {
	if err := localImageFlagProblem(image.image, "", nil); err != nil {
		return "", fmt.Errorf("image %q: %w", image.image, err)
	}
	img := newLocalImageDeploy(image.image, "")
	dir, err := os.MkdirTemp("", "gregale-local-images-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	input := filepath.Join(dir, "docker-save.tar")
	if !jsonOutput {
		PrintProgress(osStderr, "saving %s from Docker", img.sourceName)
	}
	if err := dockerSave(ctx, img.sourceName, input); err != nil {
		return "", err
	}
	err = img.convert(input, dir)
	_ = os.Remove(input)
	if err != nil {
		return "", err
	}
	path, reuse := img.archivePath, false
	if appSlug != "" {
		if thin := img.thinArchive(ctx, client, appSlug); thin != "" {
			path, reuse = thin, true
		}
	}
	f, err := os.Open(path) //nolint:forbidigo // CLI-owned temporary file.
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	sum, err := hashUploadArchive(f)
	if err != nil {
		return "", err
	}
	session, err := client.StartProjectImageUpload(ctx, api.ProjectImageUploadRequest{
		ProjectSlug: project, Workload: image.service, TotalSize: info.Size(), Sha256Hex: sum, ImageName: img.imageName,
		ReuseImageBase: reuse,
	})
	if err != nil {
		return "", err
	}
	var progress resumableUploadProgress
	if !jsonOutput {
		last := -1
		progress = func(uploaded, total int64) {
			percent := int(uploaded * 100 / total)
			if percent == last && uploaded != total {
				return
			}
			last = percent
			PrintProgress(osStderr, "uploading %s image: %d%% (%d/%d MiB)", image.service, percent, uploaded/(1024*1024), total/(1024*1024))
		}
	}
	err = uploadChunksWith(ctx, session, f, progress, func(ctx context.Context, offset int64, chunk []byte) (int64, error) {
		return client.AppendProjectImageUpload(ctx, session.UploadID, offset, chunk)
	})
	if err != nil {
		_ = client.CancelProjectImageUpload(context.WithoutCancel(ctx), session.UploadID)
		return "", err
	}
	return session.UploadID, nil
}
