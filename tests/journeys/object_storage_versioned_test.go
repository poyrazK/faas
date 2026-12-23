package journeys

import (
	"bytes"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Versioned buckets (ADR-20261220081023) land on a region's always-versioned
// storage. The journey skips while the target's region has none: `add bucket
// --versioning` then answers object_storage_versioning_unavailable and makes
// no bucket.

// versionedJourney is the state TestVersionedBucket's steps share.
type versionedJourney struct {
	tg     *target
	key    string
	bucket *journeyBucket
	client *s3.Client
	ids    []string // version IDs the bucket holds, oldest first
}

const versionedKey = "e2e/versioned/note.txt"

// TestVersionedBucket is a customer's versioned bucket journey: create a
// bucket with `add bucket --versioning`, see that it is versioned from the
// start and that suspending is refused, overwrite one object through the S3
// API, list both versions and read the older one, then delete every version
// and the bucket.
func TestVersionedBucket(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "object-storage")
	j := &versionedJourney{tg: tg, bucket: &journeyBucket{app: tg.app(t, "versioned")}}
	j.key = tg.scopedKey(t, "versioned-storage")
	t.Cleanup(func() { j.deleteVersions(t); tg.removeBucket(t, j.key, j.bucket) })
	s := newStory(t)
	s.step("create_versioned_bucket", j.create)
	s.check("versioning_enabled_at_creation", j.enabled)
	s.check("suspend_refused", j.suspendRefused)
	s.step("overwrite_keeps_versions", j.overwrite)
	s.check("older_version_readable", j.readOlder)
	s.step("delete_versions_and_bucket", func(t *testing.T) {
		j.deleteVersions(t)
		j.tg.ok(t, 2*time.Minute, "bucket", "delete", j.bucket.app, j.bucket.id, "--yes")
		j.bucket.deleted = true
	})
}

func (j *versionedJourney) create(t *testing.T) {
	if res := j.tg.exec(t, j.tg.token, t.TempDir(), time.Minute, "deploy", "--create-only", "--app", "--name", j.bucket.app); res.exit != 0 {
		t.Fatalf("deploy --create-only %s failed (exit %d): %s", j.bucket.app, res.exit, j.tg.redact(res.problem()))
	}
	res := j.tg.run(t, 6*time.Minute, "add", "bucket", objectBucket, "--app", j.bucket.app, "--env", "default", "--versioning")
	if res.exit != 0 {
		if res.problemCode() == "object_storage_versioning_unavailable" {
			t.Skipf("the target's storage region has no versioned storage: %s", res.problem())
		}
		t.Fatalf("add bucket --versioning failed (exit %d): %s", res.exit, res.problem())
	}
	doc := object(t, res.stdout)
	j.bucket.id = str(doc, "bucket.id")
	if j.bucket.id == "" || str(doc, "bucket.state") != "ready" {
		t.Fatalf("add bucket --versioning did not create a ready bucket: %s", compact(doc))
	}
	j.client = s3Client(j.tg.mintS3Credential(t, j.key, j.bucket))
}

// enabled checks that the bucket is versioned when it becomes ready, with no
// versioning change left in progress.
func (j *versionedJourney) enabled(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "bucket", "versioning", "status", j.bucket.app, j.bucket.id).stdout)
	if str(doc, "observed_status") != "Enabled" || str(doc, "desired_status") != "Enabled" || str(doc, "state") != "ready" {
		t.Fatalf("a versioned bucket's versioning is not Enabled and settled: %s", compact(doc))
	}
}

func (j *versionedJourney) suspendRefused(t *testing.T) {
	res := j.tg.run(t, time.Minute, "bucket", "versioning", "suspend", j.bucket.app, j.bucket.id)
	if res.exit == 0 || res.problemCode() != "object_storage_versioning_permanent" {
		t.Fatalf("suspending a versioned bucket answered exit %d: %s; want object_storage_versioning_permanent", res.exit, res.problem())
	}
}

// overwrite writes one key twice and expects two versions with distinct IDs.
func (j *versionedJourney) overwrite(t *testing.T) {
	for _, body := range []string{"first\n", "second\n"} {
		if _, err := j.client.PutObject(opContext(t), &s3.PutObjectInput{Bucket: aws.String(objectBucket), Key: aws.String(versionedKey), Body: bytes.NewReader([]byte(body))}); err != nil {
			t.Fatalf("PutObject %q: %v", versionedKey, err)
		}
	}
	out, err := j.client.ListObjectVersions(opContext(t), &s3.ListObjectVersionsInput{Bucket: aws.String(objectBucket), Prefix: aws.String(versionedKey)})
	if err != nil {
		t.Fatalf("ListObjectVersions: %v", err)
	}
	j.ids = j.ids[:0]
	for i := len(out.Versions) - 1; i >= 0; i-- { // the listing is newest first
		j.ids = append(j.ids, aws.ToString(out.Versions[i].VersionId))
	}
	if len(j.ids) != 2 || j.ids[0] == j.ids[1] || j.ids[0] == "null" || j.ids[1] == "null" {
		t.Fatalf("an overwritten key lists versions %v; want two distinct version IDs", j.ids)
	}
}

func (j *versionedJourney) readOlder(t *testing.T) {
	if len(j.ids) != 2 {
		t.Skip("needs the versions overwrite_keeps_versions writes")
	}
	out, err := j.client.GetObject(opContext(t), &s3.GetObjectInput{Bucket: aws.String(objectBucket), Key: aws.String(versionedKey), VersionId: aws.String(j.ids[0])})
	if err != nil {
		t.Fatalf("GetObject of the older version: %v", err)
	}
	defer out.Body.Close()
	var got bytes.Buffer
	if _, err = got.ReadFrom(out.Body); err != nil || got.String() != "first\n" {
		t.Fatalf("the older version reads %q (%v); want %q", got.String(), err, "first\n")
	}
}

// deleteVersions removes every version and delete marker, so the bucket can
// be deleted. It is also the cleanup, so it never fails the test.
func (j *versionedJourney) deleteVersions(t *testing.T) {
	if j.client == nil || j.bucket.deleted {
		return
	}
	out, err := j.client.ListObjectVersions(opContext(t), &s3.ListObjectVersionsInput{Bucket: aws.String(objectBucket)})
	if err != nil {
		t.Logf("warning: could not list versions to clean up: %v", err)
		return
	}
	for _, v := range out.Versions {
		if _, err = j.client.DeleteObject(opContext(t), &s3.DeleteObjectInput{Bucket: aws.String(objectBucket), Key: v.Key, VersionId: v.VersionId}); err != nil {
			t.Logf("warning: could not delete version %s of %s: %v", aws.ToString(v.VersionId), aws.ToString(v.Key), err)
		}
	}
	for _, m := range out.DeleteMarkers {
		if _, err = j.client.DeleteObject(opContext(t), &s3.DeleteObjectInput{Bucket: aws.String(objectBucket), Key: m.Key, VersionId: m.VersionId}); err != nil {
			t.Logf("warning: could not delete a delete marker of %s: %v", aws.ToString(m.Key), err)
		}
	}
}
