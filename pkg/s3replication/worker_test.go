package s3replication

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

const fixtureTables = `
CREATE TABLE accounts(id uuid PRIMARY KEY);
CREATE TABLE apps(id uuid PRIMARY KEY,account_id uuid NOT NULL,slug text NOT NULL,status text NOT NULL);
CREATE TABLE object_buckets(
  id uuid PRIMARY KEY,account_id uuid NOT NULL,app_id uuid NOT NULL,scope text NOT NULL,
  backend_id text NOT NULL,backend_fingerprint text NOT NULL,state text NOT NULL,public_read boolean NOT NULL
);
CREATE TABLE object_bucket_versioning(bucket_id uuid PRIMARY KEY,state text NOT NULL,observed_status text NOT NULL);
CREATE TABLE object_upload_completions(
  id uuid PRIMARY KEY,account_id uuid,app_id uuid,bucket_id uuid,object_key text,bytes bigint,
  etag text,status text,write_phase text,version_id text
);
CREATE TABLE object_storage_multipart_uploads(
  id uuid PRIMARY KEY,account_id uuid,app_id uuid,bucket_id uuid,object_key text,size_bytes bigint,
  state text,completion_etag text,completion_version_id text,
  completion_dispatched boolean NOT NULL DEFAULT false,lease_token text,object_metadata jsonb NOT NULL DEFAULT '{}',
  fixed_admission boolean NOT NULL DEFAULT false,part_count integer NOT NULL DEFAULT 0
);
CREATE TABLE object_version_references(
  id uuid PRIMARY KEY,bucket_id uuid NOT NULL,object_key text NOT NULL,native_version_id text NOT NULL,versions_observed boolean NOT NULL
);
CREATE TABLE object_deletions(
  id uuid PRIMARY KEY, bucket_id uuid NOT NULL, object_key text NOT NULL, selector text NOT NULL DEFAULT '',
  state text NOT NULL, provider_status text NOT NULL DEFAULT 'Enabled', delete_marker boolean NOT NULL DEFAULT false,
  version_id text NOT NULL DEFAULT '', lifecycle_scan_id uuid
);
CREATE TABLE event_fanout_outbox(account_id uuid,source text,event_id text,event_type text,event_data jsonb);
`

func replicationTestDB(t *testing.T) (*pgxpool.Pool, string, string, Policy) {
	t.Helper()
	return replicationTestFixture(t, pgtest.OpenDatabase(t))
}

