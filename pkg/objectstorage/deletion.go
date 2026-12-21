package objectstorage

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// MutableObjectDeleter issues one ordinary or null-selector DELETE. A successful
// response is a receipt, never an instruction to refund capacity. Only
// ErrDeletionRejected proves that the dispatched attempt did not mutate.
type MutableObjectDeleter interface {
	DeleteMutableObject(context.Context, string, string, string) (MutableDeleteResult, error)
}
type MutableDeleteResult struct {
	ProviderVersionID string
	DeleteMarker      bool
}
type DeletionService struct {
	Store         state.ObjectDeletionStore
	Provider      Provider
	BeforeRequest func(context.Context) error
	Preflight     func(context.Context, state.ObjectBucket, state.ObjectDeletion) error
	// admissionWait overrides ObjectDeletionAdmissionWait in tests.
	admissionWait time.Duration
}

func (s DeletionService) before(ctx context.Context) error {
	if s.BeforeRequest != nil {
		return s.BeforeRequest(ctx)
	}
	return nil
}

// begin journals the deletion intent. While the bucket is only busy settling
// other admitted work, it retries with jittered backoff for up to
// ObjectDeletionAdmissionWait; every other refusal returns at once.
func (s DeletionService) begin(ctx context.Context, j state.ObjectDeletion, p api.ObjectStoragePolicy) (state.ObjectDeletion, bool, error) {
	deadline := time.Now().Add(cmp.Or(s.admissionWait, api.ObjectDeletionAdmissionWait))
	poll := api.ObjectDeletionAdmissionPoll
	for {
		j.Token = uuid.NewString()
		out, created, err := s.Store.BeginObjectDeletion(ctx, j, p)
		if !errors.Is(err, state.ErrObjectBucketBusy) || !time.Now().Add(poll).Before(deadline) {
			return out, created, err
		}
		timer := time.NewTimer(poll/2 + rand.N(poll/2+1))
		select {
		case <-ctx.Done():
			timer.Stop()
			return out, created, err
		case <-timer.C:
		}
		poll = min(2*poll, api.ObjectDeletionAdmissionMaxPoll)
	}
}
func (s DeletionService) Start(ctx context.Context, b state.ObjectBucket, key, selector, id string, p api.ObjectStoragePolicy) (state.ObjectDeletion, error) {
	return s.StartRequest(ctx, b, api.ObjectDeletionRequest{ID: id, Key: key, VersionID: selector}, p)
}

func (s DeletionService) StartRequest(ctx context.Context, b state.ObjectBucket, req api.ObjectDeletionRequest, p api.ObjectStoragePolicy) (state.ObjectDeletion, error) {
	if expected := req.ExpectedCurrentVersionID; expected != "" {
		if req.VersionID != "" || expected != api.ObjectDeletionExpectAbsent && (expected == "null" || !state.ValidObjectVersionID(expected)) {
			return state.ObjectDeletion{}, ErrInvalid
		}
		if provider, ok := s.Provider.(*S3); !ok || provider.unversioned {
			return state.ObjectDeletion{}, ErrUnsupported
		}
	}
	return s.start(ctx, b, req, nil, p)
}

