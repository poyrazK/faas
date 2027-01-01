package object

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func viewObjectUploadRoute(route state.ObjectUploadRoute) api.ObjectUploadRoute {
	out := api.ObjectUploadRoute{ID: route.ID, Name: route.Name, BucketID: route.BucketID, KeyPrefix: route.KeyPrefix, MaxBytes: route.MaxBytes, AllowedContentTypes: append([]string(nil), route.AllowedContentTypes...), Enabled: route.Enabled, CreatedAt: route.CreatedAt, UpdatedAt: route.UpdatedAt}
	if !route.Encryption.Empty() {
		selection := route.Encryption.Clone().Selection
		out.Encryption = &selection
	}
	return out
}

func (s *Service) uploadRouteStore(w http.ResponseWriter) (state.ObjectUploadRouteStore, bool) {
	store, ok := s.Host.Store().(state.ObjectUploadRouteStore)
	if !ok {
		BucketProblem(w, objectstorage.ErrUnavailable)
	}
	return store, ok
}

func (s *Service) ListObjectUploadRoutes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := s.uploadRouteStore(w)
	if !ok {
		return
	}
	routes, err := store.ListObjectUploadRoutes(r.Context(), acct.ID, app.ID)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	items := make([]api.ObjectUploadRoute, 0, len(routes))
	for _, route := range routes {
		items = append(items, viewObjectUploadRoute(route))
	}
	httpkit.WriteJSON(w, http.StatusOK, api.ObjectUploadRouteList{Items: items})
}

func (s *Service) CreateObjectUploadRoute(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := s.uploadRouteStore(w)
	if !ok {
		return
	}
	if !s.ObjectStorageEnabled() {
		BucketProblem(w, ErrObjectStorageDisabled)
		return
	}
	var req api.CreateObjectUploadRouteRequest
	if !decodeBucketRequest(w, r, &req) {
		return
	}
	buckets, ok := s.Host.Store().(state.ObjectBucketStore)
	if !ok {
		BucketProblem(w, objectstorage.ErrUnavailable)
		return
	}
	if req.BucketID == "" {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	b, err := buckets.GetObjectBucket(r.Context(), acct.ID, app.ID, req.BucketID)
	if err != nil || b.State != "ready" {
		BucketProblem(w, state.ErrNotFound)
		return
	}
	if !s.AuthorizeBucketData(w, r, b, state.ObjectBucketPermissionWrite) {
		return
	}
	route, status, err := s.configureObjectUploadRoute(r.Context(), b, store, req)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, status, viewObjectUploadRoute(route))
}