func replicationTestFixture(t *testing.T, pool *pgxpool.Pool) (*pgxpool.Pool, string, string, Policy) {
	t.Helper()
	ctx := t.Context()
	if _, err := pool.Exec(ctx, fixtureTables); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{
		"20261217094921010_object_replication_pilot.sql",
		"20261217094921020_object_replication_capture.sql",
		"20261217094921030_object_replication_multipart.sql",
		"20261217094921040_object_replication_backfill.sql",
		"20261217094921050_object_replication_delete_markers.sql",
		"20261217094921060_object_replication_marker_guard.sql",
		"20261217094921070_object_replication_marker_validate.sql",
		"20261217094921080_object_replication_observations.sql",
		"20261217094921090_object_replication_retry_state.sql",
		"20261217094921100_object_replication_audits.sql",
		"20261217094921110_object_replication_repairs.sql",
		"20261217094921120_object_replication_multipart_repairs.sql",
		"20261217094921130_object_replication_repair_observations.sql",
		"20261217094921150_object_replication_audit_schedules.sql",
		"20261217094921160_object_replication_source_audits.sql",
		"20261217094921170_object_replication_source_audit_schedules.sql",
		"20261217094921180_object_replication_scrubs.sql",
		"20261217094921190_object_replication_scrub_schedules.sql",
		"20261217094921200_object_replication_corruption_repairs.sql",
		"20261217094921210_object_replication_corruption_repairs_validate.sql",
		"20261217094921220_object_replication_multipart_corruption_repairs.sql",
		"20261217094921230_object_replication_multipart_corruption_repairs_validate.sql",
		"20261217094921240_object_replication_repair_preview_schedules.sql",
		"20261217094921250_object_replication_auto_repair_schedules.sql",
		"20261217094921260_object_replication_integrity_findings.sql",
		"20261217094921280_object_replication_source_audit_windows.sql",
		"20261217094921290_object_replication_source_audit_evidence.sql",
		"20261217094921300_object_replication_source_open_gaps.sql",
		"20261217094921310_object_replication_advertised_put_limit.sql",
		"20261217094921311_object_replication_advertised_put_limit_validate.sql",
	} {
		migration, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(migration), "-- +goose Down")
		for range 2 {
			if _, err := pool.Exec(ctx, up); err != nil {
				t.Fatalf("replication migration %s: %v", file, err)
			}
		}
	}
	account, app := uuid.NewString(), uuid.NewString()
	p := Policy{
		ID: uuid.NewString(), APIBase: "https://staging.example.test", App: "demo", Prefix: "docs/",
		SourceBucket: uuid.NewString(), TargetBucket: uuid.NewString(),
	}
	mustExec(t, pool, "INSERT INTO accounts VALUES($1)", account)
	mustExec(t, pool, "INSERT INTO apps VALUES($1,$2,$3,'active')", app, account, p.App)
	for i, bucket := range []string{p.SourceBucket, p.TargetBucket} {
		backend := []string{"source-s3", "target-s3"}[i]
		mustExec(t, pool, "INSERT INTO object_buckets VALUES($1,$2,$3,'demo-scope',$4,$5,'ready',false)", bucket, account, app, backend, strings.Repeat(backend, 4))
		mustExec(t, pool, "INSERT INTO object_bucket_versioning VALUES($1,'ready','Enabled')", bucket)
	}
	return pool, account, app, p
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	mustExecContext(t.Context(), t, pool, sql, args...)
}

func mustExecContext(ctx context.Context, t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

type fixtureObject struct {
	version Version
	data    []byte
	proof   Proof
}

type fixturePlacement struct {
	objectClient
	t              *testing.T
	pool           *pgxpool.Pool
	policy         Policy
	account, appID string
	source, target *httptest.Server
	mu             sync.Mutex
	src, dst       map[string]fixtureObject
	srcHead        string
	dstHead        string
	puts           int
}

func newFixturePlacement(t *testing.T, pool *pgxpool.Pool, p Policy, account, app string) *fixturePlacement {
	f := &fixturePlacement{t: t, pool: pool, policy: p, account: account, appID: app, src: map[string]fixtureObject{}, dst: map[string]fixtureObject{}}
	f.source = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.serveVersion(w, r, f.src)
	}))
	f.target = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodGet {
			f.serveVersion(w, r, f.dst)
			return
		}
		prior := f.dst[f.dstHead].version
		if (prior.ETag == "" && r.Header.Get("If-None-Match") != "*") ||
			(prior.ETag != "" && r.Header.Get("If-Match") != prior.ETag) ||
			r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			f.t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		version := Version{ID: uuid.NewString(), ETag: `"dest-` + uuid.NewString() + `"`}
		proof := Proof{
			ObjectHTTPMetadata: api.ObjectHTTPMetadata{
				ContentType: r.Header.Get("Content-Type"), ContentLanguage: r.Header.Get("Content-Language"),
			},
			UserMetadata: map[string]string{"team": r.Header.Get("X-Amz-Meta-Team")},
			Tags:         map[string]string{"purpose": strings.TrimPrefix(r.Header.Get("X-Amz-Tagging"), "purpose=")},
		}
		f.dst[version.ID], f.dstHead = fixtureObject{version, data, proof}, version.ID
		f.puts++
		_, err = f.pool.Exec(r.Context(), `UPDATE object_upload_completions
SET status='completed',write_phase='settled',version_id=$2,etag=$3 WHERE id=$1`,
			r.URL.Query().Get("upload"), version.ID, version.ETag)
		if err != nil {
			f.t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		// The provider committed and the durable receipt recorded the exact
		// version, but the signed upload response never reaches the worker.
		conn, _, hijackErr := w.(http.Hijacker).Hijack()
		if hijackErr != nil {
			f.t.Error(hijackErr)
			return
		}
		_ = conn.Close()
	}))
	t.Cleanup(f.source.Close)
	t.Cleanup(f.target.Close)
	return f
}

