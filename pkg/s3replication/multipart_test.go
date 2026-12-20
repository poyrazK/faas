package s3replication

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type multipartFixture struct {
	*fixturePlacement
	server      *httptest.Server
	session     api.ObjectMultipartUpload
	parts       map[int32][]byte
	partPuts    map[int32]int
	creates     int
	completions int
	dropAcks    bool
	ifMatch     string
	partSize    int64
}

func newMultipartFixture(t *testing.T, f *fixturePlacement) *multipartFixture {
	t.Helper()
	m := &multipartFixture{fixturePlacement: f, parts: map[int32][]byte{}, partPuts: map[int32]int{}, dropAcks: true}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.ParseInt(r.URL.Query().Get("part"), 10, 32)
		data, readErr := io.ReadAll(r.Body)
		sum := checksumBytes(data)
		m.mu.Lock()
		defer m.mu.Unlock()
		u := m.session
		if r.Method != http.MethodPut || err != nil || readErr != nil || n < 1 || n > int64(u.PartCount) ||
			r.URL.Query().Get("upload") != u.ID || int64(len(data)) != min(u.PartSizeBytes, u.SizeBytes-(n-1)*u.PartSizeBytes) ||
			r.Header.Get("X-Amz-Checksum-Sha256") != sum || r.Header.Get("Authorization") != "" {
			t.Error("invalid signed part transfer")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		part := int32(n)
		m.parts[part] = data
		m.partPuts[part]++
		if m.dropAcks && part == 1 && m.partPuts[part] == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		w.Header().Set("ETag", partETag(part))
		w.Header().Set("X-Amz-Checksum-Sha256", sum)
	}))
	t.Cleanup(m.server.Close)
	return m
}

func checksumBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return base64.StdEncoding.EncodeToString(sum[:])
}

func partETag(n int32) string { return fmt.Sprintf(`"part-%d"`, n) }

func (m *multipartFixture) ListObjectBuckets(context.Context, string) (api.ObjectBucketList, error) {
	partLimit := m.partSize
	if partLimit == 0 {
		partLimit = api.DefaultMultipartPartBytes
	}
	return api.ObjectBucketList{
		Enabled: true, MaxUploadBytes: MaxPilotObjectBytes, MaxSinglePutBytes: MaxPilotObjectBytes, MaxPartBytes: partLimit, Items: []api.ObjectBucket{
			{ID: m.policy.TargetBucket, State: "ready", ConditionalMultipart: true, MultipartChecksumSHA256: true, SignedPutChecksumSHA256: true},
		},
	}, nil
}

func (m *multipartFixture) CreateObjectMultipartUpload(ctx context.Context, app, bucket string,
	r api.CreateObjectMultipartUploadRequest,
) (api.ObjectMultipartUpload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	conditions := api.ObjectWriteConditions{IfNoneMatch: "*"}
	if m.ifMatch != "" {
		conditions = api.ObjectWriteConditions{IfMatch: m.ifMatch}
	}
	if app != m.policy.App || bucket != m.policy.TargetBucket || r.IfNoneMatch != conditions.IfNoneMatch || r.IfMatch != conditions.IfMatch ||
		r.ChecksumAlgorithm != "SHA256" || r.ResumeFingerprint == "" || !api.ValidObjectMultipartResumeFingerprint(r.ResumeFingerprint) {
		return api.ObjectMultipartUpload{}, errors.New("multipart creation lacks its expected scope and guards")
	}
	if m.session.ID != "" {
		if m.session.ResumeFingerprint != r.ResumeFingerprint || m.session.SizeBytes != r.SizeBytes {
			return api.ObjectMultipartUpload{}, errors.New("initiation retry changed its identity")
		}
		return m.session, nil
	}
	m.creates++
	partSize := m.partSize
	if partSize == 0 {
		partSize = 32 << 20
	}
	m.session = api.ObjectMultipartUpload{
		ID: uuid.NewString(), Key: r.Key, SizeBytes: r.SizeBytes, PartSizeBytes: partSize,
		PartCount: int32((r.SizeBytes-1)/partSize + 1), State: "active", ExpiresAt: time.Now().Add(time.Hour),
		ContentType: r.ContentType, CacheControl: r.CacheControl, ContentDisposition: r.ContentDisposition,
		ContentEncoding: r.ContentEncoding, ContentLanguage: r.ContentLanguage, Metadata: r.Metadata, Tags: r.Tags,
		ChecksumAlgorithm: r.ChecksumAlgorithm, ResumeFingerprint: r.ResumeFingerprint, IfMatch: r.IfMatch, IfNoneMatch: r.IfNoneMatch,
	}
	if _, err := m.pool.Exec(ctx, `
INSERT INTO object_storage_multipart_uploads(id,account_id,app_id,bucket_id,object_key,size_bytes,state,object_metadata,fixed_admission,part_count)
VALUES ($1,$2,$3,$4,$5,$6,'active',jsonb_build_object('if_none_match',$7::text,'if_match',$8::text,'resume_fingerprint',$10::text),true,$9)`,
		m.session.ID, m.account, m.appID, bucket, r.Key, r.SizeBytes, r.IfNoneMatch, r.IfMatch, m.session.PartCount, r.ResumeFingerprint); err != nil {
		return api.ObjectMultipartUpload{}, err
	}
	if m.dropAcks {
		return api.ObjectMultipartUpload{}, errors.New("lost session creation acknowledgment")
	}
	return m.session, nil
}