func (s *Service) DeleteObjectUploadRoute(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := s.uploadRouteStore(w)
	if !ok {
		return
	}
	if err := store.DeleteObjectUploadRoute(r.Context(), acct.ID, app.ID, r.PathValue("route")); err != nil {
		BucketProblem(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func validObjectUploadRouteName(name string) bool {
	return regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`).MatchString(name)
}

func validObjectUploadPrefix(prefix string) bool {
	if len(prefix) > 256 || strings.ContainsAny(prefix, "\\\r\n") {
		return false
	}
	if prefix == "" {
		return true
	}
	for _, segment := range strings.Split(prefix, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return objectstorage.ValidKey(prefix)
}

func validUploadContentType(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || strings.Count(value, "/") != 1 || strings.ContainsAny(value, " \t\r\n") {
		return false
	}
	parts := strings.SplitN(value, "/", 2)
	return parts[0] != "" && parts[1] != "" && parts[1] != "*" || strings.HasSuffix(value, "/*")
}

// ObjectStorageEnabled reports whether a backend is configured and the S3
// runtime switch is on. A Service without a Host (a bare apid server in
// tests) has no backend.
func (s *Service) ObjectStorageEnabled() bool {
	return s.Host != nil && s.Host.ObjectStorage() != nil && s.Host.S3RuntimeEnabled()
}

func (s *Service) ObjectStorageProvisioningReady() bool {
	if !s.ObjectStorageEnabled() || !s.Host.ObjectStorage().CanProvisionAllRegions() {
		return false
	}
	return !s.providerRefusingCredentials()
}

// providerRefusingCredentials reports a default backend whose provider last
// refused this installation's credentials (providerHealth).
func (s *Service) providerRefusingCredentials() bool {
	registry := s.Host.ObjectStorage()
	if registry == nil {
		return false
	}
	var backends []string
	for _, region := range registry.Regions() {
		placements, _ := registry.Placements(region)
		for _, backend := range placements {
			backends = append(backends, backend.ID)
		}
	}
	return s.health.anyFailing(backends, time.Now())
}

// BucketView deliberately excludes operator placement, credentials and leases.
type BucketView = api.ObjectBucket

func viewBucket(b state.ObjectBucket) BucketView {
	return BucketView{ID: b.ID, Name: b.Name, Scope: b.Scope, Region: b.Region, State: b.State, Public: b.PublicRead, ServeAt: b.ServeAt, CreatedAt: b.CreatedAt, Retry: bucketRetry(b)}
}

// bucketRetry explains a create or delete that failed and is being retried.
// A fresh claim clears last_error_code, so only a recorded failure shows.
func bucketRetry(b state.ObjectBucket) *api.ObjectBucketRetry {
	if b.State != "provisioning" && b.State != "deleting" || b.LastErrorCode == "" {
		return nil
	}
	return &api.ObjectBucketRetry{Reason: b.LastErrorCode, Detail: api.ObjectBucketRetryDetail(b.LastErrorCode), Attempts: b.AttemptCount, RetryAt: b.RetryAt.UTC()}
}

// ErrObjectStorageDisabled marks the operator gate: the installation has
// object storage switched off, so retrying cannot help. It still matches
// objectstorage.ErrUnavailable for callers that test the broad class.
var ErrObjectStorageDisabled = fmt.Errorf("%w: not enabled on this installation", objectstorage.ErrUnavailable)

// ErrObjectStorageProviderRefused marks a provider that is refusing this
// installation's credentials. A create is refused before any bucket row is
// reserved, instead of leaving it stuck in provisioning (Hunt 14 H14-14).
var ErrObjectStorageProviderRefused = fmt.Errorf("%w: the storage provider is refusing this installation's credentials", objectstorage.ErrUnavailable)

func BucketProblem(w http.ResponseWriter, err error) {
	status, code, detail := 503, "object_storage_unavailable", "Object storage is unavailable; retry later."
	switch {
	case errors.Is(err, ErrObjectStorageDisabled):
		detail = "Object storage is not enabled on this Gregale installation; `gregale capabilities` shows feature availability."
	case errors.Is(err, ErrObjectStorageProviderRefused):
		detail = "Object storage is unavailable on this Gregale installation: its storage provider is refusing the platform's credentials. No bucket was created; `gregale capabilities` shows it as unavailable until an operator fixes the credentials."
	case errors.Is(err, state.ErrObjectStorageRestoreFenced):
		status, code, detail = 503, "object_storage_restore_fenced", "Object storage is paused until an operator accepts the restored database timeline."
	case errors.Is(err, state.ErrObjectBucketWriteFenced):
		status, code, detail = 503, "object_storage_checkpoint_active", "Bucket writes are temporarily paused for checkpoint capture."
	case errors.Is(err, state.ErrObjectUsageStale):
		status, code, detail = 503, "object_storage_usage_stale", "Storage accounting is not configured or usage data is stale; new provider requests and transfer authorizations are blocked."
	case errors.Is(err, objectstorage.ErrObjectLockRequiresNewBucket):
		status, code, detail = 409, "object_lock_requires_new_bucket", "This bucket's storage accepts Object Lock only when a bucket is created, and this bucket was created without it. Create a new bucket with Object Lock (`object_lock: true`, `gregale add bucket --object-lock`) and move the objects there."
	case errors.Is(err, objectstorage.ErrVersioningUnavailable):
		status, code, detail = 409, "object_storage_versioning_unavailable", "This region has no versioned storage, so a bucket cannot be created with versioning here. Create it without `versioning`, or in a region that offers it (`gregale capabilities`)."
	case errors.Is(err, objectstorage.ErrVersioningPermanent):
		status, code, detail = 409, "object_storage_versioning_permanent", "This bucket was created versioned, and its versioning cannot be suspended. Delete old versions instead, or move the objects to a bucket created without versioning."
	case errors.Is(err, objectstorage.ErrObjectLockPlan):
		status, code, detail = 403, "object_lock_plan_limit", "The bucket owner's plan does not include this much Object Lock protection: Free includes none, Hobby 90 days, Pro 1 year and Scale 7 years of retention. Choose a shorter retention or upgrade the plan."
	case errors.Is(err, state.ErrObjectBudget):
		status, code, detail = 402, "object_storage_budget_reached", "The object storage safety budget has been reached; new provider requests and transfer authorizations are blocked."
	case errors.Is(err, state.ErrObjectStorageRegionFull):
		status, code, detail = 503, "object_storage_region_full", "Gregale has no room for new buckets in this region right now, and its operators are alerted. No bucket was created and existing buckets are unaffected; retry later."
	case errors.Is(err, state.ErrObjectCapacity):
		status, code, detail = 409, "object_storage_capacity_reserved", "The object storage capacity limit would be exceeded by this upload reservation."
	case errors.Is(err, state.ErrNotFound), errors.Is(err, objectstorage.ErrNotFound):
		status, code, detail = 404, "object_storage_not_found", "Bucket or object not found."
	case errors.Is(err, state.ErrObjectDownloadBatchChanged):
		status, code, detail = 409, "object_download_batch_changed", "The recovery token is bound to a different batch of parts."
	case errors.Is(err, state.ErrObjectDownloadBatchGone):
		status, code, detail = 410, "object_download_batch_gone", "The original batch was released, expired, or has a used grant."
	case errors.Is(err, errObjectDownloadPlanExpired):
		status, code, detail = 412, api.ObjectDownloadPlanExpiredCode, "The download plan expired. Request a fresh plan."
	case errors.Is(err, errObjectDownloadPlanUnavailable):
		status, code, detail = 501, "object_download_plan_unavailable", "This API instance cannot verify the download plan."
	case errors.Is(err, objectstorage.ErrPreconditionFailed):
		status, code, detail = 412, "object_storage_precondition_failed", "The object no longer matches the requested condition."
	case errors.Is(err, objectstorage.ErrConditionalConflict):
		status, code, detail = 409, "object_storage_conditional_conflict", "Start a new multipart upload after a conflicting write."
	case errors.Is(err, objectstorage.ErrConditionalNotFound):
		status, code, detail = 404, "object_storage_conditional_not_found", "The conditional destination object no longer exists."
	case errors.Is(err, objectstorage.ErrObjectNotTaggable):
		status, code, detail = 405, "object_storage_not_taggable", "The specified object version does not support tagging."
	case errors.Is(err, objectstorage.ErrInvalid):
		status, code, detail = 400, "object_storage_invalid", "Invalid object storage request."
	case errors.Is(err, objectstorage.ErrUnsupported):
		status, code, detail = 501, "object_storage_unsupported", "This object storage operation is not supported by the selected provider."
	case errors.Is(err, objectstorage.ErrNotEmpty):
		status, code, detail = 409, "bucket_not_empty", "Empty the bucket, including any versions, before deleting it."
	case errors.Is(err, state.ErrObjectDeletionNeedsVersioning):
		status, code, detail = 412, "object_storage_versioning_required", "A guarded deletion needs versioning Enabled on the bucket. Re-enable versioning, then retry."
	case errors.Is(err, state.ErrObjectBucketTransition):
		status, code, detail = 503, "object_storage_bucket_transition", "The bucket is finishing a versioning or capacity inventory; retry after the Retry-After delay."
		w.Header().Set("Retry-After", strconv.Itoa(api.ObjectBucketTransitionRetryAfterSeconds))
	case errors.Is(err, state.ErrObjectBucketBusy):
		status, code, detail = 503, "object_storage_busy", "Other work on this object has not settled yet, such as an unfinished upload or an unused signed upload URL (it holds the object until it is used or expires, at most 15 minutes); retry after the Retry-After delay."
		w.Header().Set("Retry-After", "1")
	case errors.Is(err, state.ErrObjectMultipartResumeMismatch):
		status, code, detail = 409, "object_multipart_resume_mismatch", "Choose the original file for this upload. To upload a different file, abort the unfinished session first."
	case errors.Is(err, errMultipartChecksumMismatch):
		status, code, detail = 409, "object_multipart_checksum_mismatch", "Storage could not verify the selected parts. Check the unfinished upload before completing it again."
	case errors.Is(err, state.ErrConflict), errors.Is(err, objectstorage.ErrConflict):
		status, code, detail = 409, "object_storage_conflict", "Bucket is busy, conflicts with this request, or the bucket limit was reached. An unfinished upload or an unused signed upload URL holds its object until it is used or expires (at most 15 minutes)."
	}
	problem := api.NewProblem(status, code, http.StatusText(status), detail)
	var limit *state.ObjectStorageLimitError
	if errors.As(err, &limit) {
		problem.Limit, problem.Observed, problem.LimitKind = &limit.Limit, &limit.Observed, limit.Kind
		problem.Detail = detail + " Limit: " + limit.Kind + "."
		problem.DocsURL = api.ObjectStorageLimitsDocsURL
		if status == http.StatusConflict && limit.Kind == "active_url_capabilities" {
			problem = problem.WithHeader("Retry-After", "1")
		}
	}
	if errors.Is(err, objectstorage.ErrNotEmpty) {
		// The refusal named no way to empty the bucket, and the CLI has no
		// one-step empty (prod hunt r25).
		problem.Hint = "Empty it with gregale bucket purge APP BUCKET_ID --yes (without --yes it only counts the objects; retained versions go with gregale bucket version delete), then delete the bucket again."
	}
	if errors.Is(err, ErrObjectStorageDisabled) {
		// Without its own hint the CLI's 5xx fallback said "check Gregale's
		// service status … before retrying a deploy" for a feature the
		// installation does not run (prod hunt 2026-11-21).
		problem.Hint = "Object storage is not enabled on this Gregale installation; retrying will not help. Ask its operator to enable it."
	}
	api.WriteProblem(w, problem)
}

func decodeBucketRequest(w http.ResponseWriter, r *http.Request, out any) bool {
	return decodeBucketRequestLimit(w, r, out, api.MaxObjectControlRequestBytes)
}

func decodeBucketRequestLimit(w http.ResponseWriter, r *http.Request, out any, limit int64) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	var extra any
	if d.Decode(out) != nil || d.Decode(&extra) != io.EOF {
		BucketProblem(w, objectstorage.ErrInvalid)
		return false
	}
	return true
}

func (s *Service) bucketStore(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, state.ObjectBucketStore, bool) {
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return app, nil, false
	}
	st, ok := s.Host.Store().(state.ObjectBucketStore)
	if !ok {
		BucketProblem(w, objectstorage.ErrUnavailable)
	}
	return app, st, ok
}

func (s *Service) ListBuckets(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, st, ok := s.bucketStore(w, r, acct)
	if !ok {
		return
	}
	var buckets []state.ObjectBucket
	var err error
	p, principalOK := httpkit.PrincipalFrom(r)
	access, hasAccessStore := s.Host.Store().(state.ObjectBucketAccessStore)
	if principalOK && p.Key != nil && !httpkit.APIKeyCarriesScope(*p.Key, api.ScopeAdmin) && !httpkit.APIKeyCarriesScope(*p.Key, api.ScopeStorageManage) {
		if !hasAccessStore {
			BucketProblem(w, objectstorage.ErrUnavailable)
			return
		}
		buckets, err = access.ListObjectBucketsForKey(r.Context(), acct.ID, app.ID, p.Key.ID)
	} else {
		buckets, err = st.ListObjectBuckets(r.Context(), acct.ID, app.ID)
	}
	if err != nil {
		BucketProblem(w, err)
		return
	}
	items := make([]BucketView, 0, len(buckets))
	for _, b := range buckets {
		view := viewBucket(b)
		backend := s.controlBucketBackend(b)
		view.ConditionalMultipart = backend.ConditionalMultipart
		view.MultipartChecksumSHA256 = backend.MultipartChecksumSHA256
		view.SignedPutChecksumSHA256 = backend.SignedPutChecksumSHA256
		view.VerifiedDownloadSHA256 = backend.VerifiedDownloadSHA256
		view.VerifiedMultipartDownloadSHA256 = backend.VerifiedMultipartDownloadSHA256
		view.ResumableVerifiedDownloads = backend.ResumableVerifiedDownloads
		items = append(items, view)
	}
	catalog := s.objectBucketCatalog(items)
	if catalog.DefaultScope, err = s.ReleasedBucketScope(r.Context(), app, api.DefaultEnvScope); err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, 200, catalog)
}

func (s *Service) objectBucketCatalog(items []BucketView) api.ObjectBucketList {
	result := api.ObjectBucketList{Items: items, Enabled: s.ObjectStorageProvisioningReady(), Regions: []string{}}
	if s.Host.ObjectStorage() != nil {
		result.Regions, result.DefaultRegion = s.Host.ObjectStorage().Regions(), s.Host.ObjectStorage().DefaultRegion
		result.MaxUploadBytes, result.MaxBucketsPerApp = s.Host.ObjectStorage().MaxUploadBytes, s.Host.ObjectStorage().MaxBucketsPerApp
		result.MaxSinglePutBytes, result.MaxPartBytes = s.Host.ObjectStorage().MaxSinglePutBytes, s.Host.ObjectStorage().MaxPartBytes
		result.TransferTimeoutSeconds = int64(s.Host.ObjectStorage().TransferTimeout() / time.Second)
		result.UploadProfile = s.Host.ObjectStorage().Transfer.Profile
	}
	return result
}

func (s *Service) loadBucketRecord(w http.ResponseWriter, r *http.Request, acct state.Account) (state.ObjectBucket, state.ObjectBucketStore, bool) {
	app, st, ok := s.bucketStore(w, r, acct)
	if !ok {
		return state.ObjectBucket{}, nil, false
	}
	id := r.PathValue("bucket")
	if _, err := uuid.Parse(id); err != nil {
		BucketProblem(w, state.ErrNotFound)
		return state.ObjectBucket{}, nil, false
	}
	bucket, err := st.GetObjectBucket(r.Context(), acct.ID, app.ID, id)
	if err != nil {
		BucketProblem(w, err)
		return bucket, st, false
	}
	return bucket, st, true
}

type CreateBucketRequest struct {
	Name    string `json:"name"`
	Scope   string `json:"scope"`
	Region  string `json:"region"`
	Public  bool   `json:"public"`
	ServeAt string `json:"serve_at"`
	// ObjectLock asks for a bucket created with Object Lock. Some providers
	// accept Object Lock only at creation (ADR-20261119065000). The bucket
	// is permanently versioned.
	ObjectLock bool `json:"object_lock,omitempty"`
	// Versioning asks for a bucket on the region's always-versioned backend,
	// versioned before it is ready and never suspendable
	// (ADR-20261220081023).
	Versioning bool `json:"versioning,omitempty"`
}

// ReleasedBucketScope is the scope a bucket asked for in scope belongs in: an
// app in a production release has no deployment that reads default.
func (s *Service) ReleasedBucketScope(ctx context.Context, app state.App, scope string) (string, error) {
	if scope != api.DefaultEnvScope {
		return scope, nil
	}
	released, err := state.AppInProductionRelease(ctx, s.Host.Store(), app)
	if err != nil {
		return "", err
	}
	if released {
		return "production", nil
	}
	return scope, nil
}

// confirmBucketScope returns the bucket reserved for requested in the scope it
// has now. A first production release that commits before the reservation does
// not move the new bucket.
func (s *Service) confirmBucketScope(ctx context.Context, st state.ObjectBucketStore, app state.App, requested string, b state.ObjectBucket) (state.ObjectBucket, *api.Problem) {
	unconfirmed := func() (state.ObjectBucket, *api.Problem) {
		return b, api.ErrCapacity("the bucket was reserved, but its environment could not be confirmed; try again")
	}
	now, err := s.ReleasedBucketScope(ctx, app, requested)
	if err != nil {
		return unconfirmed()
	}
	if now == b.Scope {
		return b, nil
	}
	current, err := st.GetObjectBucket(ctx, b.AccountID, b.AppID, b.ID)
	if err != nil {
		return unconfirmed()
	}
	if current.Scope != now {
		return b, api.NewProblem(http.StatusConflict, api.CodeConflict, "Production release started",
			fmt.Sprintf("the project's first production release started while bucket %q was created, so production does not have it; delete bucket %s and create it again", b.Name, b.ID))
	}
	return current, nil
}

func (s *Service) CreateBucket(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, st, ok := s.bucketStore(w, r, acct)
	if !ok {
		return
	}
	// A PR preview runs unreviewed code and is torn down with its pull
	// request; a bucket on it would outlive it (ADR-20261105090226).
	if state.IsPRPreviewApp(app) {
		api.WriteProblem(w, api.ErrPRPreviewResourceUnsupported("object storage buckets"))
		return
	}
	var req CreateBucketRequest
	if !decodeBucketRequest(w, r, &req) {
		return
	}
	if req.Scope == "" {
		req.Scope = api.DefaultEnvScope
	}
	req.ServeAt = strings.TrimSpace(req.ServeAt)
	if !regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`).MatchString(req.Name) || api.ValidateScope(req.Scope) != nil || !objectstorage.ValidPublicReadPath(req.Public, req.ServeAt) {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	if !s.ObjectStorageEnabled() {
		BucketProblem(w, ErrObjectStorageDisabled)
		return
	}
	// A bucket's bindings are delivered as secrets in its scope, so a project
	// app's "production" bucket lives in the lane production is served from,
	// Only a serving deployment decides: before the first deploy a bucket
	// keeps the scope it names, since the bucket is not a value the clone
	// fallback (ProjectEnvironmentCloneValueScope) could see.
	if app.ProjectID != "" && req.Scope == "production" {
		serving, err := state.ResolveProductionDeployment(r.Context(), s.Host.Store(), app.ID)
		switch {
		case err == nil && serving.Scope == "":
			req.Scope = api.DefaultEnvScope
		case err == nil:
			req.Scope = serving.Scope
		case !errors.Is(err, state.ErrNotFound):
			api.WriteProblem(w, api.ErrCapacity("could not resolve the production environment's scope"))
			return
		}
	}
	requested := req.Scope
	var err error
	if req.Scope, err = s.ReleasedBucketScope(r.Context(), app, req.Scope); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not resolve the production environment's scope"))
		return
	}
	if s.providerRefusingCredentials() {
		BucketProblem(w, ErrObjectStorageProviderRefused)
		return
	}
	if req.ObjectLock && !s.objectLockCreationCapable(req) {
		BucketProblem(w, objectstorage.ErrUnsupported)
		return
	}
	if req.Public && !s.Host.ObjectStorage().Accounting.Valid() {
		// Public mounts are an anonymous data plane. Do not create one when
		// the operator has not supplied the same fresh usage policy that gates
		// signed object URLs; otherwise the mount would be unmetered.
		BucketProblem(w, state.ErrObjectUsageStale)
		return
	}
	b, err := s.reserveBucket(r.Context(), st, acct.ID, app.ID, req)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	var prob *api.Problem
	if b, prob = s.confirmBucketScope(r.Context(), st, app, requested, b); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if b.State == "ready" {
		httpkit.WriteJSON(w, 200, viewBucket(b))
		return
	}
	if b.State != "provisioning" {
		BucketProblem(w, state.ErrConflict)
		return
	}
	b, err = s.ProvisionBucket(r.Context(), st, b)
	if err != nil {
		if pending, ok := s.provisioningRetry(r.Context(), st, b, err); ok {
			httpkit.WriteJSON(w, http.StatusAccepted, viewBucket(pending))
			return
		}
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, 201, viewBucket(b))
}

// provisioningRetry reports a bucket whose first provider attempt failed
// temporarily and is scheduled for retry. The bucket exists and will become
// ready, so the request is accepted and the client waits for it, as for any
// provisioning bucket. Answering 503 made `gregale add bucket` exit before
// attaching its binding, although the bucket was ready 30 s later (Hunt 33
// H33-22).
func (s *Service) provisioningRetry(ctx context.Context, st state.ObjectBucketStore, b state.ObjectBucket, cause error) (state.ObjectBucket, bool) {
	if code, _ := ObjectRetryPolicy(cause, b.AttemptCount); code != "temporary" {
		return b, false
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	current, err := st.GetObjectBucket(readCtx, b.AccountID, b.AppID, b.ID)
	if err != nil || current.State != "provisioning" {
		return b, false
	}
	return current, true
}

func (s *Service) reserveBucket(ctx context.Context, st state.ObjectBucketStore, account, app string, req CreateBucketRequest) (state.ObjectBucket, error) {
	// Resolve retries before consulting today's default, including defaults
	// removed from the creation catalog while old placements remain online.
	items, err := st.ListObjectBuckets(ctx, account, app)
	if err != nil {
		return state.ObjectBucket{}, err
	}
	for _, old := range items {
		// A deleted bucket frees its name (object_buckets_name_idx skips
		// deleted rows); matching it refused every re-create with a conflict.
		if old.Name == req.Name && old.Scope == req.Scope && old.State != "deleted" {
			if req.Region != "" && old.Region != req.Region {
				return old, state.ErrConflict
			}
			if old.PublicRead != req.Public || old.ServeAt != req.ServeAt {
				return old, state.ErrConflict
			}
			if req.ObjectLock {
				if locked, err := objectLockRequired(ctx, st, old); err != nil || !locked {
					return old, errors.Join(state.ErrConflict, err)
				}
			}
			// An earlier attempt that placed the bucket on an unversioned
			// backend must not answer a versioned create (ADR-20261220081023).
			if req.Versioning && !s.alwaysVersioned(old) {
				return old, state.ErrConflict
			}
			return old, nil
		}
	}
	// The reservation enforces the limit under its lock; checking here first
	// names the limit instead of a bare conflict.
	if live := liveBucketCount(items); live >= s.Host.ObjectStorage().MaxBucketsPerApp {
		return state.ObjectBucket{}, &state.ObjectStorageLimitError{Kind: "max_buckets_per_app", Limit: int64(s.Host.ObjectStorage().MaxBucketsPerApp), Observed: int64(live) + 1, Cause: state.ErrConflict}
	}
	if req.Region == "" {
		req.Region = s.Host.ObjectStorage().DefaultRegion
	}
	id := uuid.NewString()
	want := state.ObjectBucket{ID: id, AccountID: account, AppID: app, Name: req.Name, Scope: req.Scope, Region: req.Region, PhysicalName: objectstorage.PhysicalBucketPrefix + strings.ReplaceAll(id, "-", ""), PublicRead: req.Public, ServeAt: req.ServeAt, ObjectLockAtCreation: req.ObjectLock}
	if versioned, err := s.versionedPlacement(req); err != nil || versioned != nil {
		if err != nil {
			return state.ObjectBucket{}, err
		}
		return s.reserveVersionedBucket(ctx, st, want, versioned)
	}
	return s.ReserveRegionBucket(ctx, st, want)
}

// ReserveRegionBucket reserves want in its region the way a customer's new
// bucket is reserved: on the region's placement pool when its backends have
// bucket ceilings (ADR-20261029174627), else on the region's default
// backend. Environment branch buckets (ADR-20261031193635) use it too, so
// they never bypass a backend's ceiling.
func (s *Service) ReserveRegionBucket(ctx context.Context, st state.ObjectBucketStore, want state.ObjectBucket) (state.ObjectBucket, error) {
	if !s.Host.ObjectStorage().CanProvisionAllRegions() {
		return state.ObjectBucket{}, state.ErrObjectUsageStale
	}
	var b state.ObjectBucket
	var err error
	if s.Host.ObjectStorage().PlacementLimited(want.Region) {
		b, err = s.reservePlacedBucket(ctx, st, want)
	} else {
		var backend objectstorage.Backend
		if backend, err = s.Host.ObjectStorage().Default(want.Region); err != nil {
			return state.ObjectBucket{}, err
		}
		want.BackendID, want.BackendFingerprint = backend.ID, backend.Fingerprint
		b, err = st.ReserveObjectBucket(ctx, want, s.Host.ObjectStorage().MaxBucketsPerApp)
	}
	if err == nil && b.Region != want.Region {
		return b, state.ErrConflict
	}
	return b, err
}

// ReserveBranchBucket reserves an environment branch's copy of source
// (ADR-20261031193635). A copy of a bucket on an always-versioned backend
// goes on its region's versioned pool, so the branch keeps the versioning
// its source can never lose (ADR-20261220081023); any other copy is
// reserved like a new bucket.
func (s *Service) ReserveBranchBucket(ctx context.Context, st state.ObjectBucketStore, want, source state.ObjectBucket) (state.ObjectBucket, error) {
	if !s.alwaysVersioned(source) {
		return s.ReserveRegionBucket(ctx, st, want)
	}
	backends := s.Host.ObjectStorage().VersionedPlacements(want.Region)
	if len(backends) == 0 {
		return state.ObjectBucket{}, objectstorage.ErrVersioningUnavailable
	}
	return s.reserveVersionedBucket(ctx, st, want, backends)
}

func (s *Service) ProvisionBucket(ctx context.Context, st state.ObjectBucketStore, b state.ObjectBucket) (state.ObjectBucket, error) {
	if !s.ObjectStorageEnabled() {
		return b, objectstorage.ErrUnavailable
	}
	token := uuid.NewString()
	b, err := st.ClaimObjectBucket(ctx, b.AccountID, b.AppID, b.ID, token, "provisioning")
	if err != nil {
		return b, err
	}
	err = s.ExecuteBucketOperation(ctx, st, b)
	if err == nil {
		b.State = "ready"
	}
	return b, err
}

func finishBucket(ctx context.Context, st state.ObjectBucketStore, id, token, next string) error {
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return st.FinishObjectBucket(finishCtx, id, token, next)
}

func (s *Service) loadBucket(w http.ResponseWriter, r *http.Request, acct state.Account, ready bool) (state.ObjectBucket, state.ObjectBucketStore, objectstorage.Provider, bool) {
	b, st, ok := s.loadBucketRecord(w, r, acct)
	if !ok {
		return state.ObjectBucket{}, nil, nil, false
	}
	var err error
	if ready && b.State != "ready" {
		err = state.ErrConflict
	}
	if err != nil {
		BucketProblem(w, err)
		return b, st, nil, false
	}
	backend, err := s.Host.ObjectStorage().Resolve(b.BackendID, b.BackendFingerprint)
	if err != nil {
		BucketProblem(w, err)
		return b, st, nil, false
	}
	return b, st, backend.Provider, true
}

func (s *Service) AuthorizeBucketData(w http.ResponseWriter, r *http.Request, bucket state.ObjectBucket, permission string) bool {
	p, ok := httpkit.PrincipalFrom(r)
	if !ok {
		BucketProblem(w, objectstorage.ErrUnavailable)
		return false
	}
	if p.Key == nil || httpkit.APIKeyCarriesScope(*p.Key, api.ScopeAdmin) {
		return true
	}
	access, ok := s.Host.Store().(state.ObjectBucketAccessStore)
	if !ok {
		BucketProblem(w, objectstorage.ErrUnavailable)
		return false
	}
	allowed, err := access.ObjectBucketKeyCan(r.Context(), bucket.AccountID, bucket.ID, p.Key.ID, permission)
	if err != nil {
		BucketProblem(w, err)
		return false
	}
	if !allowed {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "object_storage_access_denied", "Forbidden", "The API key has no matching grant for this bucket."))
		return false
	}
	return true
}

func (s *Service) DeleteBucket(w http.ResponseWriter, r *http.Request, acct state.Account) {
	b, st, _, ok := s.loadBucket(w, r, acct, false)
	if !ok {
		return
	}
	if nonEmpty, err := s.customerBucketHasData(r.Context(), b); err != nil || nonEmpty {
		if err == nil {
			err = objectstorage.ErrNotEmpty
		}
		BucketProblem(w, err)
		return
	}
	token := uuid.NewString()
	b, err := st.ClaimObjectBucket(r.Context(), b.AccountID, b.AppID, b.ID, token, "deleting")
	if err != nil {
		BucketProblem(w, err)
		return
	}
	err = s.ExecuteBucketOperation(r.Context(), st, b)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// revokeDeletedBucketBindings revokes the owning app's compute bindings once
// the provider has deleted the bucket. Deletion used to revoke them before the
// claim; a claim refused for an open multipart upload, a pending write or a
// fence then left a ready bucket whose app had lost its credentials. Running
// it here, after the provider proved the bucket gone, means a refused or
// retried deletion never strands the app, and every retry repeats it.
func (s *Service) revokeDeletedBucketBindings(ctx context.Context, b state.ObjectBucket) error {
	bindings, ok := s.Host.Store().(state.ObjectS3CredentialBindingStore)
	if !ok {
		return nil
	}
	credentials, err := bindings.ListObjectS3Credentials(ctx, b.AccountID, b.ID)
	if err != nil {
		return err
	}
	for _, credential := range credentials {
		if credential.ManagedAppID != b.AppID {
			continue
		}
		changed, err := bindings.RevokeObjectS3ComputeBinding(ctx, b.AccountID, b.ID, credential.ID)
		if err != nil {
			return err
		}
		if changed {
			s.Host.NotifyRuntimeConfigChange(ctx, db.NotifySecretRotated, state.Account{ID: b.AccountID}, state.App{ID: credential.ManagedAppID}, "binding_revoked", credential.ManagedScope, "")
		}
	}
	return nil
}

// customerBucketHasData reports whether a bucket the customer must empty
// still holds objects or retained versions. Deletion revokes the app's compute
// bindings once the provider deletes the bucket; checking first keeps a
// non-empty bucket from being claimed at all (hunt #9). Owned buckets are
// emptied by the deletion itself and are not checked.
func (s *Service) customerBucketHasData(ctx context.Context, b state.ObjectBucket) (bool, error) {
	if b.State != "ready" {
		return false, nil
	}
	if owned, err := s.ownedBucketCleanupRequired(ctx, b); err != nil || owned {
		return false, err
	}
	backend, err := s.Host.ObjectStorage().Resolve(b.BackendID, b.BackendFingerprint)
	if err != nil {
		return false, objectstorage.ErrConfiguration
	}
	if err := s.inventoryRequestRecorder(b)(ctx); err != nil {
		return false, err
	}
	page, err := backend.Provider.ListObjects(ctx, b.PhysicalName, "", "", 1)
	if errors.Is(err, objectstorage.ErrNotFound) {
		return false, nil
	}
	if err != nil || len(page.Items) > 0 {
		return len(page.Items) > 0, err
	}
	versions, ok := backend.Provider.(objectstorage.ObjectVersionInventoryProvider)
	if !ok {
		return false, nil
	}
	if err := s.inventoryRequestRecorder(b)(ctx); err != nil {
		return false, err
	}
	retained, err := versions.ListObjectVersions(ctx, b.PhysicalName, "", 1)
	if errors.Is(err, objectstorage.ErrNotFound) || errors.Is(err, objectstorage.ErrUnsupported) {
		return false, nil
	}
	return len(retained.Items) > 0, err
}

func (s *Service) ListBucketObjects(w http.ResponseWriter, r *http.Request, acct state.Account) {
	b, _, provider, ok := s.loadBucket(w, r, acct, true)
	if !ok {
		return
	}
	if !s.AuthorizeBucketData(w, r, b, state.ObjectBucketPermissionRead) {
		return
	}
	prefix, cursor := r.URL.Query().Get("prefix"), r.URL.Query().Get("cursor")
	limit := int64(100)
	var err error
	if raw := r.URL.Query().Get("limit"); raw != "" {
		limit, err = strconv.ParseInt(raw, 10, 32)
	}
	if err != nil || limit < 1 || limit > 1000 || len(prefix) > 1024 || !utf8.ValidString(prefix) || len(cursor) > 8192 {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	if page, handled, err := s.listOverlayBucketObjects(r.Context(), b, provider, prefix, cursor, int32(limit)); handled {
		if err != nil {
			BucketProblem(w, err)
			return
		}
		httpkit.WriteJSON(w, 200, page)
		return
	}
	if err := s.CustomerObjectRequestRecorder(b)(r.Context()); err != nil {
		BucketProblem(w, err)
		return
	}
	page, err := provider.ListObjects(r.Context(), b.PhysicalName, prefix, cursor, int32(limit))
	if err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, 200, page)
}

func (s *Service) DeleteBucketObject(w http.ResponseWriter, r *http.Request, acct state.Account) {
	b, _, provider, ok := s.loadBucket(w, r, acct, true)
	if !ok {
		return
	}
	if !s.AuthorizeBucketData(w, r, b, state.ObjectBucketPermissionWrite) {
		return
	}
	key := r.URL.Query().Get("key")
	if err := (objectstorage.SignRequest{Method: "GET", Key: key}).Validate(1); err != nil {
		BucketProblem(w, err)
		return
	}
	if err := objectstorage.ValidateObjectDeleteRequest(r); err != nil {
		BucketProblem(w, err)
		return
	}
	id, err := controlDeletionID(r)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	w.Header().Set("X-Gregale-Delete-Id", id)
	j, err := s.DeleteMutableBucketObject(r.Context(), b, provider, key, "", id)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	if j.VersionID != "" {
		w.Header().Set("X-Amz-Version-Id", j.VersionID)
	}
	if j.DeleteMarker {
		w.Header().Set("X-Amz-Delete-Marker", "true")
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) SignBucketObject(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var req api.ObjectRecoverySignRequest
	if !decodeBucketRequest(w, r, &req) {
		return
	}
	if req.Recovery != nil && !req.ValidRecoveryRead() {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	handler := func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		s.issueSignedBucketObject(w, r, acct, objectstorage.SignRequest(req.ObjectSignRequest), req.Recovery)
	}
	if req.Method == http.MethodPut {
		s.Host.RequireScope(api.ScopesStorageWriteSurface...)(handler)(w, r, acct)
		return
	}
	s.Host.RequireScope(api.ScopesStorageReadSurface...)(handler)(w, r, acct)
}

func viewBucketAccessGrant(grant state.ObjectBucketAccessGrant) api.ObjectBucketAccessGrant {
	return api.ObjectBucketAccessGrant{
		KeyID: grant.APIKeyID, KeyLabel: grant.KeyLabel, KeyStatus: grant.KeyStatus,
		Permission: grant.Permission, CreatedAt: grant.CreatedAt, UpdatedAt: grant.UpdatedAt,
	}
}

func (s *Service) bucketAccessStore(w http.ResponseWriter, r *http.Request, acct state.Account) (state.ObjectBucket, state.ObjectBucketAccessStore, bool) {
	bucket, _, ok := s.loadBucketRecord(w, r, acct)
	if !ok {
		return state.ObjectBucket{}, nil, false
	}
	access, ok := s.Host.Store().(state.ObjectBucketAccessStore)
	if !ok {
		BucketProblem(w, objectstorage.ErrUnavailable)
		return state.ObjectBucket{}, nil, false
	}
	return bucket, access, true
}

func (s *Service) ListBucketAccessGrants(w http.ResponseWriter, r *http.Request, acct state.Account) {
	bucket, access, ok := s.bucketAccessStore(w, r, acct)
	if !ok {
		return
	}
	grants, err := access.ListObjectBucketAccessGrants(r.Context(), acct.ID, bucket.ID)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	items := make([]api.ObjectBucketAccessGrant, 0, len(grants))
	for _, grant := range grants {
		items = append(items, viewBucketAccessGrant(grant))
	}
	httpkit.WriteJSON(w, http.StatusOK, api.ObjectBucketAccessGrantList{Items: items})
}

func (s *Service) SetBucketAccessGrant(w http.ResponseWriter, r *http.Request, acct state.Account) {
	bucket, access, ok := s.bucketAccessStore(w, r, acct)
	if !ok {
		return
	}
	keyID := r.PathValue("key")
	if _, err := uuid.Parse(keyID); err != nil {
		BucketProblem(w, state.ErrNotFound)
		return
	}
	var req api.SetObjectBucketAccessGrantRequest
	if !decodeBucketRequest(w, r, &req) {
		return
	}
	key, err := s.objectGrantKey(r.Context(), acct.ID, keyID)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	if key.Status != string(state.APIKeyStatusActive) && key.Status != string(state.APIKeyStatusGrace) {
		BucketProblem(w, state.ErrConflict)
		return
	}
	valid := !httpkit.APIKeyCarriesScope(key, api.ScopeAdmin)
	switch req.Permission {
	case api.ObjectBucketPermissionRead:
		valid = valid && httpkit.APIKeyCarriesScope(key, api.ScopeStorageRead)
	case api.ObjectBucketPermissionWrite:
		valid = valid && httpkit.APIKeyCarriesScope(key, api.ScopeStorageWrite)
	case api.ObjectBucketPermissionReadWrite:
		valid = valid && httpkit.APIKeyCarriesScope(key, api.ScopeStorageRead) && httpkit.APIKeyCarriesScope(key, api.ScopeStorageWrite)
	default:
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	if !valid {
		BucketProblem(w, state.ErrConflict)
		return
	}
	grant, err := access.SetObjectBucketAccessGrant(r.Context(), acct.ID, bucket.ID, keyID, req.Permission)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	s.Host.EmitAudit(r.Context(), "object_storage.access_grant_set", &acct.ID, map[string]any{
		"app_id": bucket.AppID, "bucket_id": bucket.ID, "key_id": keyID, "permission": req.Permission,
	})
	httpkit.WriteJSON(w, http.StatusOK, viewBucketAccessGrant(grant))
}

func (s *Service) DeleteBucketAccessGrant(w http.ResponseWriter, r *http.Request, acct state.Account) {
	bucket, access, ok := s.bucketAccessStore(w, r, acct)
	if !ok {
		return
	}
	keyID := r.PathValue("key")
	if _, err := uuid.Parse(keyID); err != nil {
		BucketProblem(w, state.ErrNotFound)
		return
	}
	if err := access.DeleteObjectBucketAccessGrant(r.Context(), acct.ID, bucket.ID, keyID); err != nil {
		BucketProblem(w, err)
		return
	}
	s.emitRevocation(r.Context(), "object_storage.access_grant_deleted", acct.ID, map[string]any{
		"app_id": bucket.AppID, "bucket_id": bucket.ID, "key_id": keyID,
	})
	w.WriteHeader(http.StatusNoContent)
}

// liveBucketCount counts the buckets toward max_buckets_per_app, as the
// reservation does: every bucket not yet deleted.
func liveBucketCount(items []state.ObjectBucket) int {
	n := 0
	for _, b := range items {
		if b.State != "deleted" {
			n++
		}
	}
	return n
}