func (f *fixturePlacement) serveVersion(w http.ResponseWriter, r *http.Request, objects map[string]fixtureObject) {
	object, found := objects[r.URL.Query().Get("version")]
	if !found || r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("Authorization") != "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("ETag", object.version.ETag)
	w.Header().Set("X-Amz-Version-Id", object.version.ID)
	_, _ = w.Write(object.data)
}

func (f *fixturePlacement) BaseURL() string { return f.policy.APIBase }

func (f *fixturePlacement) ListObjectBuckets(context.Context, string) (api.ObjectBucketList, error) {
	return api.ObjectBucketList{
		Enabled: true, MaxUploadBytes: MaxPilotObjectBytes, MaxSinglePutBytes: singlePutLimit,
		Items: []api.ObjectBucket{{ID: f.policy.TargetBucket, State: "ready", SignedPutChecksumSHA256: true}},
	}, nil
}

func (f *fixturePlacement) GetObjectBucketVersioning(context.Context, string, string) (api.ObjectBucketVersioning, error) {
	return api.ObjectBucketVersioning{State: "ready", DesiredStatus: "Enabled", ObservedStatus: "Enabled"}, nil
}

func (f *fixturePlacement) ListObjectBucketVersions(_ context.Context, _, bucket string, req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	objects, id := f.dst, f.dstHead
	if bucket == f.policy.SourceBucket {
		objects, id = f.src, f.srcHead
	}
	if id == "" {
		return api.ObjectVersionList{}, nil
	}
	if req.Limit == 1 {
		objects = map[string]fixtureObject{id: objects[id]}
	}
	page := api.ObjectVersionList{}
	for version, object := range objects {
		page.Items = append(page.Items, api.ObjectVersion{Key: req.Prefix, IsLatest: version == id,
			VersionID: version, DeleteMarker: object.version.Deleted, ETag: object.version.ETag, SizeBytes: int64(len(object.data))})
	}
	return page, nil
}

func (f *fixturePlacement) BatchBucketObjectSyncHeadWithTags(_ context.Context, _, bucket string, req api.ObjectSyncHeadBatchRequest,
	_ api.ObjectSyncHeadTagScope,
) (api.ObjectSyncHeadBatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	target := req.Entries[0]
	objects := f.dst
	if bucket == f.policy.SourceBucket {
		objects = f.src
	}
	batch := api.ObjectSyncHeadBatch{
		HTTPMetadataSupported: true, EncodingAndLanguageSupported: true, UserMetadataSupported: true, TagsSupported: true,
	}
	object, found := objects[target.VersionID]
	row := api.ObjectSyncHeadResult{ObjectSyncHeadTarget: target, Status: api.ObjectSyncHeadMissing}
	if found {
		n := int64(len(object.data))
		row.Status, row.ETag, row.SizeBytes = api.ObjectSyncHeadObserved, object.version.ETag, &n
		row.HTTPMetadata, row.UserMetadata, row.Tags = &object.proof.ObjectHTTPMetadata, object.proof.UserMetadata, object.proof.Tags
	}
	batch.Entries = []api.ObjectSyncHeadResult{row}
	return batch, nil
}