func (m *multipartFixture) GetObjectMultipartUpload(_ context.Context, _, bucket, id string) (api.ObjectMultipartUpload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if bucket != m.policy.TargetBucket || m.session.ID != id {
		return api.ObjectMultipartUpload{}, errors.New("unknown multipart session")
	}
	return m.session, nil
}

func (m *multipartFixture) ListObjectMultipartParts(_ context.Context, _, bucket, id string, marker, _ int) (api.ObjectMultipartPartList, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if bucket != m.policy.TargetBucket || m.session.ID != id {
		return api.ObjectMultipartPartList{}, errors.New("unknown multipart part inventory")
	}
	// Use a page boundary even for our small fixture.
	page := api.ObjectMultipartPartList{Items: []api.ObjectMultipartPart{}}
	for n := int32(marker + 1); n <= m.session.PartCount; n++ {
		data, exists := m.parts[n]
		if !exists {
			continue
		}
		if len(page.Items) == 1 {
			page.NextPartNumberMarker = page.Items[0].PartNumber
			break
		}
		page.Items = append(page.Items, api.ObjectMultipartPart{
			PartNumber: n, SizeBytes: int64(len(data)), ETag: partETag(n), ChecksumSHA256: checksumBytes(data),
		})
	}
	return page, nil
}

func (m *multipartFixture) SignObjectMultipartPart(_ context.Context, _, bucket, id string, number int,
	r api.ObjectMultipartPartSignRequest,
) (api.ObjectSignedRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if bucket != m.policy.TargetBucket || m.session.ID != id || m.session.State != "active" || !validPartDigest(r.ChecksumSHA256) {
		return api.ObjectSignedRequest{}, errors.New("invalid multipart capability request")
	}
	return api.ObjectSignedRequest{
		URL: m.server.URL + "?upload=" + id + "&part=" + strconv.Itoa(number), Method: http.MethodPut,
		Headers: map[string]string{"X-Amz-Checksum-Sha256": r.ChecksumSHA256}, ExpiresAt: time.Now().Add(time.Minute),
	}, nil
}

func (m *multipartFixture) CompleteObjectMultipartUpload(_ context.Context, _, bucket, id string,
	r api.CompleteObjectMultipartUploadRequest,
) (api.ObjectMultipartUpload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := &m.session
	matches := u.IfNoneMatch == "*" && m.dstHead == "" ||
		u.IfMatch != "" && m.dstHead != "" && m.dst[m.dstHead].version.ETag == u.IfMatch
	if bucket != m.policy.TargetBucket || u.ID != id || u.State != "active" || !matches || len(r.Parts) != int(u.PartCount) {
		return api.ObjectMultipartUpload{}, errors.New("repeated or unguarded multipart completion")
	}
	full := make([]byte, 0, u.SizeBytes)
	for i, part := range r.Parts {
		number := int32(i + 1)
		data, exists := m.parts[number]
		if !exists || part.PartNumber != number || part.ETag != partETag(number) || part.ChecksumSHA256 != checksumBytes(data) {
			return api.ObjectMultipartUpload{}, errors.New("completion did not use the verified ordered parts")
		}
		full = append(full, data...)
	}
	if int64(len(full)) != u.SizeBytes {
		return api.ObjectMultipartUpload{}, errors.New("completion length differs from admission")
	}
	v := Version{ID: uuid.NewString(), ETag: `"completed-multipart"`}
	m.dstHead = v.ID
	m.dst[v.ID] = fixtureObject{v, full, Proof{
		ObjectHTTPMetadata: api.ObjectHTTPMetadata{
			ContentType: u.ContentType, CacheControl: u.CacheControl, ContentDisposition: u.ContentDisposition,
			ContentEncoding: u.ContentEncoding, ContentLanguage: u.ContentLanguage,
		},
		UserMetadata: u.Metadata, Tags: u.Tags,
	}}
	m.completions++
	u.State, u.VersionID, u.ETag = "completed", v.ID, v.ETag
	m.parts = nil
	if m.dropAcks {
		return api.ObjectMultipartUpload{}, errors.New("lost multipart completion acknowledgment")
	}
	return *u, nil
}

