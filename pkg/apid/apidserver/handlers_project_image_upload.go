package apidserver

// handlers_project_image_upload.go stages Compose local images for a project
// apply (ADR-20261130140000). The sessions use the resumable upload protocol
// of /v1/uploads, but they are opened on project routes, so projectaccess
// resolves the same resource account and organization role a project scan
// and apply do. Only the apply commits them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apid/imageupload"
	"github.com/onebox-faas/faas/pkg/ociarchive"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// projectWorkloadNamePattern accepts a Compose service name.
var projectWorkloadNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

var uploadIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// validProjectWorkloadName reports whether name can be a Compose service.
func validProjectWorkloadName(name string) bool {
	return projectWorkloadNamePattern.MatchString(name)
}

// stagedUploadKey is the upload_sessions.app_slug of a session staged for a
// project apply. No app slug contains "/", so it never names an app.
func stagedUploadKey(projectSlug, workload string) string {
	return projectSlug + "/" + strings.ToLower(workload)
}

// stagedUploadSession reports whether row was staged for a project apply.
func stagedUploadSession(row sqlc.UploadSession) bool {
	return strings.Contains(row.AppSlug, "/")
}

// uploadRequestID is the session an upload request addresses: the {id} path
// segment of /v1/uploads/{id}, or the upload_id query parameter of the
// project route, whose path stays literal so it cannot overlap
// /v1/projects/{slug}/... patterns.
func uploadRequestID(r *http.Request) string {
	if id := r.PathValue("id"); id != "" {
		return id
	}
	return r.URL.Query().Get("upload_id")
}

// projectImageUploadRoute reports whether r arrived on a staged project
// image upload route rather than an app upload route.
func projectImageUploadRoute(r *http.Request) bool {
	return strings.Contains(r.Pattern, "/projects/_image-uploads")
}

// stagedUploadOwner authorizes a staged session on a project route. acct is
// the resource account projectaccess resolved for the request; the session
// must belong to it. Anything else answers not found, as an unknown ID does.
func stagedUploadOwner(acct state.Account, row sqlc.UploadSession) (state.Account, *api.Problem) {
	if !stagedUploadSession(row) || row.AccountID != pgtypeFromUUIDString(acct.ID) {
		return state.Account{}, api.ErrUploadSessionNotFound(row.ID)
	}
	return acct, nil
}

// handleStartProjectImageUpload is POST /v1/projects/_image-uploads.
func (s *server) handleStartProjectImageUpload(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.ProjectImageUploadRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request body", err.Error()))
		return
	}
	if !api.ValidProjectSlug(req.ProjectSlug) {
		api.WriteProblem(w, api.ErrValidation("project_slug must be a valid project name"))
		return
	}
	if !validProjectWorkloadName(req.Workload) {
		api.WriteProblem(w, api.ErrValidation("workload must be a Compose service name"))
		return
	}
	if req.TotalSize <= 0 {
		api.WriteProblem(w, api.ErrValidation("total_size must be > 0"))
		return
	}
	if prob := uploadSHA256HexProblem(req.Sha256Hex); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	opts := &api.UploadDeployOptions{SourceFormat: api.UploadSourceFormatOCIImageArchive, ImageName: req.ImageName, ReuseImageBase: req.ReuseImageBase}
	if prob := opts.ValidateSourceFormat(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := s.imageUploadReleaseProblem(acct, opts); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	// The service's app may not exist yet; the apply checks the app's own
	// policy (function apps, signed images) before it deploys.
	maxBytes, prob := imageupload.SizeCap(state.App{}, limits, opts, req.TotalSize)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	s.openUploadSession(w, r, acct, actorAccount(r, acct), stagedUploadKey(req.ProjectSlug, req.Workload),
		req.TotalSize, req.Sha256Hex, opts, limits, maxBytes)
}

