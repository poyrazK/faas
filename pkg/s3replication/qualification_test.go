package s3replication

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type qualificationFixture struct {
	*multipartFixture
	sourceMultipart       *multipartFixture
	capabilities          *httptest.Server
	buckets               map[string]map[string][]fixtureObject
	writes                map[string]qualificationPut
	deletions             map[string]api.ObjectDeletion
	delayTargetReceiptFor string
	rejectTargetWrites    bool
	targetMultipartOnly   bool
	sourceWithoutChecksum bool
}

type qualificationPut struct {
	bucket string
	req    api.ObjectSignRequest
}

func newQualificationFixture(t *testing.T, placement *fixturePlacement) *qualificationFixture {
	t.Helper()
	m := newMultipartFixture(t, placement)
	m.mu.Lock()
	m.dropAcks = false
	m.mu.Unlock()
	p := placement.policy
	f := &qualificationFixture{multipartFixture: m,
		buckets: map[string]map[string][]fixtureObject{p.SourceBucket: {}, p.TargetBucket: {}},
		writes:  make(map[string]qualificationPut), deletions: make(map[string]api.ObjectDeletion)}
	f.capabilities = httptest.NewServer(http.HandlerFunc(f.transferObject))
	t.Cleanup(f.capabilities.Close)
	return f
}

func TestReplicationQualificationRunsAndBindsEvidenceToPair(t *testing.T) {
	t.Run("signed PUT and multipart", func(t *testing.T) {
		checkReplicationQualification(t, false)
	})
	t.Run("multipart-only target", func(t *testing.T) {
		checkReplicationQualification(t, true)
	})
}

func checkReplicationQualification(t *testing.T, multipartOnly bool) {
	t.Helper()
	pool, account, app, policy := replicationTestDB(t)
	policy.Prefix = "replication-qualification/" + policy.ID + "/"
	source := QualificationBackend{ID: "source-s3", Fingerprint: strings.Repeat("a", 64)}
	target := QualificationBackend{ID: "target-s3", Fingerprint: strings.Repeat("b", 64)}
	mustExec(t, pool, "UPDATE object_buckets SET backend_fingerprint=$2 WHERE id=$1", policy.SourceBucket, source.Fingerprint)
	mustExec(t, pool, "UPDATE object_buckets SET backend_fingerprint=$2 WHERE id=$1", policy.TargetBucket, target.Fingerprint)
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	f.targetMultipartOnly = multipartOnly
	runner := QualificationRunner{Store: Store{Pool: pool}, Placement: APIPlacement{Client: f, ScratchDir: t.TempDir()}}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	commit := strings.Repeat("c", 40)
	// A bucket with only retained marker history is still populated.
	f.buckets[policy.TargetBucket]["another-key"] = []fixtureObject{{version: Version{ID: uuid.NewString(), Deleted: true}}}
	if _, err := runner.Run(ctx, policy, commit); err == nil || len(f.writes) != 0 {
		t.Fatalf("qualification accepted a bucket containing unrelated marker history: %v", err)
	}
	delete(f.buckets[policy.TargetBucket], "another-key")
	// A direct profile can still qualify with only signed PUT support on the
	// source. The proxied run below exercises both multipart placements.
	preflight := qualificationRun{QualificationRunner: runner, policy: policy}
	if err := preflight.preflight(ctx, &QualificationEvidence{}); err != nil {
		t.Fatalf("direct qualification preflight: %v", err)
	}
	sourcePolicy := policy
	sourcePolicy.TargetBucket = policy.SourceBucket
	f.sourceMultipart = newMultipartFixture(t, newFixturePlacement(t, pool, sourcePolicy, account, app))
	f.sourceMultipart.dropAcks = false
	evidence, err := runner.Run(ctx, policy, commit)
	if err != nil {
		t.Fatal(err)
	}
	if evidence.BackfillPages != 2 || evidence.MultipartPartsReused != 1 ||
		evidence.DestinationMarkers != 1 || !evidence.StaleDeleteRejected || len(evidence.Samples) != 5 ||
		!evidence.Repair.valid() || evidence.Samples[4].Operation != "multipart_repair" {
		t.Fatalf("unexpected qualification results: %+v", evidence)
	}
	status, err := runner.Store.Status(ctx, policy.ID)
	if err != nil || status.Enabled || status.Pending != 0 || status.Blocked != 0 || status.Superseded != 1 ||
		len(status.Repairs) != 2 || status.Repairs[0].ID != evidence.Repair.ConflictRepairID || status.Repairs[0].State != "blocked" ||
		status.Repairs[1].ID != evidence.Repair.RepairID || status.Repairs[1].State != "completed" {
		t.Fatalf("run did not leave a paused, settled policy: %+v, %v", status, err)
	}
	f.mu.Lock()
	if f.sourceMultipart.creates != 1 || f.sourceMultipart.completions != 1 {
		t.Errorf("qualification should seed the large source fixture once via multipart")
	}
	expectedSessions := 2
	if multipartOnly {
		expectedSessions = 7 // Two large transfers and five small destination writes.
	}
	if f.creates != expectedSessions || f.completions != expectedSessions {
		t.Errorf("qualification used %d multipart sessions and %d completions, expected %d", f.creates, f.completions, expectedSessions)
	}
	for n, count := range f.partPuts {
		expected := 2
		if n == 1 {
			expected = expectedSessions
		}
		if count != expected {
			t.Errorf("part %d was written %d times, expected %d", n, count, expected)
		}
	}
	repaired := f.buckets[policy.TargetBucket][policy.Prefix+"multipart"]
	competing := f.buckets[policy.TargetBucket][policy.Prefix+"repair-conflict"]
	if len(repaired) != 1 || repaired[0].version.ID != evidence.Repair.ReplacementVersionID ||
		len(competing) != 1 || competing[0].version.ID != evidence.Repair.CompetingVersionID {
		t.Errorf("qualification did not retain the exact repaired and competing fixtures")
	}
	f.mu.Unlock()

	if err := evidence.validate(commit, source, target); err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, "UPDATE object_buckets SET backend_fingerprint=$2 WHERE id=$1", policy.TargetBucket, strings.Repeat("e", 64))
	if err := (qualificationRun{QualificationRunner: runner, policy: policy}).checkEnrolledBackends(ctx, evidence); err == nil {
		t.Fatal("evidence remained valid after the enrolled destination changed")
	}

}