func (m *multipartFixture) AbortObjectMultipartUpload(_ context.Context, _, _, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.session.ID != id || m.session.State != "active" {
		return errors.New("multipart session is unavailable for abort")
	}
	m.session.State, m.parts = "aborted", nil
	return nil
}

func TestMultipartReplicationResumesAfterLostAcknowledgments(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	ctx := t.Context()
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	fixture := newMultipartFixture(t, newFixturePlacement(t, pool, policy, account, app))
	payload := bytes.Repeat([]byte("r"), singlePutLimit+1024)
	payload[32<<20], payload[singlePutLimit] = 's', 't'
	fixture.publishBytes(ctx, t, "large-version", true, payload)
	placement := APIPlacement{Client: fixture, ScratchDir: t.TempDir()}
	healthy := Worker{Store: store, Placement: placement}
	interrupted := Worker{Store: interruptedFinish{store}, Placement: placement}
	if worked, err := healthy.RunOnce(ctx, policy.ID); !worked || err != nil {
		t.Fatalf("could not journal the lost creation response: %t %v", worked, err)
	}
	makeDue := func() {
		t.Helper()
		mustExec(t, pool, "UPDATE object_replication_policies SET lease_until=now()-interval '1 second' WHERE id=$1 AND lease_until IS NOT NULL", policy.ID)
		mustExec(t, pool, "UPDATE object_replication_work SET available_at=now() WHERE policy_id=$1 AND state='pending'", policy.ID)
	}
	makeDue()
	if worked, err := interrupted.RunOnce(ctx, policy.ID); !worked || err == nil {
		t.Fatalf("expected interruption after the first part committed: %t %v", worked, err)
	}
	fixture.mu.Lock()
	firstPuts, creations := fixture.partPuts[1], fixture.creates
	fixture.mu.Unlock()
	if firstPuts != 1 || creations != 1 {
		t.Fatalf("first worker created %d sessions and uploaded part one %d times", creations, firstPuts)
	}
	makeDue()
	competing := Version{ID: uuid.NewString(), ETag: `"competing-version"`}
	fixture.mu.Lock()
	fixture.dst[competing.ID] = fixtureObject{version: competing, data: []byte("competing write")}
	fixture.dstHead = competing.ID
	fixture.mu.Unlock()
	if worked, err := healthy.RunOnce(ctx, policy.ID); !worked || err != nil {
		t.Fatalf("could not check the competing destination: %t %v", worked, err)
	}
	status, err := store.Status(ctx, policy.ID)
	if err != nil || status.Blocked != 1 || len(status.Failures) != 1 || status.Failures[0].Code != "destination_conflict" {
		t.Fatalf("expected a competing destination conflict: %+v %v", status, err)
	}
	fixture.mu.Lock()
	preserved := fixture.dstHead == competing.ID && fixture.completions == 0
	delete(fixture.dst, competing.ID)
	fixture.dstHead = ""
	fixture.mu.Unlock()
	if !preserved {
		t.Fatal("multipart recovery overwrote the competing destination")
	}
	if err := store.Retry(ctx, policy.ID, status.Failures[0].ID); err != nil {
		t.Fatal(err)
	}
	if worked, err := interrupted.RunOnce(ctx, policy.ID); !worked || err == nil {
		t.Fatalf("expected interruption after the destination completed the upload: %t %v", worked, err)
	}
	fixture.mu.Lock()
	committed := fixture.dstHead
	completions := fixture.completions
	fixture.mu.Unlock()
	if committed == "" || completions != 1 {
		t.Fatalf("replacement did not complete exactly one version: %d %q", completions, committed)
	}
	var savedParts int
	var completing bool
	err = pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM jsonb_object_keys(multipart_checkpoint->'parts')),(multipart_checkpoint->>'completing')::bool