// parseProjectLocalImages reads the local_images multipart field: a JSON
// object of Compose service names to staged upload IDs (empty on a scan).
// Names are lower-cased, as workload names match case-insensitively.
func parseProjectLocalImages(part io.Reader) (map[string]string, *api.Problem) {
	raw, err := io.ReadAll(io.LimitReader(part, 16<<10+1))
	if err != nil || len(raw) > 16<<10 {
		return nil, api.ErrValidation("local_images must be a small JSON object of service names to upload IDs")
	}
	var uploads map[string]string
	if json.Unmarshal(raw, &uploads) != nil || len(uploads) == 0 {
		return nil, api.ErrValidation("local_images must be a JSON object of service names to upload IDs")
	}
	if len(uploads) > api.MaxProjectLocalImages {
		return nil, api.ErrValidation(fmt.Sprintf("local_images names %d services; at most %d may use local images", len(uploads), api.MaxProjectLocalImages)).
			WithLimit(api.MaxProjectLocalImages, int64(len(uploads))).
			WithDocs("https://gregale.dev/docs/container-compatibility#compose-projects-from-local-images")
	}
	out := make(map[string]string, len(uploads))
	ids := make(map[string]bool, len(uploads))
	for name, id := range uploads {
		if !validProjectWorkloadName(name) || (id != "" && !uploadIDPattern.MatchString(id)) {
			return nil, api.ErrValidation("local_images holds an invalid service name or upload ID")
		}
		key := strings.ToLower(name)
		if _, dup := out[key]; dup {
			return nil, api.ErrValidation("local_images names a service twice")
		}
		// One upload deploys one service; the apply holds each upload's
		// lock while it deploys it.
		if id != "" && ids[id] {
			return nil, api.ErrValidation("local_images names one upload for two services")
		}
		ids[id] = true
		out[key] = id
	}
	return out, nil
}

// localImageNames is the sorted service list a plan token binds.
func localImageNames(uploads map[string]string) []string {
	if len(uploads) == 0 {
		return nil
	}
	names := slices.Collect(maps.Keys(uploads))
	slices.Sort(names)
	return names
}

// markProjectLocalImages checks the services a deploy supplies as local
// images and marks them on the plan. Each must be a selected, deployable
// service; a managed datastore is never one. An image: service whose Compose
// command or entrypoint replaces the image's is refused, because the
// uploaded-image path keeps the image's own ENTRYPOINT and CMD.
func (s *server) markProjectLocalImages(acct state.Account, req *scanPlanRequest, workloads []reposcan.Workload, plan []api.PlanWorkload, applying bool) *api.Problem {
	if len(req.LocalImages) == 0 {
		return nil
	}
	if !s.platformFlagEnabled(platformflags.LocalImageDeploys, acct) {
		return api.ErrImageArchiveUnavailable()
	}
	if req.SafeRelease != nil {
		return api.ErrValidation("--local-images cannot be combined with an atomic project release yet")
	}
	byName := make(map[string]int, len(workloads))
	for i, w := range workloads {
		byName[strings.ToLower(w.Name)] = i
	}
	for _, name := range localImageNames(req.LocalImages) {
		i, ok := byName[name]
		if !ok {
			return api.ErrValidation(fmt.Sprintf("local_images names %q, which is not a service this deploy selects (datastores stay managed)", name))
		}
		w := workloads[i]
		if w.Image != "" && (len(w.Command) > 0 || (w.ImageProcess != nil && w.ImageProcess.Entrypoint != nil)) {
			return api.ErrValidation(fmt.Sprintf("service %q sets command: or entrypoint: on an image; --local-images keeps the image's own, so set them in the image or deploy it from a registry", w.Name))
		}
		if applying && req.LocalImages[name] == "" {
			return api.ErrValidation(fmt.Sprintf("local_images has no upload for service %q", w.Name))
		}
		if i < len(plan) {
			plan[i].ImageSource = api.PlanImageSourceLocalUpload
		}
	}
	return nil
}

type projectLocalImagesKey struct{}

// withProjectLocalImages hands the apply's staged uploads to the release loop.
func withProjectLocalImages(ctx context.Context, uploads map[string]string) context.Context {
	if len(uploads) == 0 {
		return ctx
	}
	return context.WithValue(ctx, projectLocalImagesKey{}, uploads)
}