func (s DeletionService) start(ctx context.Context, b state.ObjectBucket, req api.ObjectDeletionRequest, binding *state.ObjectLifecycleDeletionBinding, p api.ObjectStoragePolicy) (state.ObjectDeletion, error) {
	key, selector, id := req.Key, req.VersionID, req.ID
	if !ValidKey(key) || selector != "" && !state.ValidObjectVersionID(selector) {
		return state.ObjectDeletion{}, ErrInvalid
	}
	if v, e := uuid.Parse(id); e != nil || v.String() != id {
		return state.ObjectDeletion{}, ErrInvalid
	}
	if s.Store == nil || s.Provider == nil {
		return state.ObjectDeletion{}, ErrUnsupported
	}
	if selector == "null" {
		if _, ok := s.Provider.(MutableObjectDeleter); !ok {
			return state.ObjectDeletion{}, ErrUnsupported
		}
	}
	if selector != "" && selector != "null" {
		if _, ok := s.Provider.(ObjectVersionDeleter); !ok {
			return state.ObjectDeletion{}, ErrUnsupported
		}
	}
	if p, native := s.Provider.(*GCS); native && selector == "" {
		if err := s.observeGCSDeletionVersioning(ctx, b, p); err != nil {
			return state.ObjectDeletion{}, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, api.ObjectDeletionOperationTimeout)
	defer cancel()
	j, created, e := s.begin(ctx, state.ObjectDeletion{ObjectDeletion: api.ObjectDeletion{ID: id, BucketID: b.ID, Key: key, Selector: selector}, AccountID: b.AccountID, AppID: b.AppID, Lifecycle: binding, ExpectedCurrentVersionID: req.ExpectedCurrentVersionID, NativeGCS: isGCSProvider(s.Provider)}, p)
	if e != nil || !created {
		return j, e
	}
	return s.prepareAndDispatch(ctx, b, j)
}

// prepareAndDispatch binds a prepared journal's baseline and dispatches it.
// Recovery re-enters here for guarded journals deferred by a transient
// head-check error; nothing has reached the provider before dispatch.
func (s DeletionService) prepareAndDispatch(ctx context.Context, b state.ObjectBucket, j state.ObjectDeletion) (state.ObjectDeletion, error) {
	baseline, status, e := s.prepare(ctx, b, j)
	if e != nil {
		return s.failPreparation(ctx, j, e)
	}
	if s.Preflight != nil {
		if e = s.Preflight(ctx, b, j); e != nil {
			return s.failPreparation(ctx, j, e)
		}
	}
	if j.ProtectionRequired {
		if e = s.lifecycleProtectionClear(ctx, b, j); e != nil {
			return s.failPreparation(ctx, j, e)
		}
	}
	// Metrics must commit before dispatch; a recording failure cannot mutate.
	if e = s.before(ctx); e != nil {
		return s.failPreparation(ctx, j, e)
	}
	if j.ProtectionRequired {
		if store, ok := s.Store.(state.ObjectProtectedLifecycleDeletionStore); ok {
			j, e = store.DispatchObjectProtectedLifecycleDeletion(ctx, j.ID, j.Token, status, baseline)
		} else {
			return s.failPreparation(ctx, j, ErrUnsupported)
		}
	} else {
		j, e = s.Store.DispatchObjectDeletion(ctx, j.ID, j.Token, status, baseline)
	}
	if e != nil {
		if j.Lifecycle != nil && j.State == "prepared" {
			return s.failPreparation(ctx, j, e)
		}
		return j, e
	}
	return s.execute(ctx, b, j, false)
}

func (s DeletionService) execute(ctx context.Context, b state.ObjectBucket, j state.ObjectDeletion, recovery bool) (state.ObjectDeletion, error) {
	var receipt MutableDeleteResult
	var e error
	if j.TargetProviderVersionID != "" {
		provider, ok := s.Provider.(ObjectVersionDeleter)
		if !ok || !validNativeVersionID(j.TargetProviderVersionID) || j.TargetProviderVersionID == "null" {
			return s.deferAttempt(ctx, j, ErrUnsupported)
		}
		var out VersionDeleteResult
		out, e = provider.DeleteObjectVersion(ctx, b.PhysicalName, j.Key, j.TargetProviderVersionID)
		receipt = MutableDeleteResult{ProviderVersionID: j.TargetProviderVersionID, DeleteMarker: out.DeleteMarker}
	} else if nativeGCSDeletion(j) {
		provider, ok := s.Provider.(*GCS)
		if !ok {
			return s.deferAttempt(ctx, j, ErrConfiguration)
		}
		e = provider.deleteCapturedCurrent(ctx, b.PhysicalName, j.Key, j.Baseline)
	} else if provider, ok := s.Provider.(MutableObjectDeleter); ok {
		receipt, e = provider.DeleteMutableObject(ctx, b.PhysicalName, j.Key, j.Selector)
	} else {
		e = s.Provider.DeleteObject(ctx, b.PhysicalName, j.Key)
	}
	if e == nil && !validMutableDeleteReceipt(j, receipt) {
		e = ErrUnavailable
	}
	if e != nil {
		// Rejection of a recovery request says nothing about the original
		// dispatched attempt, which could still be executing at the provider.
		if errors.Is(e, ErrDeletionRejected) && !recovery {
			return s.fail(ctx, j, "provider_rejected", e)
		}
		return s.deferAttempt(ctx, j, e)
	}
	if j.ProtectionRequired {
		absent, err := s.lifecycleTargetAbsent(ctx, b, j)
		if err != nil || !absent {
			if err == nil {
				err = ErrUnavailable
			}
			return s.deferAttempt(ctx, j, err)
		}
		j.DeletionVerified = true
		receipt.DeleteMarker = *j.Lifecycle.ExpectedDeleteMarker
	}
	return s.finish(ctx, j, receipt)
}

func validMutableDeleteReceipt(j state.ObjectDeletion, r MutableDeleteResult) bool {
	if nativeGCSDeletion(j) {
		return j.Selector == "" && !r.DeleteMarker && r.ProviderVersionID == ""
	}
	if j.TargetProviderVersionID != "" {
		return r.ProviderVersionID == j.TargetProviderVersionID
	}
	if j.Selector == "null" {
		return r.ProviderVersionID == "null"
	}
	switch j.ProviderStatus {
	case "Enabled":
		return r.DeleteMarker && validNativeVersionID(r.ProviderVersionID) && r.ProviderVersionID != "null" && !slices.Contains(j.Baseline, deletionVersionHash(r.ProviderVersionID))
	case "Suspended":
		return r.DeleteMarker && r.ProviderVersionID == "null"
	case "":
		return !r.DeleteMarker && r.ProviderVersionID == ""
	default:
		return false
	}
}
func (s DeletionService) prepare(ctx context.Context, b state.ObjectBucket, j state.ObjectDeletion) ([]string, string, error) {
	if j.Selector != "" && j.Selector != "null" {
		if !validNativeVersionID(j.TargetProviderVersionID) || j.TargetProviderVersionID == "null" {
			return nil, "", ErrUnavailable
		}
		return []string{}, "", nil
	}
	status := j.ProviderStatus
	if nativeGCSDeletion(j) {
		return s.prepareGCSDeletion(ctx, b, j)
	}
	if p, ok := s.Provider.(BucketVersioningProvider); ok {
		if e := s.before(ctx); e != nil {
			return nil, status, e
		}
		v, e := p.GetBucketVersioning(ctx, b.PhysicalName)
		if e != nil && j.ExpectedCurrentVersionID != "" && retryableGuardError(e) {
			// A failed provider call can heal; a guarded deletion defers
			// rather than failing for good (metering refusals stay above).
			return nil, status, deletionPreparationPending{e}
		}
		if e != nil {
			return nil, status, e
		}
		if v.MFADelete == "Enabled" {
			return nil, status, ErrUnsupported
		}
		if v.Status != status {
			return nil, status, ErrConflict
		}
	}
	if status != "" {
		if _, ok := s.Provider.(MutableObjectDeleter); !ok {
			return nil, status, ErrUnsupported
		}
	}
	if status != "Enabled" || j.Selector != "" {
		return []string{}, status, nil
	}
	// Every owned deletion is fenced by this intent, so continuation identities
	// cannot disappear while preparation binds the complete prior history.
	entries, e := s.history(ctx, b, j.Key, api.ObjectDeletionHistoryPages)
	if e != nil {
		// Only a failed provider call can heal on retry; a structurally
		// unusable history, a metering refusal or a missing capability cannot.
		var listing deletionListingError
		if j.ExpectedCurrentVersionID != "" && errors.As(e, &listing) && retryableGuardError(listing.cause) {
			return nil, status, deletionPreparationPending{e}
		}
		return nil, status, e
	}
	if j.ExpectedCurrentVersionID != "" {
		if err := s.verifyExpectedDeletionHead(ctx, b, j, entries); errors.Is(err, ErrConflict) {
			return nil, status, fmt.Errorf("%w: %w", errDeletionPreconditionFailed, err)
		} else if err != nil && retryableGuardError(err) {
			// A listing race or store hiccup is not a precondition verdict.
			return nil, status, deletionPreparationPending{err}
		} else if err != nil {
			return nil, status, err
		}
	}
	baseline := []string{}
	for _, v := range entries {
		baseline = append(baseline, deletionVersionHash(v.ProviderVersionID))
	}
	return baseline, status, nil
}

// The journal fences writes to this key before history is read and until
// the deletion settles. The expected public version resolves only on this key.
func (s DeletionService) verifyExpectedDeletionHead(ctx context.Context, b state.ObjectBucket, j state.ObjectDeletion, entries []ListedObjectVersion) error {
	if j.ExpectedCurrentVersionID == api.ObjectDeletionExpectAbsent {
		// Absent means no current version: noncurrent history and a latest
		// delete marker leave the key without one.
		latest := 0
		for _, entry := range entries {
			if !entry.IsLatest {
				continue
			}
			if latest++; latest > 1 {
				return ErrUnavailable
			}
			if !entry.DeleteMarker {
				return ErrConflict
			}
		}
		return nil
	}
	refs, ok := s.Store.(state.ObjectVersionReferenceStore)
	if !ok {
		return ErrUnsupported
	}
	expected, err := refs.ResolveObjectVersion(ctx, b.AccountID, b.ID, j.Key, j.ExpectedCurrentVersionID)
	if errors.Is(err, state.ErrNotFound) {
		// An unknown expected version cannot be current: report the failed
		// precondition, never that the key is absent.
		return ErrConflict
	}
	if err != nil {
		return err
	}
	var current string
	for _, entry := range entries {
		if entry.IsLatest {
			if current != "" {
				return ErrUnavailable
			}
			current = entry.ProviderVersionID
		}
	}
	if current == "" || current != expected {
		return ErrConflict
	}
	return nil
}

func deletionVersionHash(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}
func (s DeletionService) history(ctx context.Context, b state.ObjectBucket, key string, pages int) ([]ListedObjectVersion, error) {
	p, ok := s.Provider.(ObjectVersionLister)
	if !ok {
		return nil, ErrUnsupported
	}
	request := ObjectVersionListRequest{Prefix: key, Limit: api.MaxObjectS3ListItems}
	out := []ListedObjectVersion{}
	identities := map[string]bool{}
	cursors := map[string]bool{}
	for range pages {
		// Metering and budget refusals are verdicts, not provider failures:
		// they fail the deletion rather than defer it.
		if e := s.before(ctx); e != nil {
			return nil, e
		}
		page, e := p.ListObjectVersionPage(ctx, b.PhysicalName, request)
		if e != nil {
			return nil, deletionListingError{e}
		}
		if len(page.Items) > api.MaxObjectS3ListItems || len(page.CommonPrefixes) != 0 {
			return nil, ErrUnavailable
		}
		for _, v := range page.Items {
			if !ValidKey(v.Key) || !validNativeVersionID(v.ProviderVersionID) {
				return nil, ErrUnavailable
			}
			if v.Key != key {
				continue
			}
			hash := deletionVersionHash(v.ProviderVersionID)
			if identities[hash] {
				return nil, ErrUnavailable
			}
			identities[hash] = true
			out = append(out, v)
			if len(out) > api.ObjectDeletionHistoryVersions {
				return nil, ErrUnavailable
			}
		}
		if page.NextKeyMarker == "" || page.NextKeyMarker > key {
			return out, nil
		}
		cursor := page.NextKeyMarker + "\x00" + page.NextProviderVersionMarker
		if cursors[cursor] || page.NextKeyMarker != key || page.NextProviderVersionMarker == "" {
			return nil, ErrUnavailable
		}
		cursors[cursor] = true
		request.KeyMarker = page.NextKeyMarker
		request.ProviderVersionMarker = page.NextProviderVersionMarker
	}
	return nil, ErrUnavailable
}
func (s DeletionService) finish(ctx context.Context, j state.ObjectDeletion, r MutableDeleteResult) (state.ObjectDeletion, error) {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ObjectDeletionRetry)
	defer cancel()
	j.State = "completed"
	j.LastErrorCode = ""
	j.ProviderVersionID = r.ProviderVersionID
	j.DeleteMarker = r.DeleteMarker
	if j.Selector != "" {
		j.VersionID = j.Selector
	}
	return s.Store.FinishObjectDeletion(finish, j)
}
func (s DeletionService) failPreparation(ctx context.Context, j state.ObjectDeletion, cause error) (state.ObjectDeletion, error) {
	if j.ProtectionRequired && errors.Is(cause, ErrObjectProtected) {
		var blocked *lifecycleProtectionBlocked
		if errors.As(cause, &blocked) {
			j.ProtectionDeferral = blocked.deferral
		}
		return s.fail(ctx, j, "object_protected", cause)
	}
	if errors.Is(cause, errDeletionPreconditionFailed) {
		return s.fail(ctx, j, "precondition_failed", cause)
	}
	var pending deletionPreparationPending
	if errors.As(cause, &pending) {
		return s.deferAttempt(ctx, j, pending.cause)
	}
	return s.fail(ctx, j, "preparation_failed", cause)
}