FROM object_replication_work WHERE policy_id=$1::uuid`, policy.ID).Scan(&savedParts, &completing)
	if err != nil || savedParts != 3 || !completing {
		t.Fatalf("expected durable completion and all three parts: count=%d completing=%t error=%v", savedParts, completing, err)
	}
	makeDue()
	if worked, err := healthy.RunOnce(ctx, policy.ID); !worked || err != nil {
		t.Fatalf("lost completion was not reconciled: %t %v", worked, err)
	}
	status, err = store.Status(ctx, policy.ID)
	if err != nil || status.Completed != 1 || status.Pending != 0 || status.Blocked != 0 {
		t.Fatalf("replica did not verify: %+v %v", status, err)
	}
	metrics := scrapeReplication(t, NewMetricsHandler(store), policy)
	if metrics.value(t, "recovery_attempts_total", "operation", "multipart") == 0 ||
		metrics.metric(t, "verification_seconds", "operation", "multipart").GetHistogram().GetSampleCount() != 1 {
		t.Fatal("multipart recovery did not emit a single verification and durable recovery attempts")
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.dstHead != committed || fixture.completions != 1 || fixture.creates != 1 ||
		checksumBytes(fixture.dst[committed].data) != checksumBytes(payload) {
		t.Fatal("resume created another destination version or changed the bytes")
	}
	for n := int32(1); n <= 3; n++ {
		if fixture.partPuts[n] != 1 {
			t.Errorf("part %d was uploaded %d times", n, fixture.partPuts[n])
		}
	}
}

type unavailableMultipartPlacement struct{ *multipartFixture }

func (r unavailableMultipartPlacement) ListObjectBuckets(ctx context.Context, app string) (api.ObjectBucketList, error) {
	buckets, err := r.multipartFixture.ListObjectBuckets(ctx, app)
	for i := range buckets.Items {
		buckets.Items[i].ConditionalMultipart = false
	}
	return buckets, err
}
func TestUnsupportedMultipartDoesNotBlockSmallerReplacement(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	fixture := newMultipartFixture(t, newFixturePlacement(t, pool, policy, account, app))
	old := fixture.publish(ctx, t, "multipart-eligible", true)
	mustExec(t, pool, "UPDATE object_replication_work SET size_bytes=$1 WHERE policy_id=$2 AND source_version_id=$3",
		singlePutLimit+1, policy.ID, old.version.ID)
	work, err := store.Claim(ctx, policy.ID)
	if err != nil || work == nil {
		t.Fatalf("could not claim the original work: %+v %v", work, err)
	}
	// Start from the durable state after staging, without allocating a 64 MiB
	// fixture. No destination request has been sent yet.
	proof := old.proof
	proof.SHA256 = checksumBytes(old.data)
	work.Multipart = &MultipartCheckpoint{Preparing: &proof}
	if err := store.SaveMultipartProgress(ctx, *work); err != nil {
		t.Fatal(err)
	}
	// Simulate an older worker that blocked without checking for an admission.
	if err := store.Finish(ctx, *work, blocked("multipart_unsupported")); err != nil {
		t.Fatal(err)
	}
	worker := Worker{Store: store, Placement: APIPlacement{Client: unavailableMultipartPlacement{fixture}, ScratchDir: t.TempDir()}}
	var oldState, oldCode string
	if err := pool.QueryRow(ctx, "SELECT state,error_code FROM object_replication_work WHERE policy_id=$1 AND id=$2", policy.ID, work.Sequence).
		Scan(&oldState, &oldCode); err != nil || oldState != "blocked" || oldCode != "multipart_unsupported" || fixture.creates != 0 {
		t.Fatalf("fixture did not reject multipart before session creation: %s %s %d %v", oldState, oldCode, fixture.creates, err)
	}
	small := fixture.publish(ctx, t, "small-replacement", true)
	if err := store.Retry(ctx, policy.ID, work.Sequence); err != nil {
		t.Fatalf("manual retry: %v", err)
	}
	if _, err := worker.RunOnce(ctx, policy.ID); err != nil {
		t.Fatalf("run retry: %v", err)
	}
	worked, err := worker.RunOnce(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	var replacementState string
	if err := pool.QueryRow(ctx, "SELECT state FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2",
		policy.ID, small.version.ID).Scan(&replacementState); err != nil {
		t.Fatal(err)
	}
	if !worked || replacementState != "completed" || fixture.creates != 0 {
		t.Fatalf("small replacement stayed %s after manual retry, worker claimed=%t", replacementState, worked)
	}
}

func TestMultipartUnsupportedRecoversPreviouslyAdmittedSession(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	fixture := newMultipartFixture(t, newFixturePlacement(t, pool, policy, account, app))
	old := fixture.publish(ctx, t, "prepared-multipart", true)
	mustExec(t, pool, "UPDATE object_replication_work SET size_bytes=$1 WHERE policy_id=$2 AND source_version_id=$3",
		singlePutLimit+1, policy.ID, old.version.ID)
	work, err := store.Claim(ctx, policy.ID)
	if err != nil || work == nil {
		t.Fatalf("could not claim work: %+v %v", work, err)
	}
	proof := old.proof
	proof.SHA256 = checksumBytes(old.data)
	work.Multipart = &MultipartCheckpoint{Preparing: &proof}
	if err := store.SaveMultipartProgress(ctx, *work); err != nil {
		t.Fatal(err)
	}
	healthy := APIPlacement{Client: fixture, ScratchDir: t.TempDir()}
	if _, err := healthy.BeginMultipart(ctx, *work, proof); err == nil || fixture.creates != 1 {
		t.Fatalf("fixture did not admit an upload and lose its response: %d %v", fixture.creates, err)
	}
	fixture.session.State = "initiating"
	if err := store.Finish(ctx, *work, retry("multipart_creation_pending")); err != nil {
		t.Fatal(err)
	}
	restricted := APIPlacement{Client: unavailableMultipartPlacement{fixture}, ScratchDir: t.TempDir()}
	worker := Worker{Store: store, Placement: restricted}
	if worked, err := worker.RunOnce(ctx, policy.ID); err != nil || !worked {
		t.Fatalf("could not resume prepared work: %t %v", worked, err)
	}
	var id, state, code string
	if err := pool.QueryRow(ctx, "SELECT coalesce(upload_id::text,''),state,error_code FROM object_replication_work WHERE policy_id=$1 AND id=$2",
		policy.ID, work.Sequence).Scan(&id, &state, &code); err != nil {
		t.Fatal(err)
	}
	if id != fixture.session.ID || state != "pending" || code != "multipart_session_pending" || fixture.creates != 1 {
		t.Fatalf("durable session was lost or replaced: id=%s state=%s code=%s creates=%d", id, state, code, fixture.creates)
	}
}

type limitedSinglePutFixture struct {
	*multipartFixture
	limit int64
}

func (f *limitedSinglePutFixture) ListObjectBuckets(ctx context.Context, app string) (api.ObjectBucketList, error) {
	catalog, err := f.multipartFixture.ListObjectBuckets(ctx, app)
	catalog.MaxSinglePutBytes = f.limit
	return catalog, err
}

func (f *limitedSinglePutFixture) SignBucketObject(ctx context.Context, app, bucket string, req api.ObjectSignRequest) (api.ObjectSignedRequest, error) {
	if req.Method == http.MethodPut && req.SizeBytes != nil && *req.SizeBytes > f.limit {
		f.t.Errorf("worker requested a signed PUT of %d bytes against a %d byte limit", *req.SizeBytes, f.limit)
		return api.ObjectSignedRequest{}, &api.APIError{Problem: api.Problem{Status: http.StatusBadRequest}}
	}
	return f.multipartFixture.SignBucketObject(ctx, app, bucket, req)
}

func TestReplicationUsesMultipartBelowPreferredPUTLimit(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	const key = "docs/file"
	const limit = 16 << 20
	f := newFixturePlacement(t, pool, policy, account, app)
	m := newMultipartFixture(t, f)
	client := &limitedSinglePutFixture{multipartFixture: m, limit: limit}
	placement := APIPlacement{Client: client, ScratchDir: t.TempDir()}
	worker := Worker{Store: store, Placement: placement}
	m.dropAcks = false
	payload := bytes.Repeat([]byte{'x'}, limit+1)
	f.publishBytes(ctx, t, "above-advertised-limit", true, payload)
	runRepairTestWorker(t, worker, policy.ID)

	original := m.session
	if original.State != "completed" || original.SizeBytes != int64(len(payload)) {
		t.Fatalf("worker did not complete the initial multipart copy: %+v", original)
	}
	delete(f.dst, original.VersionID)
	f.dstHead = ""
	m.session, m.dropAcks = api.ObjectMultipartUpload{}, true
	m.parts, m.partPuts = map[int32][]byte{}, map[int32]int{}

	repair := RepairRunner{Store: store, Placement: placement}
	req := RepairRequest{PolicyID: policy.ID, AuditID: completedMissingAudit(t, store, placement, policy.ID), Key: key}
	job, err := repair.Plan(ctx, req, true)
	if err != nil {
		t.Fatal(err)
	}
	runRepairTestWorker(t, worker, policy.ID)
	var size int64
	var prepared bool
	if err := pool.QueryRow(ctx, `