// projectLocalImageUpload is the staged upload the apply names for workload.
func projectLocalImageUpload(ctx context.Context, workload string) string {
	uploads, _ := ctx.Value(projectLocalImagesKey{}).(map[string]string)
	return uploads[strings.ToLower(workload)]
}

// withProjectLocalImageApps adds to changed every selected app whose service
// names a local image upload and that neither added nor changed already
// holds.
func withProjectLocalImageApps(selected, added, changed []state.App, uploads map[string]string) []state.App {
	touched := make(map[string]bool, len(added)+len(changed))
	for _, app := range added {
		touched[app.ID] = true
	}
	for _, app := range changed {
		touched[app.ID] = true
	}
	out := changed
	for _, app := range selected {
		if touched[app.ID] || uploads[strings.ToLower(projectAppServiceName(app))] == "" {
			continue
		}
		out = append(out, app)
		touched[app.ID] = true
	}
	return out
}

// uploadSessionKeyLabel names an upload session's key for customers: an app,
// or the project service a staged session (<project>/<service>) is for.
func uploadSessionKeyLabel(key string) string {
	if project, service, ok := strings.Cut(key, "/"); ok {
		return fmt.Sprintf("service %q of project %q", service, project)
	}
	return fmt.Sprintf("app %q", key)
}

// projectLocalImage is a staged upload the apply accepted for one service.
type projectLocalImage struct {
	uploadID string
	row      sqlc.UploadSession
	params   *apidsource.UploadedImage
	// partPath and bytes are the archive to deploy: the upload, or the full
	// archive rebuilt from a thin upload and the app's image base.
	partPath string
	bytes    int64
	summary  ociarchive.Summary
	// unlock releases the upload's session lock, held from accept until
	// recordProjectLocalImage marks it committed, so a cancel, the reaper or
	// a concurrent apply cannot touch the archive in between.
	unlock func()
}

// release drops the session lock of an accepted upload; it is safe to call
// on the zero value and more than once.
func (p *projectLocalImage) release() {
	if p.unlock != nil {
		p.unlock()
		p.unlock = nil
	}
}

// acceptProjectLocalImage checks a staged upload against the service it is
// named for and inspects the archive, as a single-app commit does. The
// returned string is the customer-facing refusal. An accepted upload holds
// its session lock until the caller releases it.
func (s *server) acceptProjectLocalImage(ctx context.Context, acct state.Account, project state.Project, app state.App, uploadID string) (projectLocalImage, string) {
	unlock := lockUploadSession(uploadID)
	image, refusal := s.acceptLockedProjectLocalImage(ctx, acct, project, app, uploadID)
	if refusal != "" {
		unlock()
		return projectLocalImage{}, refusal
	}
	image.unlock = unlock
	return image, ""
}