func TestCheckQualificationEvidence(t *testing.T) {
	source := QualificationBackend{ID: "source-s3", Fingerprint: strings.Repeat("a", 64)}
	target := QualificationBackend{ID: "target-s3", Fingerprint: strings.Repeat("b", 64)}
	commit := strings.Repeat("c", 40)
	evidence := QualificationEvidence{SchemaVersion: qualificationVersion, CandidateCommit: commit, PolicyID: uuid.NewString(),
		Source: source, Target: target, StartedAt: time.Now().Add(-time.Minute), CompletedAt: time.Now(), BackfillPages: 2,
		MultipartPartsReused: 1, DestinationMarkers: 1, StaleDeleteRejected: true,
		Repair: QualificationRepairEvidence{
			SourceSizeBytes: qualificationMultipartSize, AuditID: uuid.NewString(), RepairID: uuid.NewString(),
			CompletionUploadID: uuid.NewString(), MissingVersionID: uuid.NewString(), ReplacementVersionID: uuid.NewString(),
			DestinationVersions: 1, RecoveredCompletion: true, ConflictAuditID: uuid.NewString(), ConflictRepairID: uuid.NewString(),
			CompetingVersionID: uuid.NewString(), PreservedConflict: true,
		}}
	for _, op := range qualificationOperations {
		evidence.Samples = append(evidence.Samples, QualificationSample{Operation: op, AdmissionToVerifiedMillis: 42})
	}
	data, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	check := func(data, commit string, source, target QualificationBackend) error {
		t.Helper()
		return CheckQualificationEvidence(strings.NewReader(data), commit, source, target)
	}
	if err := check(string(data), commit, source, target); err != nil {
		t.Fatal(err)
	}
	if err := check(string(data), commit, target, source); err == nil {
		t.Fatal("evidence was accepted for the reversed pair")
	}
	if err := check(string(data), strings.Repeat("d", 40), source, target); err == nil {
		t.Fatal("evidence was accepted for a different commit")
	}
	changed := target
	changed.Fingerprint = strings.Repeat("e", 64)
	if err := check(string(data), commit, source, changed); err == nil {
		t.Fatal("evidence was accepted after the target backend configuration changed")
	}
	if err := check(strings.Replace(string(data), `"stale_delete_rejected":true`, `"stale_delete_rejected":false`, 1),
		commit, source, target); err == nil {
		t.Fatal("evidence accepted a failed stale-delete check")
	}
	if err := check(string(data)+"{}", commit, source, target); err == nil {
		t.Fatal("evidence accepted trailing JSON")
	}
	for _, tc := range []struct {
		name   string
		change func(*QualificationEvidence)
	}{
		{"version 1", func(e *QualificationEvidence) { e.SchemaVersion = 1 }},
		{"no repair result", func(e *QualificationEvidence) { e.Repair = QualificationRepairEvidence{} }},
		{"no recovery proof", func(e *QualificationEvidence) { e.Repair.RecoveredCompletion = false }},
		{"no preserved conflict", func(e *QualificationEvidence) { e.Repair.PreservedConflict = false }},
		{"duplicate destination version", func(e *QualificationEvidence) { e.Repair.DestinationVersions = 2 }},
		{"reused missing version", func(e *QualificationEvidence) { e.Repair.ReplacementVersionID = e.Repair.MissingVersionID }},
		{"no repair latency", func(e *QualificationEvidence) { e.Samples = e.Samples[:len(e.Samples)-1] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := evidence
			tc.change(&invalid)
			body, err := json.Marshal(invalid)
			if err != nil {
				t.Fatal(err)
			}
			if err := check(string(body), commit, source, target); err == nil {
				t.Fatal("accepted incomplete repair qualification")
			}
		})
	}
}