SELECT multipart_size_bytes, multipart_checkpoint ? 'preparing'
FROM object_replication_repairs WHERE id=$1 AND available_at='infinity'::timestamptz`, job.ID).Scan(&size, &prepared); err != nil || size != int64(len(payload)) || !prepared {
		t.Fatalf("small repair lost its multipart preparation: size=%d prepared=%t %v", size, prepared, err)
	}
	// Resume an already reserved upload even when the current catalog would
	// allow a single PUT for a fresh job.
	client.limit, m.dropAcks = singlePutLimit, false
	mustExec(t, pool, "UPDATE object_replication_repairs SET multipart_available_at=now() WHERE id=$1", job.ID)
	runRepairTestWorker(t, worker, policy.ID)
	repaired, err := repair.Plan(ctx, req, false)
	if err != nil || repaired.State != "completed" || repaired.TargetVersion == original.VersionID ||
		m.creates != 2 || !bytes.Equal(f.dst[repaired.TargetVersion].data, payload) {
		t.Fatalf("multipart repair did not resume its saved upload: %+v, sessions=%d, %v", repaired, m.creates, err)
	}

	damaged := f.dst[repaired.TargetVersion]
	damaged.data[0] ^= 1
	m.session = api.ObjectMultipartUpload{}
	m.parts, m.partPuts = map[int32][]byte{}, map[int32]int{}
	m.ifMatch, client.limit = damaged.version.ETag, limit
	mustExec(t, pool, "INSERT INTO object_version_references(id,bucket_id,object_key,native_version_id,versions_observed) VALUES($1,$2,$3,$4,true)",
		damaged.version.ID, policy.TargetBucket, key, "native-damaged")
	scrub := ScrubRunner{Store: store, Placement: placement}
	scrubID, err := scrub.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scrub.RunBatch(ctx, policy.ID, scrubID, int64(len(payload))+1); err != nil {
		t.Fatal(err)
	}
	corruption := CorruptionRepairRequest{PolicyID: policy.ID, ScrubID: scrubID, Key: key}
	job, err = repair.PlanCorruption(ctx, corruption, true)
	if err != nil {
		t.Fatal(err)
	}
	runRepairTestWorker(t, worker, policy.ID)
	repaired, err = repair.PlanCorruption(ctx, corruption, false)
	if err != nil || repaired.State != "completed" || m.creates != 3 ||
		!bytes.Equal(f.dst[repaired.TargetVersion].data, payload) || f.dst[damaged.version.ID].data[0] == payload[0] {
		t.Fatalf("small corruption repair did not complete through multipart and retain the old version: %+v, %v", repaired, err)
	}
	var nativeVersion string
	if err := pool.QueryRow(ctx, `