// errDeletionPreconditionFailed marks a guarded deletion whose expected
// current version did not match; it fails as precondition_failed.
var errDeletionPreconditionFailed = errors.New("object deletion: expected current version does not match")

// deletionPreparationPending defers a guarded deletion whose head check could
// not reach a verdict. Recovery re-runs preparation within
// api.ObjectDeletionPreparationRetryWindow.
type deletionPreparationPending struct{ cause error }

func (e deletionPreparationPending) Error() string { return e.cause.Error() }
func (e deletionPreparationPending) Unwrap() error { return e.cause }

// deletionListingError marks a failed provider call while reading history,
// as opposed to a history the deletion cannot use or a metering refusal.
type deletionListingError struct{ cause error }

func (e deletionListingError) Error() string { return e.cause.Error() }
func (e deletionListingError) Unwrap() error { return e.cause }

// retryableGuardError reports whether a guarded head check may succeed later.
// Missing capabilities and invalid configuration never do.
func retryableGuardError(err error) bool {
	return !errors.Is(err, ErrUnsupported) && !errors.Is(err, ErrConfiguration) && !errors.Is(err, ErrInvalid)
}
func (s DeletionService) fail(ctx context.Context, j state.ObjectDeletion, code string, cause error) (state.ObjectDeletion, error) {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ObjectDeletionRetry)
	defer cancel()
	j.State = "failed"
	j.LastErrorCode = code
	out, e := s.Store.FinishObjectDeletion(finish, j)
	if e != nil {
		return out, e
	}
	return out, cause
}
func (s DeletionService) deferAttempt(ctx context.Context, j state.ObjectDeletion, cause error) (state.ObjectDeletion, error) {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ObjectDeletionRetry)
	defer cancel()
	code := "provider_uncertain"
	if errors.Is(cause, ErrConfiguration) {
		code = "configuration"
	}
	if e := s.Store.RetryObjectDeletion(finish, j.ID, j.Token, code); e != nil {
		return j, e
	}
	out, e := s.Store.GetObjectDeletion(finish, j.AccountID, j.BucketID, j.ID)
	if e != nil {
		return j, e
	}
	return out, cause
}

