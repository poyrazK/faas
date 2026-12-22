package object

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type multipartRepairLister struct {
	objectstorage.Provider
	list func(context.Context, string, objectstorage.ObjectVersionListRequest) (objectstorage.ObjectVersionListPage, error)
}

func (p multipartRepairLister) ListObjectVersionPage(ctx context.Context, bucket string, req objectstorage.ObjectVersionListRequest) (objectstorage.ObjectVersionListPage, error) {
	return p.list(ctx, bucket, req)
}

func TestMultipartRepairDestinationGuardBeforeDispatch(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	st := state.NewPgStore(pool)
	service, host, account, app, bucket := newStorageControlFixture(t, st, "http://127.0.0.1:1")
	policy := host.registry.Accounting
	policy.MaxMonthlyRequests = 1000
	checksumPolicy := objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}
	digest := sha256.Sum256(make([]byte, 30))
	partChecksum := base64.StdEncoding.EncodeToString(digest[:])
	checksum, err := objectchecksum.Build(checksumPolicy, []objectchecksum.Part{{Number: 1, Size: 30, Value: partChecksum}})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		key, expected, current string
		marker, rejected       bool
		noncurrent, unlisted   bool
		unavailable            bool
	}{
		{key: "data", current: "competing-version", rejected: true},
		{key: "marker", current: "delete-marker", marker: true},
		{key: "empty"},
		// A non-latest first entry is an inconsistent listing: retry.
		{key: "history", current: "old-version", noncurrent: true, unavailable: true},
		{key: "unlisted", unlisted: true, rejected: true},
		{key: "damaged", expected: "damaged-version", current: "damaged-version"},
		{key: "newer", expected: "damaged-version", current: "same-etag-different-version", rejected: true},
		{key: "deleted", expected: "damaged-version", current: "delete-marker", marker: true, rejected: true},
		{key: "missing", expected: "damaged-version", rejected: true},
	} {
		t.Run(test.key, func(t *testing.T) {
			ctx := t.Context()
			conditions := api.ObjectWriteConditions{IfNoneMatch: "*"}
			if test.expected != "" {
				conditions = api.ObjectWriteConditions{IfMatch: `"stored-etag"`}
			}
			u, err := st.ReserveAdmittedObjectMultipartUpload(ctx, state.ObjectMultipartUpload{
				ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, BucketID: bucket.ID,
				Key: test.key, SizeBytes: 30, PartSizeBytes: 30, PartCount: 1, ExpiresAt: time.Now().Add(time.Hour),
				Metadata: state.ObjectMultipartMetadata{IfMatch: conditions.IfMatch, IfNoneMatch: conditions.IfNoneMatch},
				Checksum: objectchecksum.Snapshot{Digest: objectchecksum.Digest{Policy: checksumPolicy}},
			}, 10, policy)
			if err != nil {
				t.Fatal(err)
			}
			u, err = st.ClaimObjectMultipartUpload(ctx, account.ID, app.ID, bucket.ID, u.ID, uuid.NewString(), state.ObjectMultipartInitiating, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.ActivateObjectMultipartUpload(ctx, u.ID, u.LeaseToken, "native-upload"); err != nil {
				t.Fatal(err)
			}
			u, err = st.GetObjectMultipartUpload(ctx, account.ID, app.ID, bucket.ID, u.ID)
			if err != nil {
				t.Fatal(err)
			}
			u.CompletionConditions = conditions
			// The control API reads the fixed session's part proof from the
			// provider before preparing completion.
			u.Checksum = checksum
			u, err = st.PrepareObjectMultipartCompletion(ctx, u, uuid.NewString(), 30,
				[]api.ObjectMultipartCompletedPart{{PartNumber: 1, ETag: `"first"`, ChecksumSHA256: partChecksum}}, policy)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, "INSERT INTO object_replication_multipart_guards(upload_id,expected_native_version_id) VALUES($1,NULLIF($2,''))", u.ID, test.expected); err != nil {
				t.Fatal(err)
			}
			if err := st.DispatchObjectMultipartCompletion(ctx, u); err == nil {
				t.Fatal("the legacy dispatch path bypassed destination verification")
			}

			provider := multipartRepairLister{list: func(ctx context.Context, physical string, req objectstorage.ObjectVersionListRequest) (objectstorage.ObjectVersionListPage, error) {
				current, err := st.GetObjectMultipartUpload(ctx, account.ID, app.ID, bucket.ID, u.ID)
				if err != nil || current.CompletionDispatched || current.LeaseToken != u.LeaseToken ||
					physical != bucket.PhysicalName || req.Prefix != u.Key || req.Limit != 1 {
					t.Fatalf("destination was checked outside the guarded completion: %+v, %+v, %v", current, req, err)
				}
				page := objectstorage.ObjectVersionListPage{}
				if test.current != "" {
					page.Items = []objectstorage.ListedObjectVersion{{
						Object: objectstorage.Object{Key: u.Key, ETag: `"stored-etag"`}, ProviderVersionID: test.current,
						IsLatest: !test.noncurrent, DeleteMarker: test.marker,
					}}
				}
				return page, nil
			}}
			var backend objectstorage.Provider = provider
			if test.unlisted {
				backend = provider.Provider
			}
			dispatchErr := service.dispatchMultipartResult(ctx, st, st, bucket, u, backend)
			got, err := st.GetObjectMultipartUpload(ctx, account.ID, app.ID, bucket.ID, u.ID)
			if err != nil {
				t.Fatal(err)
			}
			if test.rejected {
				want, code := objectstorage.ErrPreconditionFailed, "precondition_failed"
				if test.unlisted {
					// A backend that cannot list versions never can: reject
					// at once instead of retrying until the upload expires.
					want, code = objectstorage.ErrUnsupported, "completion_unsupported"
				}
				if !errors.Is(dispatchErr, want) || got.CompletionDispatched ||
					got.State != state.ObjectMultipartAborting || got.CompletionErrorCode != code {
					t.Fatalf("a competing version did not reject completion before dispatch: %+v, %v", got, dispatchErr)
				}
				return
			}
			if test.unavailable {
				if !errors.Is(dispatchErr, objectstorage.ErrUnavailable) || got.CompletionDispatched || got.State == state.ObjectMultipartAborting {
					t.Fatalf("an inconsistent listing did not defer the repair: %+v, %v", got, dispatchErr)
				}
				return
			}
			if dispatchErr != nil || !got.CompletionDispatched {
				t.Fatalf("expected destination did not allow guarded completion: %+v, %v", got, dispatchErr)
			}
		})
	}
}

func TestRepairWithoutResultCompletionRejectsTerminally(t *testing.T) {
	if code := objectstorage.MultipartCompletionFailureCode(errRepairNeedsResultCompletion); code != "completion_unsupported" {
		t.Fatalf("guarded repair on a plain backend must reject terminally, got code %q", code)
	}
	if !errors.Is(errRepairNeedsResultCompletion, objectstorage.ErrUnsupported) {
		t.Fatal("rejection lost its unsupported cause")
	}
	if errors.Is(errRepairNeedsResultCompletion, objectstorage.ErrPreconditionFailed) {
		t.Fatal("a missing backend capability must not read as a destination precondition")
	}
	if !errors.Is(objectstorage.MultipartCompletionFailure("completion_unsupported"), objectstorage.ErrUnsupported) {
		t.Fatal("the persisted code does not map back to an unsupported failure")
	}
}