SELECT r.multipart_corruption_size_bytes,g.expected_native_version_id
FROM object_replication_repairs r JOIN object_replication_multipart_guards g ON g.upload_id=r.upload_id
WHERE r.id=$1`, job.ID).Scan(&size, &nativeVersion); err != nil || size != int64(len(payload)) || nativeVersion != "native-damaged" {
		t.Fatalf("small corruption repair lost its guarded journal: size=%d native=%q %v", size, nativeVersion, err)
	}
}

type noConditionalMultipartFixture struct {
	*limitedSinglePutFixture
}

func (f noConditionalMultipartFixture) ListObjectBuckets(ctx context.Context, app string) (api.ObjectBucketList, error) {
	catalog, err := f.limitedSinglePutFixture.ListObjectBuckets(ctx, app)
	for i := range catalog.Items {
		if catalog.Items[i].ID == f.policy.TargetBucket {
			catalog.Items[i].ConditionalMultipart = false
		}
	}
	return catalog, err
}

func TestSmallMultipartRepairUsesPUTAfterLimitRestored(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	fixture := newFixturePlacement(t, pool, policy, account, app)
	multipart := newMultipartFixture(t, fixture)
	client := &limitedSinglePutFixture{multipartFixture: multipart, limit: singlePutLimit}
	placement := APIPlacement{Client: noConditionalMultipartFixture{client}, ScratchDir: t.TempDir()}
	worker := Worker{Store: store, Placement: placement}
	const size = 17 << 20
	fixture.publishBytes(ctx, t, "recoverable-via-put", true, bytes.Repeat([]byte("x"), size))
	runRepairTestWorker(t, worker, policy.ID)
	fixture.mu.Lock()
	missing := fixture.dstHead
	delete(fixture.dst, missing)
	fixture.dstHead = ""
	fixture.mu.Unlock()
	if missing == "" || multipart.creates != 0 {
		t.Fatalf("original copy should use one PUT, target=%q creates=%d", missing, multipart.creates)
	}

	client.limit = 16 << 20
	repair := RepairRunner{Store: store, Placement: placement}
	req := RepairRequest{PolicyID: policy.ID, AuditID: completedMissingAudit(t, store, placement, policy.ID), Key: "docs/file"}
	job, err := repair.Plan(ctx, req, true)
	if err != nil {
		t.Fatal(err)
	}
	retryWithPUT := func(jobID string) {
		t.Helper()
		runRepairTestWorkerContext(ctx, t, worker, policy.ID)
		var code string
		var clean bool
		var multipartSize int64
		if err := pool.QueryRow(ctx, `
SELECT error_code, upload_id IS NULL AND payload_proof IS NULL
       AND multipart_checkpoint IS NULL AND multipart_corruption_checkpoint IS NULL,
       coalesce(multipart_size_bytes,multipart_corruption_size_bytes)
FROM object_replication_repairs WHERE id=$1`, jobID).Scan(&code, &clean, &multipartSize); err != nil || code != "multipart_unsupported" || !clean || multipart.creates != 0 || multipartSize != size {
			t.Fatalf("expected a block before any upload: code=%s clean=%t creates=%d size=%d err=%v",
				code, clean, multipart.creates, multipartSize, err)
		}
		client.limit = singlePutLimit
		if err := store.RetryRepair(ctx, policy.ID, jobID); err != nil {
			t.Fatal(err)
		}
		runRepairTestWorkerContext(ctx, t, worker, policy.ID)
		var restored bool
		if err := pool.QueryRow(ctx, `