func (s *server) acceptLockedProjectLocalImage(ctx context.Context, acct state.Account, project state.Project, app state.App, uploadID string) (projectLocalImage, string) {
	row, err := s.store.GetUploadSession(ctx, uploadID)
	if err != nil || row.AccountID != pgtypeFromUUIDString(acct.ID) || row.AppSlug != stagedUploadKey(project.Slug, projectAppServiceName(app)) {
		return projectLocalImage{}, "local image upload not found for this service"
	}
	if row.Status != "open" {
		return projectLocalImage{}, "local image upload is " + row.Status + "; upload the image again"
	}
	if uploadSessionExpired(row) {
		return projectLocalImage{}, "local image upload expired; upload the image again"
	}
	if row.ReceivedBytes != row.TotalSize {
		return projectLocalImage{}, fmt.Sprintf("local image upload is incomplete (%d of %d bytes)", row.ReceivedBytes, row.TotalSize)
	}
	// Hashing, rebuilding and inspecting the archive get the size-scaled
	// bound a single-app commit gives them (H10-26), not what is left of
	// the apply's fixed deadline after earlier services.
	ctx, cancel := reqbudget.Detached(ctx, uploadCommitProcessTimeout(uploadCommitWorkBytes(row)))
	defer cancel()
	if prob, err := s.verifyUploadChecksum(ctx, row, acct.ID); err != nil || prob != nil {
		if err != nil {
			s.log.Warn("apid: verify project local image", "upload_id", uploadID, "err", err)
			return projectLocalImage{}, "local image upload could not be verified; deploy again"
		}
		return projectLocalImage{}, "local image upload failed its checksum; upload the image again"
	}
	var opts api.UploadDeployOptions
	if json.Unmarshal(row.DeployOptions, &opts) != nil || !opts.IsImageArchive() {
		return projectLocalImage{}, "local image upload is not an image archive"
	}
	if prob := s.imageUploadReleaseProblem(acct, &opts); prob != nil {
		return projectLocalImage{}, prob.Detail
	}
	if prob := imageupload.AppProblem(app, opts); prob != nil {
		return projectLocalImage{}, prob.Detail
	}
	partPath, size := row.PartPath, row.ReceivedBytes
	if opts.ReuseImageBase {
		// A thin upload left out layers the app's image base holds: rebuild
		// the full archive next to it, as a single-app commit does.
		full, prob := s.rebuildImageUpload(ctx, app, row.PartPath, api.MustLimitsFor(acct.Plan))
		if prob != nil {
			if prob.Code == api.CodeImageBaseChanged {
				return projectLocalImage{}, "the service's previous image changed since the upload; deploy again"
			}
			return projectLocalImage{}, prob.Detail
		}
		partPath, size = imageupload.FullPath(row.PartPath), full
	}
	summary, prob := imageupload.Inspect(partPath)
	if prob != nil {
		return projectLocalImage{}, prob.Detail
	}
	params := imageupload.Params(&summary, opts.ImageName)
	// The first Compose ports: target is the serving port (ADR-678).
	if params != nil && app.Manifest.ProjectImagePort > 0 {
		params.Port = app.Manifest.ProjectImagePort
	}
	return projectLocalImage{uploadID: uploadID, row: row, params: params, partPath: partPath, bytes: size, summary: summary}, ""
}

// useProjectLocalImage turns a service's enqueue parameters into an
// uploaded-image deployment: no source build and no registry pull. The
// Compose process and healthcheck stay, and imaged applies them as it does
// to a built image.
func useProjectLocalImage(p *apidsource.EnqueueParams, image projectLocalImage) {
	p.Kind = state.DeploymentKindDockerfile
	p.ImageRef, p.ImagePort, p.ImageCommand = "", 0, nil
	p.DockerfilePath, p.SourceRoot, p.DockerfileBuild = "", "", nil
	p.SourcePath = image.partPath
	p.SourceBytes = image.bytes
	p.SourceURL = "local-image://project-upload/" + image.uploadID
	p.UploadedImage = image.params
}

// recordProjectLocalImage marks a staged upload committed to the deployment
// the apply created, so the reaper keeps its archive while the build reads
// it and no later apply consumes it twice. The archive becomes the app's
// image base, so its next --local-images deploy uploads only new layers.
func (s *server) recordProjectLocalImage(ctx context.Context, app state.App, image projectLocalImage, deploymentID, buildID string) {
	s.saveImageBase(ctx, app, image.partPath, image.summary)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), uploadCommitFinishTimeout)
	defer cancel()
	if _, err := s.store.RecordUploadCommitOutcome(ctx, sqlc.RecordUploadCommitOutcomeParams{
		UploadID: image.uploadID, DeploymentID: deploymentID, BuildID: buildID,
	}); err != nil && !errors.Is(err, state.ErrConflict) {
		s.log.Warn("apid: record project local image outcome", "upload_id", image.uploadID, "err", err)
	}
	if _, err := s.store.MarkUploadSessionCommitted(ctx, sqlc.MarkUploadSessionCommittedParams{
		ID: image.uploadID, DeploymentID: pgtype.Text{String: deploymentID, Valid: true},
	}); err != nil && !errors.Is(err, state.ErrConflict) {
		s.log.Warn("apid: mark project local image committed", "upload_id", image.uploadID, "err", err)
	}
}