// Recovery may re-dispatch an immutable selected version or the captured GCS
// current-generation condition. S3 mutable
// deletion requires a unique marker proof; absence and expiry are insufficient.
func (s DeletionService) Recover(ctx context.Context, b state.ObjectBucket, id string) (state.ObjectDeletion, error) {
	if s.Store == nil {
		return state.ObjectDeletion{}, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, api.ObjectDeletionOperationTimeout)
	defer cancel()
	if _, e := s.Store.GetObjectDeletion(ctx, b.AccountID, b.ID, id); e != nil {
		return state.ObjectDeletion{}, e
	}
	j, e := s.Store.ClaimObjectDeletion(ctx, id, uuid.NewString())
	if e != nil {
		return j, e
	}
	if guardedPreparationDeferred(j) {
		if s.Provider == nil {
			return s.deferAttempt(ctx, j, ErrConfiguration)
		}
		return s.prepareAndDispatch(ctx, b, j)
	}
	if j.State == "prepared" {
		j.State = "failed"
		j.LastErrorCode = "preparation_expired"
		return s.Store.FinishObjectDeletion(ctx, j)
	}
	if s.Provider == nil {
		return s.deferAttempt(ctx, j, ErrConfiguration)
	}
	if j.ProtectionRequired {
		return s.recoverProtectedLifecycle(ctx, b, j)
	}
	if j.TargetProviderVersionID != "" {
		if e = s.before(ctx); e != nil {
			return s.deferAttempt(ctx, j, e)
		}
		return s.execute(ctx, b, j, true)
	}
	if nativeGCSDeletion(j) {
		if e = s.before(ctx); e != nil {
			return s.deferAttempt(ctx, j, e)
		}
		return s.execute(ctx, b, j, true)
	}
	if j.Selector != "" || j.ProviderStatus != "Enabled" {
		return s.deferAttempt(ctx, j, ErrUnavailable)
	}
	versions, e := s.history(ctx, b, j.Key, api.ObjectDeletionHistoryPages)
	if e != nil {
		return s.deferAttempt(ctx, j, e)
	}
	var proof *ListedObjectVersion
	for i := range versions {
		v := &versions[i]
		if v.DeleteMarker && v.ProviderVersionID != "null" && !slices.Contains(j.Baseline, deletionVersionHash(v.ProviderVersionID)) {
			if proof != nil {
				return s.deferAttempt(ctx, j, ErrUnavailable)
			}
			proof = v
		}
	}
	if proof == nil {
		return s.deferAttempt(ctx, j, ErrUnavailable)
	}
	return s.finish(ctx, j, MutableDeleteResult{ProviderVersionID: proof.ProviderVersionID, DeleteMarker: true})
}

// guardedPreparationDeferred reports whether a prepared guarded deletion was
// deferred by a transient check and may still be prepared again. A replica
// without a provider defers it again ("configuration") instead of expiring it.
func guardedPreparationDeferred(j state.ObjectDeletion) bool {
	return j.State == "prepared" && j.ExpectedCurrentVersionID != "" &&
		(j.LastErrorCode == "provider_uncertain" || j.LastErrorCode == "configuration") &&
		j.Lifecycle == nil && !j.ProtectionRequired &&
		time.Since(j.CreatedAt) < api.ObjectDeletionPreparationRetryWindow
}