func (f *qualificationFixture) SignBucketObject(ctx context.Context, _, bucket string, req api.ObjectSignRequest) (api.ObjectSignedRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	signed := api.ObjectSignedRequest{Method: req.Method, ExpiresAt: time.Now().Add(time.Minute)}
	if req.Method == http.MethodGet {
		signed.URL = f.capabilities.URL + "/?" + url.Values{"bucket": {bucket}, "key": {req.Key}, "version": {req.VersionID}}.Encode()
		return signed, nil
	}
	if f.targetMultipartOnly && bucket == f.policy.TargetBucket && req.ChecksumSHA256 != "" {
		return api.ObjectSignedRequest{}, &api.APIError{Problem: api.Problem{
			Status: http.StatusNotImplemented, Code: "object_storage_unsupported",
		}}
	}
	if f.sourceMultipart != nil && req.SizeBytes != nil && *req.SizeBytes > api.MaxObjectProxiedRequestBytes {
		return api.ObjectSignedRequest{}, errors.New("signed PUT exceeds the proxied profile")
	}
	signed.UploadID = uuid.NewString()
	signed.URL = f.capabilities.URL + "/?" + url.Values{"upload": {signed.UploadID}}.Encode()
	signed.Headers = make(map[string]string)
	for name, val := range map[string]string{"If-Match": req.IfMatch, "If-None-Match": req.IfNoneMatch,
		"X-Amz-Checksum-Sha256": req.ChecksumSHA256, "Content-Type": req.ContentType,
		"Cache-Control": req.CacheControl, "Content-Language": req.ContentLanguage} {
		if val != "" {
			signed.Headers[name] = val
		}
	}
	for k, v := range req.Metadata {
		signed.Headers["X-Amz-Meta-"+k] = v
	}
	tags := make(url.Values)
	for k, v := range req.Tags {
		tags.Set(k, v)
	}
	signed.Headers["X-Amz-Tagging"] = tags.Encode()
	_, err := f.pool.Exec(ctx, `
INSERT INTO object_upload_completions (id,account_id,app_id,bucket_id,object_key,bytes,status,write_phase)
VALUES ($1,$2,$3,$4,$5,$6,'pending','prepared')`, signed.UploadID, f.account, f.appID, bucket, req.Key, *req.SizeBytes)
	if err == nil {
		f.writes[signed.UploadID] = qualificationPut{bucket, req}
	}
	return signed, err
}

