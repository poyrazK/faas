package s3replication

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/s3replication/qualificationdb"
)

const qualificationMultipartSize = singlePutLimit + (1 << 20)

type qualificationObject struct {
	Version
	Key    string
	Size   int64
	Proof  Proof
	Target Version
}

type qualificationWork struct {
	State, Code, TargetVersion, Upload, DeleteReceipt string
	EnqueuedAt                                        time.Time
	FinishedAt                                        *time.Time
}

func (r *qualificationRun) preflight(ctx context.Context, e *QualificationEvidence) error {
	if err := r.Placement.CheckVersioning(ctx, r.policy); err != nil {
		return err
	}
	backends, err := qualificationdb.New().QualificationBackends(ctx, r.Store.Pool, qualificationdb.QualificationBackendsParams{
		SourceID: r.policy.SourceBucket, TargetID: r.policy.TargetBucket, App: r.policy.App,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("qualification needs two unassigned private buckets on distinct backends in the same app and scope")
	}
	if err != nil {
		return err
	}
	e.Source = QualificationBackend{ID: backends.SourceBackend, Fingerprint: backends.SourceFingerprint}
	e.Target = QualificationBackend{ID: backends.TargetBackend, Fingerprint: backends.TargetFingerprint}
	if !validQualificationBackend(e.Source) || !validQualificationBackend(e.Target) || e.Source.Fingerprint == e.Target.Fingerprint {
		return errors.New("the bucket records do not identify a distinct backend pair")
	}
	for _, bucket := range []string{r.policy.SourceBucket, r.policy.TargetBucket} {
		page, err := r.Placement.Client.ListObjectBucketVersions(ctx, r.policy.App, bucket, api.ObjectVersionListRequest{Limit: 1})
		if err != nil {
			return err
		}
		if len(page.Items) != 0 || len(page.CommonPrefixes) != 0 || page.NextKeyMarker != "" || page.NextVersionIDMarker != "" {
			return errors.New("qualification buckets must start empty, including retained versions and markers")
		}
	}
	catalog, err := r.Placement.Client.ListObjectBuckets(ctx, r.policy.App)
	if err != nil {
		return err
	}
	if !catalog.Enabled || catalog.MaxUploadBytes < qualificationMultipartSize || catalog.MaxSinglePutBytes <= 0 {
		return errors.New("qualification needs a 65 MiB object and an advertised signed PUT limit")
	}
	if _, _, ok := objectmultipart.PlanLayout(qualificationMultipartSize, catalog.MaxPartBytes); !ok {
		return fmt.Errorf("qualification cannot fit the 65 MiB fixture into multipart uploads with a %d byte part limit", catalog.MaxPartBytes)
	}
	if !hasGuardedMultipart(catalog, r.policy.TargetBucket) {
		return errors.New("qualification target does not advertise conditional SHA-256 multipart uploads")
	}
	if !slices.ContainsFunc(catalog.Items, func(bucket api.ObjectBucket) bool {
		return bucket.ID == r.policy.SourceBucket && bucket.State == "ready" && bucket.SignedPutChecksumSHA256
	}) {
		return errors.New("qualification source does not advertise signed PUTs with SHA-256 checksums for the small fixtures")
	}
	if catalog.MaxSinglePutBytes < qualificationMultipartSize && !hasGuardedMultipart(catalog, r.policy.SourceBucket) {
		return errors.New("qualification source needs conditional SHA-256 multipart uploads when its signed PUT limit is below 65 MiB")
	}
	r.sourcePutLimit = catalog.MaxSinglePutBytes
	return nil
}

func (r qualificationRun) checkEnrolledBackends(ctx context.Context, e QualificationEvidence) error {
	backends, err := qualificationdb.New().QualificationEnrolledBackends(ctx, r.Store.Pool, r.policy.ID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err != nil ||
		(QualificationBackend{ID: backends.SourceBackend, Fingerprint: backends.SourceFingerprint}) != e.Source ||
		(QualificationBackend{ID: backends.TargetBackend, Fingerprint: backends.TargetFingerprint}) != e.Target {
		return errors.New("qualification policy placements changed after preflight")
	}
	return nil
}

func (r qualificationRun) put(ctx context.Context, key, priorETag string, data io.Reader) (qualificationObject, error) {
	return r.putOn(ctx, r.policy.SourceBucket, key, priorETag, data)
}

func (r qualificationRun) putOn(ctx context.Context, bucket, key, priorETag string, data io.Reader) (qualificationObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	file, err := os.CreateTemp(r.Placement.ScratchDir, ".gregale-qualification-*")
	if err != nil {
		return qualificationObject{}, err
	}
	defer os.Remove(file.Name()) //nolint:errcheck
	defer file.Close()           //nolint:errcheck
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(data, qualificationMultipartSize+1))
	if err != nil {
		return qualificationObject{}, err
	}
	if size > qualificationMultipartSize {
		return qualificationObject{}, errors.New("qualification payload exceeds the probe size")
	}
	obj := qualificationObject{Key: key, Size: size, Proof: Proof{
		ObjectHTTPMetadata: api.ObjectHTTPMetadata{ContentType: "application/octet-stream",
			CacheControl: "private, max-age=60", ContentLanguage: "en"},
		UserMetadata: map[string]string{"purpose": "replication-qualification"},
		Tags:         map[string]string{"probe": "replication"},
		SHA256:       base64.StdEncoding.EncodeToString(hash.Sum(nil)),
	}}
	policy := r.policy
	policy.TargetBucket = bucket
	work := Work{Policy: policy, Key: key, Size: size, Proof: obj.Proof, Prior: Head{TargetETag: priorETag}}
	multipart := r.sourcePutLimit > 0 && size > r.sourcePutLimit
	if bucket == r.policy.TargetBucket {
		limit, err := r.Placement.SinglePutLimit(ctx, policy)
		if err != nil {
			return obj, err
		}
		multipart = size > limit
	}
	if multipart {
		obj.Version, err = r.putMultipart(ctx, work, file)
		return obj, err
	}
	prepared, err := r.Placement.prepare(ctx, work, obj.Proof, file, priorETag)
	if err != nil {
		return obj, err
	}
	if err := prepared.Send(ctx); err != nil {
		return obj, err
	}
	err = waitQualification(ctx, func() (bool, error) {
		row, err := qualificationdb.New().QualificationSourceWrite(ctx, r.Store.Pool, qualificationdb.QualificationSourceWriteParams{
			UploadID: prepared.ID, BucketID: bucket, ObjectKey: key, SizeBytes: size,
		})
		if err != nil {
			return false, err
		}
		if row.WritePhase != "settled" {
			return false, nil
		}
		if row.Status != "completed" || !immutableID(row.VersionID) || !validETag(row.Etag) {
			return false, errors.New("qualification PUT did not settle with a verified immutable version")
		}
		obj.ID, obj.ETag = row.VersionID, row.Etag
		return true, nil
	})
	return obj, err
}

// putMultipart uses the same guarded multipart capabilities as the replica.
// Settlement of source fixtures publishes the live capture event.
func (r qualificationRun) putMultipart(ctx context.Context, work Work, file io.ReaderAt) (Version, error) {
	upload, err := r.Placement.BeginMultipart(ctx, work, work.Proof)
	if err != nil {
		return Version{}, err
	}
	work.UploadID = upload.ID
	work.Multipart = &MultipartCheckpoint{PartSize: upload.PartSizeBytes}
	upload, err = r.waitMultipartState(ctx, work, upload, "active")
	if err != nil {
		return Version{}, err
	}

	parts := make([]api.ObjectMultipartCompletedPart, 0, upload.PartCount)
	for number := int32(1); number <= upload.PartCount; number++ {
		offset, size := multipartPartRange(work, number)
		digest, err := partDigest(ctx, file, offset, size)
		if err != nil {
			return Version{}, err
		}
		part, err := r.Placement.SendPart(ctx, work, number, io.NewSectionReader(file, offset, size), size, digest)
		if err != nil {
			return Version{}, err
		}
		parts = append(parts, api.ObjectMultipartCompletedPart{PartNumber: number, ETag: part.ETag, ChecksumSHA256: part.SHA256})
	}
	done, completeErr := r.Placement.CompleteMultipart(ctx, work, parts)
	if completeErr != nil {
		// Completion could have settled before the response was lost.
		done, err = r.Placement.GetMultipart(ctx, work)
		if err != nil {
			return Version{}, errors.Join(completeErr, err)
		}
	}
	done, err = r.waitMultipartState(ctx, work, done, "completed")
	if err != nil {
		return Version{}, errors.Join(completeErr, err)
	}
	if !immutableID(done.VersionID) || !validETag(done.ETag) {
		return Version{}, errors.New("qualification multipart upload did not settle with an immutable version")
	}
	return Version{ID: done.VersionID, ETag: done.ETag}, nil
}

func (r qualificationRun) waitMultipartState(ctx context.Context, work Work, upload api.ObjectMultipartUpload, wanted string) (api.ObjectMultipartUpload, error) {
	err := waitQualification(ctx, func() (bool, error) {
		if !matchesMultipart(work, upload) || upload.CompletionErrorCode != "" {
			return false, errors.New("qualification multipart session does not match the admitted fixture")
		}
		if upload.State == wanted {
			return true, nil
		}
		if !(wanted == "active" && upload.State == "initiating" ||
			wanted == "completed" && (upload.State == "completing" || upload.State == "completing_conditional")) {
			return false, fmt.Errorf("qualification multipart session reached %s while waiting for %s", upload.State, wanted)
		}
		var err error
		upload, err = r.Placement.GetMultipart(ctx, work)
		return false, err
	})
	return upload, err
}

func (r qualificationRun) readWork(ctx context.Context, key, sourceVersion string) (qualificationWork, error) {
	row, err := qualificationdb.New().QualificationWork(ctx, r.Store.Pool, qualificationdb.QualificationWorkParams{
		PolicyID: r.policy.ID, ObjectKey: key, SourceVersion: sourceVersion,
	})
	if err != nil {
		return qualificationWork{}, err
	}
	work := qualificationWork{State: row.State, Code: row.ErrorCode, TargetVersion: row.TargetVersion,
		Upload: row.Upload, DeleteReceipt: row.DeleteReceipt, EnqueuedAt: row.EnqueuedAt.Time}
	if row.FinishedAt.Valid {
		work.FinishedAt = &row.FinishedAt.Time
	}
	return work, nil
}

func (r qualificationRun) drain(ctx context.Context, worker Worker, key, sourceVersion, want string) (qualificationWork, error) {
	var row qualificationWork
	err := waitQualification(ctx, func() (bool, error) {
		var err error
		row, err = r.readWork(ctx, key, sourceVersion)
		if err != nil {
			return false, err
		}
		switch row.State {
		case want:
			if row.FinishedAt == nil || row.FinishedAt.Before(row.EnqueuedAt) {
				return false, errors.New("terminal qualification row has invalid timestamps")
			}
			return true, nil
		case "pending":
			_, err = worker.RunOnce(ctx, r.policy.ID)
			return false, err
		default:
			return false, fmt.Errorf("work reached %s (%s) while waiting for %s", row.State, row.Code, want)
		}
	})
	return row, err
}

func (w qualificationWork) sample(operation string) QualificationSample {
	return QualificationSample{Operation: operation, AdmissionToVerifiedMillis: w.FinishedAt.Sub(w.EnqueuedAt).Milliseconds()}
}

func (r qualificationRun) verifyCopy(ctx context.Context, worker Worker, obj *qualificationObject, operation string) (QualificationSample, error) {
	row, err := r.drain(ctx, worker, obj.Key, obj.ID, "completed")
	if err != nil {
		return QualificationSample{}, err
	}
	target, err := r.Placement.Current(ctx, r.policy.App, r.policy.TargetBucket, obj.Key)
	if err != nil {
		return QualificationSample{}, err
	}
	if target.ID != row.TargetVersion || target.Deleted || !immutableID(target.ID) || !validETag(target.ETag) {
		return QualificationSample{}, errors.New("destination current version does not match the settled copy")
	}
	if err := r.verifyVersion(ctx, *obj, target); err != nil {
		return QualificationSample{}, err
	}
	obj.Target = target
	return row.sample(operation), nil
}

func (r qualificationRun) verifyVersion(ctx context.Context, obj qualificationObject, version Version) error {
	w := Work{Policy: r.policy, Key: obj.Key, Size: obj.Size, Proof: obj.Proof}
	return r.Placement.Verify(ctx, w, Receipt{Version: version.ID, ETag: version.ETag, Size: obj.Size})
}

func (r qualificationRun) requireCurrent(ctx context.Context, key string, expected Version) error {
	current, err := r.Placement.Current(ctx, r.policy.App, r.policy.TargetBucket, key)
	if err != nil {
		return err
	}
	if current != expected {
		return errors.New("destination current version changed unexpectedly")
	}
	return nil
}

func (r qualificationRun) rejectStaleDelete(ctx context.Context, obj qualificationObject, previousVersion string) error {
	req := api.ObjectDeletionRequest{ID: uuid.NewString(), Key: obj.Key, ExpectedCurrentVersionID: previousVersion}
	started, err := r.Placement.Client.CreateObjectDeletion(ctx, r.policy.App, r.policy.TargetBucket, req)
	// A current server answers a precondition mismatch with its failed
	// receipt; a release before it answered 409.
	var problem *api.APIError
	rejected := err == nil && started.State == "failed" && started.LastErrorCode == "precondition_failed" ||
		errors.As(err, &problem) && problem.Problem.Status == http.StatusConflict
	if !rejected {
		return errors.Join(errors.New("a delayed guarded delete did not reject the replaced version"), err)
	}
	receipt, err := r.Placement.Client.GetObjectDeletion(ctx, r.policy.App, r.policy.TargetBucket, req.ID)
	if err != nil || receipt.ID != req.ID || receipt.BucketID != r.policy.TargetBucket || receipt.Key != obj.Key ||
		receipt.State != "failed" || receipt.VersionID != "" || receipt.DeleteMarker {
		return errors.Join(errors.New("the delayed delete did not settle without a marker"), err)
	}
	return r.requireCurrent(ctx, obj.Key, obj.Target)
}

func (r qualificationRun) countMarkers(ctx context.Context, key, expectedMarker string) (int, error) {
	page, err := r.Placement.Client.ListObjectBucketVersions(ctx, r.policy.App, r.policy.TargetBucket,
		api.ObjectVersionListRequest{Prefix: key, Limit: backfillPageSize})
	if err != nil {
		return 0, err
	}
	if page.NextKeyMarker != "" || page.NextVersionIDMarker != "" || len(page.CommonPrefixes) != 0 || len(page.Items) > backfillPageSize {
		return 0, errors.New("unexpected destination history size for the marker probe")
	}
	var count int
	for _, item := range page.Items {
		if item.Key == key && item.DeleteMarker {
			if item.VersionID != expectedMarker || item.IsLatest {
				return 0, errors.New("observed a second or current destination marker after recreation")
			}
			count++
		}
	}
	return count, nil
}