SELECT state='completed' AND size_bytes=$2 AND multipart_size_bytes IS NULL AND multipart_corruption_size_bytes IS NULL
FROM object_replication_repairs WHERE id=$1`, jobID, size).Scan(&restored); err != nil || !restored {
			t.Fatalf("repair did not complete with ordinary PUT scheduling: restored=%t err=%v", restored, err)
		}
	}

	retryWithPUT(job.ID)
	got, err := repair.Plan(ctx, req, false)
	if err != nil || got.State != "completed" || got.TargetVersion == missing {
		t.Fatalf("missing replica should be replaced after the cap is restored: %+v, %v", got, err)
	}
	fixture.mu.Lock()
	damaged := fixture.dst[got.TargetVersion]
	damaged.data[0] ^= 1
	fixture.mu.Unlock()

	scrub := ScrubRunner{Store: store, Placement: placement}
	scrubID, err := scrub.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scrub.RunBatch(ctx, policy.ID, scrubID, size+1); err != nil {
		t.Fatal(err)
	}
	corruption := CorruptionRepairRequest{PolicyID: policy.ID, ScrubID: scrubID, Key: req.Key}
	job, err = repair.PlanCorruption(ctx, corruption, true)
	if err != nil {
		t.Fatal(err)
	}
	client.limit = 16 << 20
	retryWithPUT(job.ID)
	got, err = repair.PlanCorruption(ctx, corruption, false)
	if err != nil || got.State != "completed" || got.TargetVersion == damaged.version.ID {
		t.Fatalf("damaged replica should be replaced after the cap is restored: %+v, %v", got, err)
	}
}

func TestReplicationAcceptsOneShortFinalPart(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	fixture := newFixturePlacement(t, pool, policy, account, app)
	multipart := newMultipartFixture(t, fixture)
	multipart.dropAcks = false
	multipart.partSize = 4 << 20
	client := &limitedSinglePutFixture{multipartFixture: multipart, limit: 1 << 20}
	placement := APIPlacement{Client: client, ScratchDir: t.TempDir()}
	payload := bytes.Repeat([]byte("x"), 3<<20)
	source := fixture.publishBytes(ctx, t, "single-final-part", true, payload)
	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)
	var state, code, uploadID string
	var preparing bool
	if err := pool.QueryRow(ctx, `
SELECT state,error_code,coalesce(upload_id::text,''),coalesce(multipart_checkpoint ? 'preparing',false)
FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2`, policy.ID, source.version.ID).
		Scan(&state, &code, &uploadID, &preparing); err != nil {
		t.Fatal(err)
	}
	if multipart.creates != 1 || multipart.session.PartCount != 1 || multipart.session.PartSizeBytes != 4<<20 {
		t.Fatalf("test did not first admit a one-part layout: %+v", multipart.session)
	}
	if state != "completed" || code != "" || uploadID != multipart.session.ID || preparing ||
		multipart.partPuts[1] != 1 || !bytes.Equal(fixture.dst[multipart.session.VersionID].data, payload) {
		t.Fatalf("one final part should replicate: state=%s code=%s uploadID=%q preparing=%t parts sent=%v",
			state, code, uploadID, preparing, multipart.partPuts)
	}

	tooLarge := fixture.publishBytes(ctx, t, "needs-two-parts", true, bytes.Repeat([]byte("y"), 6<<20))
	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)
	if err := pool.QueryRow(ctx, `