func (f *qualificationFixture) transferObject(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := r.URL.Query()
	if r.Header.Get("Authorization") != "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet {
		for _, obj := range f.buckets[q.Get("bucket")][q.Get("key")] {
			if obj.version.ID == q.Get("version") && !obj.version.Deleted {
				w.Header().Set("ETag", obj.version.ETag)
				w.Header().Set("X-Amz-Version-Id", obj.version.ID)
				_, _ = w.Write(obj.data)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		return
	}
	id := q.Get("upload")
	pending, ok := f.writes[id]
	if !ok || r.Method != http.MethodPut {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	data, err := io.ReadAll(r.Body)
	history := f.buckets[pending.bucket][pending.req.Key]
	var current Version
	if n := len(history); n > 0 {
		current = history[n-1].version
	}
	if err != nil || checksumBytes(data) != pending.req.ChecksumSHA256 ||
		current.ETag == "" && r.Header.Get("If-None-Match") != "*" ||
		current.ETag != "" && r.Header.Get("If-Match") != current.ETag {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	version := Version{ID: uuid.NewString(), ETag: `"fixture-` + uuid.NewString() + `"`}
	req := pending.req
	obj := fixtureObject{version: version, data: data, proof: Proof{
		ObjectHTTPMetadata: api.ObjectHTTPMetadata{ContentType: req.ContentType, CacheControl: req.CacheControl, ContentLanguage: req.ContentLanguage},
		UserMetadata:       req.Metadata, Tags: req.Tags,
	}}
	ctx := r.Context()
	if pending.bucket == f.policy.TargetBucket {
		switch {
		case f.rejectTargetWrites:
			if _, err := f.pool.Exec(ctx, "UPDATE object_upload_completions SET status='rejected',write_phase='settled',version_id='',etag='' WHERE id=$1", id); err != nil {
				f.t.Error(err)
			}
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		case pending.req.Key == f.delayTargetReceiptFor:
			if _, err := f.pool.Exec(ctx, "UPDATE object_upload_completions SET write_phase='dispatched',version_id='',etag='' WHERE id=$1", id); err != nil {
				f.t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			f.buckets[pending.bucket][pending.req.Key] = append(history, obj)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				f.t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
	}
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		f.t.Error(err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = tx.Exec(ctx, "UPDATE object_upload_completions SET status='completed',write_phase='settled',version_id=$2,etag=$3 WHERE id=$1",
		id, version.ID, version.ETag)
	size := int64(len(data))
	event, _ := json.Marshal(api.ObjectStorageEvent{
		BucketID: pending.bucket, AppID: f.appID, ReceiptID: id, Key: req.Key, VersionID: version.ID, ETag: version.ETag, SizeBytes: &size,
	})
	if err == nil {
		_, err = tx.Exec(ctx, "INSERT INTO event_fanout_outbox VALUES($1,'gregale.storage',$2,'object.created',$3)", f.account, "write:"+id, event)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		f.t.Error(err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	f.buckets[pending.bucket][req.Key] = append(history, obj)
	w.WriteHeader(http.StatusOK)
}

func (f *qualificationFixture) ListObjectBucketVersions(_ context.Context, _, bucket string, req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for key := range f.buckets[bucket] {
		if strings.HasPrefix(key, req.Prefix) && key >= req.KeyMarker {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var page api.ObjectVersionList
	for _, key := range keys {
		objects := f.buckets[bucket][key]
		crossed := key != req.KeyMarker
		for i := len(objects) - 1; i >= 0; i-- {
			obj := objects[i]
			if !crossed {
				crossed = obj.version.ID == req.VersionIDMarker
				continue
			}
			if len(page.Items) == int(req.Limit) {
				last := page.Items[len(page.Items)-1]
				page.NextKeyMarker, page.NextVersionIDMarker = last.Key, last.VersionID
				return page, nil
			}
			page.Items = append(page.Items, api.ObjectVersion{Key: key, VersionID: obj.version.ID, ETag: obj.version.ETag,
				SizeBytes: int64(len(obj.data)), DeleteMarker: obj.version.Deleted, IsLatest: i == len(objects)-1})
		}
	}
	return page, nil
}

func (f *qualificationFixture) BatchBucketObjectSyncHeadWithTags(_ context.Context, _, bucket string,
	req api.ObjectSyncHeadBatchRequest, _ api.ObjectSyncHeadTagScope) (api.ObjectSyncHeadBatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := api.ObjectSyncHeadResult{ObjectSyncHeadTarget: req.Entries[0], Status: api.ObjectSyncHeadMissing}
	history := f.buckets[bucket][row.Key]
	for i, obj := range history {
		if (obj.version.ID == row.VersionID || row.VersionID == "" && i == len(history)-1) && !obj.version.Deleted {
			size := int64(len(obj.data))
			row.Status, row.ETag, row.SizeBytes = api.ObjectSyncHeadObserved, obj.version.ETag, &size
			row.HTTPMetadata, row.UserMetadata, row.Tags = &obj.proof.ObjectHTTPMetadata, obj.proof.UserMetadata, obj.proof.Tags
		}
	}
	return api.ObjectSyncHeadBatch{Entries: []api.ObjectSyncHeadResult{row}, HTTPMetadataSupported: true,
		EncodingAndLanguageSupported: true, UserMetadataSupported: true, TagsSupported: true}, nil
}

func (f *qualificationFixture) ListObjectBuckets(ctx context.Context, app string) (api.ObjectBucketList, error) {
	catalog, err := f.multipartFixture.ListObjectBuckets(ctx, app)
	for i := range catalog.Items {
		if catalog.Items[i].ID == f.policy.TargetBucket {
			catalog.Items[i].SignedPutChecksumSHA256 = !f.targetMultipartOnly
		}
	}
	source := api.ObjectBucket{
		ID: f.policy.SourceBucket, State: "ready", SignedPutChecksumSHA256: !f.sourceWithoutChecksum,
	}
	if f.sourceMultipart != nil {
		catalog.MaxSinglePutBytes = api.MaxObjectProxiedRequestBytes
		source.ConditionalMultipart, source.MultipartChecksumSHA256 = true, true
	}
	catalog.Items = append(catalog.Items, source)
	return catalog, err
}

func (f *qualificationFixture) GetObjectMultipartUpload(ctx context.Context, app, bucket, id string) (api.ObjectMultipartUpload, error) {
	if bucket == f.policy.SourceBucket && f.sourceMultipart != nil {
		return f.sourceMultipart.GetObjectMultipartUpload(ctx, app, bucket, id)
	}
	return f.multipartFixture.GetObjectMultipartUpload(ctx, app, bucket, id)
}

func (f *qualificationFixture) SignObjectMultipartPart(ctx context.Context, app, bucket, id string, number int,
	req api.ObjectMultipartPartSignRequest,
) (api.ObjectSignedRequest, error) {
	if bucket == f.policy.SourceBucket && f.sourceMultipart != nil {
		return f.sourceMultipart.SignObjectMultipartPart(ctx, app, bucket, id, number, req)
	}
	return f.multipartFixture.SignObjectMultipartPart(ctx, app, bucket, id, number, req)
}

func (f *qualificationFixture) CreateObjectMultipartUpload(ctx context.Context, app, bucket string,
	req api.CreateObjectMultipartUploadRequest,
) (api.ObjectMultipartUpload, error) {
	if bucket == f.policy.SourceBucket && f.sourceMultipart != nil {
		return f.sourceMultipart.CreateObjectMultipartUpload(ctx, app, bucket, req)
	}
	f.mu.Lock()
	if f.session.State == "completed" && (f.session.Key != req.Key || f.session.ResumeFingerprint != req.ResumeFingerprint) {
		f.session = api.ObjectMultipartUpload{}
		f.parts = make(map[int32][]byte)
	}
	if f.session.ID == "" {
		f.dstHead, f.ifMatch = "", ""
		history := f.buckets[bucket][req.Key]
		if n := len(history); n != 0 && !history[n-1].version.Deleted {
			f.dstHead = history[n-1].version.ID
			f.ifMatch = history[n-1].version.ETag
		}
	}
	f.mu.Unlock()
	return f.multipartFixture.CreateObjectMultipartUpload(ctx, app, bucket, req)
}

func (f *qualificationFixture) CompleteObjectMultipartUpload(ctx context.Context, app, bucket, id string,
	req api.CompleteObjectMultipartUploadRequest) (api.ObjectMultipartUpload, error) {
	if bucket == f.policy.SourceBucket && f.sourceMultipart != nil {
		return f.completeSourceMultipart(ctx, app, bucket, id, req)
	}
	done, err := f.multipartFixture.CompleteObjectMultipartUpload(ctx, app, bucket, id, req)
	if err == nil {
		f.mu.Lock()
		f.buckets[bucket][done.Key] = append(f.buckets[bucket][done.Key], f.dst[done.VersionID])
		f.mu.Unlock()
	}
	return done, err
}

func (f *qualificationFixture) completeSourceMultipart(ctx context.Context, app, bucket, id string,
	req api.CompleteObjectMultipartUploadRequest,
) (api.ObjectMultipartUpload, error) {
	done, err := f.sourceMultipart.CompleteObjectMultipartUpload(ctx, app, bucket, id, req)
	if err != nil {
		return done, err
	}
	event, err := json.Marshal(api.ObjectStorageEvent{
		BucketID: bucket, AppID: f.appID, ReceiptID: id, Key: done.Key, VersionID: done.VersionID, ETag: done.ETag, SizeBytes: &done.SizeBytes,
	})
	if err != nil {
		return done, err
	}
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		return done, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `
UPDATE object_storage_multipart_uploads SET state='completed',completion_version_id=$2,completion_etag=$3 WHERE id=$1`,
		id, done.VersionID, done.ETag); err != nil {
		return done, err
	}
	if _, err := tx.Exec(ctx, "INSERT INTO event_fanout_outbox VALUES($1,'gregale.storage',$2,'object.created',$3)",
		f.account, "multipart:"+id, event); err != nil {
		return done, err
	}
	if err := tx.Commit(ctx); err != nil {
		return done, err
	}
	f.mu.Lock()
	f.buckets[bucket][done.Key] = append(f.buckets[bucket][done.Key], f.sourceMultipart.dst[done.VersionID])
	f.mu.Unlock()
	return done, nil
}

func (f *qualificationFixture) CreateObjectDeletion(ctx context.Context, _, bucket string, req api.ObjectDeletionRequest) (api.ObjectDeletion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if receipt, ok := f.deletions[req.ID]; ok {
		return receipt, nil
	}
	if req.VersionID != "" {
		return f.deleteFixtureVersion(ctx, bucket, req)
	}
	out := api.ObjectDeletion{ID: req.ID, BucketID: bucket, Key: req.Key, State: "failed"}
	history := f.buckets[bucket][req.Key]
	if len(history) == 0 || req.ExpectedCurrentVersionID != history[len(history)-1].version.ID {
		// Like apid, a precondition mismatch answers with its failed receipt.
		out.LastErrorCode = "precondition_failed"
		f.deletions[req.ID] = out
		return out, nil
	}
	marker := Version{ID: uuid.NewString(), Deleted: true}
	if _, err := f.pool.Exec(ctx, `
INSERT INTO object_deletions (id,bucket_id,object_key,state) VALUES ($1,$2,$3,'dispatched')`,
		req.ID, bucket, req.Key); err != nil {
		return api.ObjectDeletion{}, err
	}
	if _, err := f.pool.Exec(ctx, "UPDATE object_deletions SET state='completed',delete_marker=true,version_id=$2 WHERE id=$1",
		req.ID, marker.ID); err != nil {
		return api.ObjectDeletion{}, err
	}
	out.State, out.VersionID, out.DeleteMarker = "completed", marker.ID, true
	f.deletions[req.ID] = out
	f.buckets[bucket][req.Key] = append(history, fixtureObject{version: marker})
	return out, nil
}

func (f *qualificationFixture) deleteFixtureVersion(ctx context.Context, bucket string, req api.ObjectDeletionRequest) (api.ObjectDeletion, error) {
	if req.ExpectedCurrentVersionID != "" {
		return api.ObjectDeletion{}, errors.New("exact deletion cannot set a current-version precondition")
	}
	history := f.buckets[bucket][req.Key]
	for i, obj := range history {
		if obj.version.ID != req.VersionID {
			continue
		}
		out := api.ObjectDeletion{ID: req.ID, BucketID: bucket, Key: req.Key, Selector: req.VersionID,
			State: "completed", VersionID: req.VersionID, DeleteMarker: obj.version.Deleted}
		if _, err := f.pool.Exec(ctx, `
INSERT INTO object_deletions (id,bucket_id,object_key,selector,state,version_id,delete_marker)
VALUES ($1,$2,$3,$4,'completed',$4,$5)`, req.ID, bucket, req.Key, req.VersionID, out.DeleteMarker); err != nil {
			return api.ObjectDeletion{}, err
		}
		if len(history) == 1 {
			delete(f.buckets[bucket], req.Key)
		} else {
			f.buckets[bucket][req.Key] = append(history[:i], history[i+1:]...)
		}
		if bucket == f.policy.TargetBucket {
			delete(f.dst, req.VersionID)
			if f.dstHead == req.VersionID {
				f.dstHead = ""
			}
		}
		return out, nil
	}
	return api.ObjectDeletion{}, &api.APIError{Problem: api.Problem{Status: http.StatusNotFound}}
}

func (f *qualificationFixture) GetObjectDeletion(_ context.Context, _, bucket, id string) (api.ObjectDeletion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if out, ok := f.deletions[id]; ok && out.BucketID == bucket {
		return out, nil
	}
	return api.ObjectDeletion{}, errors.New("unknown qualification deletion receipt")
}

type shortMultipartPartsCatalog struct {
	*qualificationFixture
}

func (f shortMultipartPartsCatalog) ListObjectBuckets(ctx context.Context, app string) (api.ObjectBucketList, error) {
	catalog, err := f.qualificationFixture.ListObjectBuckets(ctx, app)
	catalog.MaxSinglePutBytes = api.MaxObjectProxiedRequestBytes
	catalog.MaxPartBytes = api.MinMultipartPartBytes - (1 << 20)
	return catalog, err
}

func TestQualificationRejectsImpossiblePartLayout(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	mustExec(t, pool, "UPDATE object_buckets SET backend_fingerprint=$2 WHERE id=$1", policy.SourceBucket, strings.Repeat("a", 64))
	mustExec(t, pool, "UPDATE object_buckets SET backend_fingerprint=$2 WHERE id=$1", policy.TargetBucket, strings.Repeat("b", 64))
	fixture := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	policy.Prefix = "replication-qualification/" + policy.ID + "/"
	runner := QualificationRunner{Store: Store{Pool: pool}, Placement: APIPlacement{Client: shortMultipartPartsCatalog{fixture}}}
	if _, err := runner.Run(t.Context(), policy, strings.Repeat("c", 40)); err == nil || !strings.Contains(err.Error(), "65 MiB fixture") {
		t.Fatalf("preflight should reject a 4 MiB part limit for the mandatory 65 MiB fixture: %v", err)
	}
	if len(fixture.writes) != 0 {
		t.Fatalf("an impossible layout wrote %d fixture versions", len(fixture.writes))
	}
	if _, err := runner.Store.readBackfill(t.Context(), policy.ID); !errors.Is(err, ErrPolicyUnavailable) {
		t.Fatalf("an impossible layout enrolled the qualification policy: %v", err)
	}
}

func TestQualificationRejectsSourceWithoutChecksummedSignedPUT(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	policy.Prefix = "replication-qualification/" + policy.ID + "/"
	mustExec(t, pool, "UPDATE object_buckets SET backend_fingerprint=$2 WHERE id=$1", policy.SourceBucket, strings.Repeat("a", 64))
	mustExec(t, pool, "UPDATE object_buckets SET backend_fingerprint=$2 WHERE id=$1", policy.TargetBucket, strings.Repeat("b", 64))
	fixture := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	fixture.sourceWithoutChecksum = true
	runner := QualificationRunner{Store: Store{Pool: pool}, Placement: APIPlacement{Client: fixture, ScratchDir: t.TempDir()}}
	_, err := runner.Run(t.Context(), policy, strings.Repeat("c", 40))
	if err == nil || !strings.Contains(err.Error(), "qualification preflight: qualification source does not advertise signed PUTs with SHA-256 checksums") {
		t.Fatalf("expected the missing source capability to be reported by preflight: %v", err)
	}
	if len(fixture.writes) != 0 || fixture.creates != 0 {
		t.Fatal("qualification attempted to write before checking the source capability")
	}
}