func (f *fixturePlacement) SignBucketObject(ctx context.Context, _, bucket string, r api.ObjectSignRequest) (api.ObjectSignedRequest, error) {
	signed := api.ObjectSignedRequest{Method: r.Method, ExpiresAt: time.Now().Add(time.Minute)}
	if r.Method == http.MethodGet {
		server := f.target
		if bucket == f.policy.SourceBucket {
			server = f.source
		}
		signed.URL = server.URL + "/?" + url.Values{"version": {r.VersionID}}.Encode()
		return signed, nil
	}
	signed.UploadID = uuid.NewString()
	signed.URL = f.target.URL + "/?" + url.Values{"upload": {signed.UploadID}}.Encode()
	signed.Headers = map[string]string{
		"Content-Type": r.ContentType, "Content-Language": r.ContentLanguage,
		"X-Amz-Meta-Team": r.Metadata["team"], "X-Amz-Tagging": "purpose=" + r.Tags["purpose"],
		"X-Amz-Checksum-Sha256": r.ChecksumSHA256,
	}
	if r.IfMatch != "" {
		signed.Headers["If-Match"] = r.IfMatch
	} else {
		signed.Headers["If-None-Match"] = r.IfNoneMatch
	}
	_, err := f.pool.Exec(ctx, `
INSERT INTO object_upload_completions VALUES($1,$2,$3,$4,$5,$6,'','pending','prepared','')`,
		signed.UploadID, f.account, f.appID, bucket, r.Key, *r.SizeBytes)
	return signed, err
}

func (f *fixturePlacement) publish(ctx context.Context, t *testing.T, name string, visible bool) fixtureObject {
	return f.publishBytes(ctx, t, name, visible, []byte(name))
}

func (f *fixturePlacement) publishBytes(ctx context.Context, t *testing.T, name string, visible bool, payload []byte) fixtureObject {
	t.Helper()
	v := Version{ID: uuid.NewString(), ETag: `"` + name + `"`}
	object := fixtureObject{version: v, data: payload, proof: Proof{
		ObjectHTTPMetadata: api.ObjectHTTPMetadata{ContentType: "text/plain", ContentLanguage: "en-US"},
		UserMetadata:       map[string]string{"team": "storage"}, Tags: map[string]string{"purpose": "fixture"},
	}}
	f.mu.Lock()
	f.src[v.ID] = object
	if visible {
		f.srcHead = v.ID
	}
	f.mu.Unlock()
	receipt := uuid.NewString()
	size := int64(len(object.data))
	key := "docs/file"
	mustExecContext(ctx, t, f.pool, "INSERT INTO object_upload_completions VALUES($1,$2,$3,$4,$5,$6,$7,'completed','settled',$8)",
		receipt, f.account, f.appID, f.policy.SourceBucket, key, size, v.ETag, v.ID)
	data, err := json.Marshal(api.ObjectStorageEvent{ReceiptID: receipt, AppID: f.appID, BucketID: f.policy.SourceBucket,
		Key: key, VersionID: v.ID, ETag: v.ETag, SizeBytes: &size})
	if err != nil {
		t.Fatal(err)
	}
	// The second delivery cannot create another work record.
	for range 2 {
		mustExecContext(ctx, t, f.pool, "INSERT INTO event_fanout_outbox VALUES($1,'gregale.storage',$2,'object.created',$3)",
			f.account, "write:"+receipt, data)
	}
	return object
}

type interruptedFinish struct{ Store }

func (interruptedFinish) Finish(context.Context, Work, Outcome) error {
	return errors.New("worker stopped before committing the replication result")
}