SELECT state,error_code,upload_id IS NULL AND multipart_checkpoint IS NULL
FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2`, policy.ID, tooLarge.version.ID).
		Scan(&state, &code, &preparing); err != nil || state != "blocked" || code != "multipart_unsupported" || !preparing {
		t.Fatalf("impossible layout must block without an admitted attempt: state=%s code=%s empty=%t err=%v", state, code, preparing, err)
	}
}

type pacedReplicationPlacement struct {
	Placement
	deadline time.Duration
}

func (*pacedReplicationPlacement) CheckVersioning(context.Context, Policy) error {
	return nil
}

func (*pacedReplicationPlacement) SinglePutLimit(context.Context, Policy) (int64, error) {
	return singlePutLimit, nil
}

func (*pacedReplicationPlacement) Current(_ context.Context, _, bucket, _ string) (Version, error) {
	if bucket == "source" {
		return Version{ID: "source-version", ETag: `"source"`}, nil
	}
	return Version{}, nil
}

func (p *pacedReplicationPlacement) Stage(ctx context.Context, work Work) (StagedPayload, error) {
	deadline, _ := ctx.Deadline()
	p.deadline = time.Until(deadline)
	readTime := time.Duration(work.Size/api.MinObjectGatewayTransferBytesPerSecond) * time.Second
	timer := time.NewTimer(readTime)
	defer timer.Stop()
	select {
	case <-timer.C:
		return StagedPayload{}, errRevisionChanged
	case <-ctx.Done():
		return StagedPayload{}, ctx.Err()
	}
}

type pacedReplicationLease struct {
	Repository
	renewals int
	err      error
}

func (s *pacedReplicationLease) RenewTransferLease(context.Context, Work, time.Duration) error {
	s.renewals++
	return s.err
}

func TestPacedReplicationAllowsFullCopyWithRenewedLease(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int64
		want string
		err  error
	}{
		{name: "single PUT", size: singlePutLimit, want: "source_revision_mismatch"},
		{name: "multipart", size: MaxPilotObjectBytes, want: "source_revision_mismatch"},
		{name: "lease lost", size: MaxPilotObjectBytes, want: "source_read_failed", err: ErrLeaseLost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				placement := &pacedReplicationPlacement{}
				store := &pacedReplicationLease{err: tc.err}
				outcome := (Worker{Store: store, Placement: placement}).transfer(t.Context(), Work{
					Policy: Policy{SourceBucket: "source", TargetBucket: "target"},
					Key:    "docs/paced", SourceVersion: "source-version", ETag: `"source"`, Size: tc.size,
				})
				readTime := time.Duration(tc.size/api.MinObjectGatewayTransferBytesPerSecond) * time.Second
				if outcome.Code != tc.want || placement.deadline < 3*readTime || store.renewals == 0 {
					t.Fatalf("paced copy outcome=%+v deadline=%s renewals=%d", outcome, placement.deadline, store.renewals)
				}
				if tc.err != nil && store.renewals != 1 {
					t.Fatalf("copy continued to renew after lease loss: %d renewals", store.renewals)
				}
			})
		})
	}
}

type multipartOnlyTarget struct {
	*limitedSinglePutFixture
	signRejections int
}

func (f *multipartOnlyTarget) ListObjectBuckets(ctx context.Context, app string) (api.ObjectBucketList, error) {
	catalog, err := f.limitedSinglePutFixture.ListObjectBuckets(ctx, app)
	for i := range catalog.Items {
		if catalog.Items[i].ID == f.policy.TargetBucket {
			catalog.Items[i].SignedPutChecksumSHA256 = false
		}
	}
	return catalog, err
}

func (f *multipartOnlyTarget) SignBucketObject(ctx context.Context, app, bucket string,
	req api.ObjectSignRequest,
) (api.ObjectSignedRequest, error) {
	if bucket == f.policy.TargetBucket && req.Method == http.MethodPut && req.ChecksumSHA256 != "" {
		f.signRejections++
		return api.ObjectSignedRequest{}, &api.APIError{Problem: api.Problem{
			Status: http.StatusNotImplemented, Code: "object_storage_unsupported",
		}}
	}
	return f.limitedSinglePutFixture.SignBucketObject(ctx, app, bucket, req)
}

func TestSmallCopyToMultipartOnlyTarget(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newFixturePlacement(t, pool, policy, account, app)
	m := newMultipartFixture(t, f)
	m.dropAcks = false
	client := &multipartOnlyTarget{limitedSinglePutFixture: &limitedSinglePutFixture{multipartFixture: m, limit: singlePutLimit}}
	placement := APIPlacement{Client: client, ScratchDir: t.TempDir()}
	payload := bytes.Repeat([]byte("x"), 3<<20)
	source := f.publishBytes(ctx, t, "multipart-only-replica", true, payload)
	worker := Worker{Store: store, Placement: placement}
	runRepairTestWorker(t, worker, policy.ID)
	var state, code string
	if err := pool.QueryRow(ctx, "SELECT state,error_code FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2",
		policy.ID, source.version.ID).Scan(&state, &code); err != nil || state != "completed" ||
		m.creates != 1 || client.signRejections != 0 || !bytes.Equal(f.dst[m.session.VersionID].data, payload) {
		t.Fatalf("small object should use multipart on this target: state=%s code=%s creates=%d sign rejections=%d err=%v",
			state, code, m.creates, client.signRejections, err)
	}

	empty := f.publishBytes(ctx, t, "empty-source", true, nil)
	runRepairTestWorker(t, worker, policy.ID)
	if err := pool.QueryRow(ctx, "SELECT state,error_code FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2",
		policy.ID, empty.version.ID).Scan(&state, &code); err != nil || state != "blocked" ||
		code != "signed_put_unsupported" || m.creates != 1 || client.signRejections != 0 {
		t.Fatalf("empty object should report missing signed PUT support without an upload: state=%s code=%s err=%v", state, code, err)
	}
}