func TestReplicateVersionAfterLostWorkerAndLateDelivery(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	if err := store.Enroll(t.Context(), policy); err != nil {
		t.Fatal(err)
	}
	reversed := policy
	reversed.ID = uuid.NewString()
	reversed.SourceBucket, reversed.TargetBucket = reversed.TargetBucket, reversed.SourceBucket
	if err := store.Enroll(t.Context(), reversed); err == nil {
		t.Fatal("enrolled a reverse policy over the same buckets")
	}
	f := newFixturePlacement(t, pool, policy, account, app)
	first := f.publish(t.Context(), t, "first", true)
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	firstWorker := Worker{Store: interruptedFinish{store}, Placement: placement}
	if worked, err := firstWorker.RunOnce(t.Context(), policy.ID); !worked || err == nil {
		t.Fatalf("expected interruption after writing: %t, %v", worked, err)
	}
	f.mu.Lock()
	puts := f.puts
	f.mu.Unlock()
	if puts != 1 {
		t.Fatalf("expected one committed write before the process stopped, got %d", puts)
	}
	mustExec(t, pool, "UPDATE object_replication_policies SET lease_until=now()-interval '1 second' WHERE id=$1", policy.ID)
	replacement := Worker{Store: store, Placement: placement}
	if worked, err := replacement.RunOnce(t.Context(), policy.ID); !worked || err != nil {
		t.Fatalf("resume did not reconcile the saved receipt: %t %v", worked, err)
	}
	status, err := store.Status(t.Context(), policy.ID)
	if err != nil || status.Completed != 1 || status.Pending != 0 || status.LastVerified == nil {
		t.Fatalf("expected one verified copy after resume: %+v %v", status, err)
	}
	f.mu.Lock()
	puts, copied := f.puts, f.dst[f.dstHead]
	f.mu.Unlock()
	if puts != 1 || !bytes.Equal(copied.data, first.data) {
		t.Fatal("replay repeated the destination write")
	}
	latest := f.publish(t.Context(), t, "next", true)
	f.publish(t.Context(), t, "late-older-event", false)
	for range 2 {
		if worked, err := replacement.RunOnce(t.Context(), policy.ID); !worked || err != nil {
			t.Fatalf("queued overwrite or late event failed: %t %v", worked, err)
		}
	}
	status, err = store.Status(t.Context(), policy.ID)
	if err != nil || status.Completed != 2 || status.Superseded != 1 || status.Pending != 0 || status.Blocked != 0 {
		t.Fatalf("unexpected replication status: %+v %v", status, err)
	}
	f.mu.Lock()
	copiedHead := f.dstHead
	copied, puts = f.dst[copiedHead], f.puts
	competing := copied
	competing.version.ID = uuid.NewString()
	f.dst[competing.version.ID], f.dstHead = competing, competing.version.ID
	f.mu.Unlock()
	if puts != 2 || !bytes.Equal(copied.data, latest.data) {
		t.Fatal("late delivery replaced the newer destination object")
	}
	third := f.publish(t.Context(), t, "third", true)
	if worked, err := replacement.RunOnce(t.Context(), policy.ID); !worked || err != nil {
		t.Fatalf("could not observe a competing destination version: %t %v", worked, err)
	}
	status, err = store.Status(t.Context(), policy.ID)
	if err != nil || status.Blocked != 1 || len(status.Failures) != 1 || status.Failures[0].Code != "destination_conflict" ||
		status.Failures[0].Disposition != "conflict" || status.Failures[0].NextRetryAt != nil {
		t.Fatalf("expected a conflict on an unowned destination version with the same ETag: %+v %v", status, err)
	}
	f.mu.Lock()
	puts, visible := f.puts, f.dstHead
	f.dstHead = copiedHead
	f.mu.Unlock()
	if puts != 2 || visible != competing.version.ID {
		t.Fatal("replication overwrote the competing destination")
	}
	if err := store.Retry(t.Context(), policy.ID, status.Failures[0].ID); err != nil {
		t.Fatal(err)
	}
	if worked, err := replacement.RunOnce(t.Context(), policy.ID); !worked || err != nil {
		t.Fatalf("retry failed after resolving the conflict: %t %v", worked, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.puts != 3 || !bytes.Equal(f.dst[f.dstHead].data, third.data) {
		t.Fatal("retry did not publish the expected next version")
	}
}

func TestReplicationCaptureRollsBackAndRequiresCommittedReceipt(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	ctx := t.Context()
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	receipt, version := uuid.NewString(), uuid.NewString()
	size := int64(5)
	data, err := json.Marshal(api.ObjectStorageEvent{ReceiptID: receipt, BucketID: policy.SourceBucket, AppID: app,
		Key: "docs/file", VersionID: version, ETag: `"stored"`, SizeBytes: &size})
	if err != nil {
		t.Fatal(err)
	}
	const event = "INSERT INTO event_fanout_outbox VALUES($1,'gregale.storage',$2,'object.created',$3)"
	mustExec(t, pool, event, account, "write:"+receipt, data)
	got, err := store.Status(ctx, policy.ID)
	if err != nil || got.Pending != 0 {
		t.Fatalf("event without a write receipt authorized replication: %+v %v", got, err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, "INSERT INTO object_storage_multipart_uploads VALUES($1,$2,$3,$4,'docs/file',5,'completed','\"stored\"',$5)",
		receipt, account, app, policy.SourceBucket, version); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, event, account, "multipart:"+receipt, data); err != nil {
		t.Fatal(err)
	}
	var captured int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM object_replication_work").Scan(&captured); err != nil || captured != 1 {
		t.Fatalf("multipart event did not capture work in its transaction: %d %v", captured, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	got, err = store.Status(ctx, policy.ID)
	if err != nil || got.Pending != 0 {
		t.Fatalf("rolled-back mutation left replication work: %+v %v", got, err)
	}
	if err := store.SetEnabled(ctx, policy.ID, false); err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, "INSERT INTO object_storage_multipart_uploads VALUES($1,$2,$3,$4,'docs/file',5,'completed','\"stored\"',$5)",
		receipt, account, app, policy.SourceBucket, version)
	mustExec(t, pool, event, account, "multipart:"+receipt, data)
	got, err = store.Status(ctx, policy.ID)
	if err != nil || got.Enabled || got.Pending != 1 || got.OldestPendingSeconds == nil {
		t.Fatalf("durable capture did not continue during pause: %+v %v", got, err)
	}
	if work, err := store.Claim(ctx, policy.ID); work != nil || err != nil {
		t.Fatalf("paused worker claimed work: %+v %v", work, err)
	}
	if err := store.SetEnabled(ctx, policy.ID, true); err != nil {
		t.Fatal(err)
	}
	work, err := store.Claim(ctx, policy.ID)
	if err != nil || work == nil || work.SourceVersion != version {
		t.Fatalf("resume did not recover captured work: %+v %v", work, err)
	}
}

func TestReplicationAllowsSmallReplacementOfOversizeSource(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	const key = "docs/replaced"
	large, err := seed.put(ctx, key, "", strings.NewReader("large object fixture"))
	if err != nil {
		t.Fatal(err)
	}
	// Model committed metadata for a >1 GiB object without allocating its body.
	// The worker checks the size limit before attempting to read any bytes.
	mustExec(t, pool, "UPDATE object_replication_work SET size_bytes=$1 WHERE policy_id=$2 AND source_version_id=$3",
		MaxPilotObjectBytes+1, policy.ID, large.ID)
	worker := Worker{Store: store, Placement: placement}
	if worked, err := worker.RunOnce(ctx, policy.ID); err != nil || !worked {
		t.Fatalf("could not process the oversized source work: %t %v", worked, err)
	}
	small, err := seed.put(ctx, key, large.ETag, strings.NewReader("small replacement"))
	if err != nil {
		t.Fatal(err)
	}
	worked, err := worker.RunOnce(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	var oldState, oldCode, replacementState string
	if err := pool.QueryRow(ctx, "SELECT state,error_code FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2", policy.ID, large.ID).
		Scan(&oldState, &oldCode); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT state FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2", policy.ID, small.ID).
		Scan(&replacementState); err != nil {
		t.Fatal(err)
	}
	if !worked || oldState != "superseded" || replacementState != "completed" {
		t.Fatalf("small current replacement never ran: worker claimed=%t, prior work=%s (%s), replacement=%s",
			worked, oldState, oldCode, replacementState)
	}
}
