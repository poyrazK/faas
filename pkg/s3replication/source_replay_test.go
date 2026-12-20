package s3replication

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSourceReplayCopiesMissedWriteAndClearsCoverageGap(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	if done, err := (BackfillRunner{Store: store, Placement: placement}).RunPage(ctx, policy.ID); err != nil || !done {
		t.Fatalf("empty baseline did not complete: %t, %v", done, err)
	}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	missed := publishSourceReplayGap(t, seed, "docs/missed")
	auditor := SourceAuditRunner{Store: store, Placement: placement}
	id, err := auditor.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := SourceReplayRequest{PolicyID: policy.ID, AuditID: id, Limit: 1}
	runner := SourceReplayRunner{Store: store, Placement: placement}
	if result, err := runner.PlanBatch(ctx, req, true); err == nil || result.AuditID != "" {
		t.Fatalf("incomplete audit admitted replay work: %+v, %v", result, err)
	}
	if done, err := auditor.RunPage(ctx, policy.ID, id); err != nil || !done {
		t.Fatalf("source audit did not complete: %t, %v", done, err)
	}
	before, err := store.SourceAuditReport(ctx, policy.ID, id, "")
	if err != nil || before.Gaps != 1 || len(before.Findings) != 1 || before.Findings[0].SourceVersionID != missed.ID {
		t.Fatalf("missed write did not appear in source audit: %+v, %v", before, err)
	}
	preview, err := runner.PlanBatch(ctx, req, false)
	if err != nil || preview.Apply || len(preview.Items) != 1 || preview.Items[0].Disposition != "eligible" ||
		preview.Items[0].SourceVersionID != missed.ID || preview.Items[0].SizeBytes == nil || *preview.Items[0].SizeBytes != missed.Size {
		t.Fatalf("unexpected replay preview: %+v, %v", preview, err)
	}
	status, err := store.Status(ctx, policy.ID)
	if err != nil || status.Pending != 0 || status.RepairQueue.Ready != 0 {
		t.Fatalf("preview should leave both queues empty: %+v, %v", status, err)
	}

	applied, err := runner.PlanBatch(ctx, req, true)
	if err != nil || !applied.Apply || len(applied.Items) != 1 || applied.Items[0].Disposition != "enqueued" ||
		applied.Items[0].WorkID <= 0 || applied.Items[0].WorkState != "pending" {
		t.Fatalf("apply did not enqueue the missed write: %+v, %v", applied, err)
	}
	workID := applied.Items[0].WorkID
	recaptureSourceReplayWrite(ctx, t, store, missed.ID)
	repeated, err := runner.PlanBatch(ctx, req, true)
	if err != nil || len(repeated.Items) != 1 || repeated.Items[0].Disposition != "existing" || repeated.Items[0].WorkID != workID {
		t.Fatalf("late capture or repeated apply lost replay identity: %+v, %v", repeated, err)
	}

	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)
	var count int
	var eventID, state, target string
	if err := pool.QueryRow(ctx, `SELECT count(*),min(event_id),min(state),min(target_version_id::text)
FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2`, policy.ID, missed.ID).
		Scan(&count, &eventID, &state, &target); err != nil || count != 1 || eventID != "source-replay:"+id+":"+missed.ID || state != "completed" {
		t.Fatalf("expected one verified replay with audit provenance: count=%d event=%q state=%q err=%v", count, eventID, state, err)
	}
	f.mu.Lock()
	history := f.buckets[policy.TargetBucket][missed.Key]
	f.mu.Unlock()
	if len(history) != 1 || history[0].version.ID != target || string(history[0].data) != missed.Key {
		t.Fatalf("expected one verified destination version for %s", missed.Key)
	}
	cleanID, err := auditor.Start(ctx, policy.ID)
	if err != nil || cleanID == id {
		t.Fatalf("could not start a fresh coverage audit: %s, %v", cleanID, err)
	}
	if done, err := auditor.RunPage(ctx, policy.ID, cleanID); err != nil || !done {
		t.Fatalf("fresh source audit did not complete: %t, %v", done, err)
	}
	clean, err := store.SourceAuditReport(ctx, policy.ID, cleanID, "")
	if err != nil || clean.Gaps != 0 || clean.Replicated != 1 || len(clean.Findings) != 0 {
		t.Fatalf("verified replay did not clear the source coverage gap: %+v, %v", clean, err)
	}
	if got := scrapeReplication(t, NewMetricsHandler(store), policy).value(t, "source_audit_keys", "state", "gap"); got != 0 {
		t.Fatalf("latest source audit still reported %v gaps", got)
	}
}

func TestSourceReplayConvergesWithLiveCaptureAndSkipsOverwrittenSource(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	late := publishSourceReplayGap(t, seed, "docs/late")
	old := publishSourceReplayGap(t, seed, "docs/overwritten")
	id := completedSourceReplayAudit(t, SourceAuditRunner{Store: store, Placement: placement}, policy.ID)
	req := SourceReplayRequest{PolicyID: policy.ID, AuditID: id, Limit: 1}
	runner := SourceReplayRunner{Store: store, Placement: placement}
	first, err := runner.PlanBatch(ctx, req, false)
	if err != nil || len(first.Items) != 1 || first.Items[0].Disposition != "eligible" || first.NextAfter != late.Key {
		t.Fatalf("first preview page did not expose its continuation: %+v, %v", first, err)
	}
	next := req
	next.After = first.NextAfter
	second, err := runner.PlanBatch(ctx, next, false)
	if err != nil || len(second.Items) != 1 || second.Items[0].Disposition != "eligible" || second.Items[0].Key != old.Key {
		t.Fatalf("second preview page should find the old approved version: %+v, %v", second, err)
	}
	if _, err := seed.put(ctx, old.Key, old.ETag, strings.NewReader("new version")); err != nil {
		t.Fatal(err)
	}

	var capturedID int64
	runner.Placement.Client = sourceAuditListing{objectClient: f, list: func(ctx context.Context, app, bucket string, req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
		listing, err := f.ListObjectBucketVersions(ctx, app, bucket, req)
		if req.Prefix == late.Key && bucket == policy.SourceBucket && capturedID == 0 {
			// This happens after replay has found no existing work, but
			// before its guarded insert selects the same version.
			recaptureSourceReplayWrite(ctx, t, store, late.ID)
			if err := pool.QueryRow(ctx, "SELECT id FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2", policy.ID, late.ID).Scan(&capturedID); err != nil {
				t.Fatal(err)
			}
		}
		return listing, err
	}}
	applied, err := runner.PlanBatch(ctx, req, true)
	if err != nil || capturedID == 0 || len(applied.Items) != 1 || applied.Items[0].Disposition != "existing" ||
		applied.Items[0].WorkID != capturedID || applied.NextAfter != late.Key {
		t.Fatalf("apply did not converge with the late live event: %+v, work=%d, %v", applied, capturedID, err)
	}

	skipped, err := runner.PlanBatch(ctx, next, true)
	if err != nil || len(skipped.Items) != 1 || skipped.Items[0].Disposition != "skipped" ||
		skipped.Items[0].Code != "source_changed" || skipped.Items[0].WorkID != 0 {
		t.Fatalf("apply used an overwritten source version: %+v, %v", skipped, err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2", policy.ID, old.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("stale source version was enqueued: %d, %v", count, err)
	}
}

func TestSourceReplayReturnsContinuationAfterPartialApply(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	first := publishSourceReplayGap(t, seed, "docs/first")
	second := publishSourceReplayGap(t, seed, "docs/second")
	id := completedSourceReplayAudit(t, SourceAuditRunner{Store: store, Placement: placement}, policy.ID)
	req := SourceReplayRequest{PolicyID: policy.ID, AuditID: id, Limit: 2}

	unavailable := placement
	unavailable.Client = sourceAuditListing{objectClient: f, list: func(ctx context.Context, app, bucket string, req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
		if req.Prefix == second.Key {
			return api.ObjectVersionList{}, errors.New("source placement unavailable")
		}
		return f.ListObjectBucketVersions(ctx, app, bucket, req)
	}}
	partial, err := (SourceReplayRunner{Store: store, Placement: unavailable}).PlanBatch(ctx, req, true)
	if !errors.Is(err, ErrSourceReplayIncomplete) || partial.NextAfter != first.Key ||
		len(partial.Items) != 1 || partial.Items[0].Disposition != "enqueued" {
		t.Fatalf("interrupted apply lost its committed outcome or cursor: %+v, %v", partial, err)
	}
	req.After = partial.NextAfter
	resumed, err := (SourceReplayRunner{Store: store, Placement: placement}).PlanBatch(ctx, req, true)
	if err != nil || len(resumed.Items) != 1 || resumed.Items[0].Key != second.Key || resumed.Items[0].Disposition != "enqueued" ||
		resumed.Items[0].WorkID == partial.Items[0].WorkID {
		t.Fatalf("resumed apply did not enqueue only the unresolved version: %+v, %v", resumed, err)
	}
}

func publishSourceReplayGap(t *testing.T, seed qualificationRun, key string) qualificationObject {
	t.Helper()
	object, err := seed.put(t.Context(), key, "", strings.NewReader(key))
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, seed.Store.Pool, "DELETE FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2", seed.policy.ID, object.ID)
	return object
}

func completedSourceReplayAudit(t *testing.T, runner SourceAuditRunner, policyID string) string {
	t.Helper()
	id, err := runner.Start(t.Context(), policyID)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := runner.RunPage(t.Context(), policyID, id); err != nil || !done {
		t.Fatalf("source audit did not complete: %t, %v", done, err)
	}
	return id
}

func recaptureSourceReplayWrite(ctx context.Context, t *testing.T, store Store, version string) {
	t.Helper()
	tag, err := store.Pool.Exec(ctx, `INSERT INTO event_fanout_outbox (account_id,source,event_id,event_type,event_data)
SELECT account_id,source,event_id,event_type,event_data FROM event_fanout_outbox
WHERE source='gregale.storage' AND event_type='object.created' AND event_data->>'version_id'=$1`, version)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("could not deliver the late source event: %v, %v", tag, err)
	}
}

func TestSourceReplayRearmsSupersededCurrentVersion(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	fixture := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: fixture, ScratchDir: t.TempDir()}
	worker := Worker{Store: store, Placement: placement}
	if done, err := (BackfillRunner{Store: store, Placement: placement}).RunPage(ctx, policy.ID); err != nil || !done {
		t.Fatalf("empty backfill: %t %v", done, err)
	}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	const key = "docs/reappeared"
	first, err := seed.put(ctx, key, "", strings.NewReader("first"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := seed.put(ctx, key, first.ETag, strings.NewReader("second"))
	if err != nil {
		t.Fatal(err)
	}
	runRepairTestWorker(t, worker, policy.ID)
	work, err := seed.readWork(ctx, key, first.ID)
	if err != nil || work.State != "superseded" {
		t.Fatalf("first version should be superseded before any copy: %+v %v", work, err)
	}
	if _, err := fixture.CreateObjectDeletion(ctx, policy.App, policy.SourceBucket, api.ObjectDeletionRequest{
		ID: uuid.NewString(), Key: key, VersionID: second.ID,
	}); err != nil {
		t.Fatal(err)
	}
	runRepairTestWorker(t, worker, policy.ID)
	current, err := placement.Current(ctx, policy.App, policy.SourceBucket, key)
	if err != nil || current.ID != first.ID {
		t.Fatalf("older version should be current again: %+v %v", current, err)
	}
	observed, err := placement.Current(ctx, policy.App, policy.TargetBucket, key)
	if err != nil || observed.ID != "" {
		t.Fatalf("replica should have no head: %+v %v", observed, err)
	}
	audit := SourceAuditRunner{Store: store, Placement: placement}
	id := completedSourceReplayAudit(t, audit, policy.ID)
	gaps, err := store.SourceOpenGaps(ctx, policy.ID, "")
	if err != nil || len(gaps.Findings) != 1 || gaps.Findings[0].SourceVersionID != first.ID {
		t.Fatalf("the returning version should be an open gap: %+v %v", gaps, err)
	}
	replay := SourceReplayRunner{Store: store, Placement: placement}
	req := SourceReplayRequest{PolicyID: policy.ID, AuditID: id, Limit: 1}
	preview, err := replay.PlanBatch(ctx, req, false)
	if err != nil || len(preview.Items) != 1 || preview.Items[0].Disposition != "eligible" {
		t.Fatalf("replay did not preview the confirmed gap: %+v %v", preview.Items, err)
	}
	var originalID int64
	if err := pool.QueryRow(ctx, "SELECT id FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2",
		policy.ID, first.ID).Scan(&originalID); err != nil {
		t.Fatal(err)
	}
	report, err := replay.PlanBatch(ctx, req, true)
	if err != nil || len(report.Items) != 1 || report.Items[0].Disposition != "enqueued" ||
		report.Items[0].WorkState != "pending" || report.Items[0].WorkID != originalID {
		t.Fatalf("replay did not rearm the original work: %+v %v", report.Items, err)
	}
	repeated, err := replay.PlanBatch(ctx, req, true)
	if err != nil || len(repeated.Items) != 1 || repeated.Items[0].Disposition != "existing" || repeated.Items[0].WorkID != originalID {
		t.Fatalf("repeated replay did not converge: %+v %v", repeated.Items, err)
	}
	runRepairTestWorker(t, worker, policy.ID)
	var event, state string
	if err := pool.QueryRow(ctx, "SELECT event_id,state FROM object_replication_work WHERE id=$1", originalID).
		Scan(&event, &state); err != nil || state != "completed" || event != "source-replay:"+id+":"+first.ID {
		t.Fatalf("resurrected work did not complete with replay provenance: event=%s state=%s err=%v", event, state, err)
	}
	completedSourceReplayAudit(t, audit, policy.ID)
	gaps, err = store.SourceOpenGaps(ctx, policy.ID, "")
	if err != nil || len(gaps.Findings) != 0 {
		t.Fatalf("confirmed replay did not clear coverage: %+v %v", gaps, err)
	}
}

type smallMultipartReplayCatalog struct {
	*qualificationFixture
}

func (f smallMultipartReplayCatalog) ListObjectBuckets(ctx context.Context, app string) (api.ObjectBucketList, error) {
	catalog, err := f.qualificationFixture.ListObjectBuckets(ctx, app)
	catalog.MaxSinglePutBytes = 1 << 20
	return catalog, err
}

func TestSourceReplayRearmsAbortedMultipart(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	fixture := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	fixture.dropAcks = true
	placement := APIPlacement{Client: smallMultipartReplayCatalog{fixture}, ScratchDir: t.TempDir()}
	worker := Worker{Store: store, Placement: placement}
	if done, err := (BackfillRunner{Store: store, Placement: placement}).RunPage(ctx, policy.ID); err != nil || !done {
		t.Fatalf("empty backfill: %t %v", done, err)
	}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	const key = "docs/multipart-reappeared"
	first, err := seed.put(ctx, key, "", strings.NewReader(strings.Repeat("a", 3<<20)))
	if err != nil {
		t.Fatal(err)
	}
	runRepairTestWorker(t, worker, policy.ID)
	if fixture.session.State != "active" {
		t.Fatalf("multipart session should remain active after lost create acknowledgement: %+v", fixture.session)
	}
	second, err := seed.put(ctx, key, first.ETag, strings.NewReader("temporarily current"))
	if err != nil {
		t.Fatal(err)
	}
	makeDue := "UPDATE object_replication_work SET available_at=now() WHERE policy_id=$1 AND source_version_id=$2"
	mustExec(t, pool, makeDue, policy.ID, first.ID)
	runRepairTestWorker(t, worker, policy.ID)
	if fixture.session.State != "aborted" {
		t.Fatalf("first attempt should have been aborted: %+v", fixture.session)
	}
	oldUpload := fixture.session.ID
	mustExec(t, pool, "UPDATE object_storage_multipart_uploads SET state='aborted',completion_etag='',completion_version_id='' WHERE id=$1", oldUpload)
	var proof, checkpoint []byte
	if err := pool.QueryRow(ctx, `
SELECT payload_proof,multipart_checkpoint FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2`,
		policy.ID, first.ID).Scan(&proof, &checkpoint); err != nil || proof == nil || checkpoint == nil {
		t.Fatalf("could not read the old attempt journal: %v", err)
	}
	mustExec(t, pool, makeDue, policy.ID, first.ID)
	runRepairTestWorker(t, worker, policy.ID)
	attempt, err := seed.readWork(ctx, key, first.ID)
	if err != nil || attempt.State != "superseded" || attempt.Upload != "" {
		t.Fatalf("terminal abort should clear its attempt journal: %+v %v", attempt, err)
	}
	// Older workers retained the attempt when marking the row superseded.
	mustExec(t, pool, `
UPDATE object_replication_work SET upload_id=$3,payload_proof=$4,multipart_checkpoint=$5
WHERE policy_id=$1 AND source_version_id=$2`, policy.ID, first.ID, oldUpload, proof, checkpoint)
	if _, err := fixture.CreateObjectDeletion(ctx, policy.App, policy.SourceBucket, api.ObjectDeletionRequest{
		ID: uuid.NewString(), Key: key, VersionID: second.ID,
	}); err != nil {
		t.Fatal(err)
	}
	runRepairTestWorker(t, worker, policy.ID)
	audit := SourceAuditRunner{Store: store, Placement: placement}
	id := completedSourceReplayAudit(t, audit, policy.ID)
	open, err := store.SourceOpenGaps(ctx, policy.ID, "")
	if err != nil || len(open.Findings) != 1 || open.Findings[0].SourceVersionID != first.ID {
		t.Fatalf("restored source version should be an open gap: %+v %v", open, err)
	}
	replay := SourceReplayRunner{Store: store, Placement: placement}
	req := SourceReplayRequest{PolicyID: policy.ID, AuditID: id, Limit: 1}
	mustExec(t, pool, "UPDATE object_storage_multipart_uploads SET state='active' WHERE id=$1", oldUpload)
	report, err := replay.PlanBatch(ctx, req, true)
	if err != nil || len(report.Items) != 1 || report.Items[0].Disposition != "existing" {
		t.Fatalf("replay must preserve an active attempt: %+v %v", report.Items, err)
	}
	mustExec(t, pool, "UPDATE object_storage_multipart_uploads SET state='aborted',completion_etag='',completion_version_id='' WHERE id=$1", oldUpload)
	preview, err := replay.PlanBatch(ctx, req, false)
	if err != nil || len(preview.Items) != 1 || preview.Items[0].Disposition != "eligible" {
		t.Fatalf("replay did not recognize the safely aborted attempt: %+v %v", preview.Items, err)
	}
	report, err = replay.PlanBatch(ctx, req, true)
	if err != nil || len(report.Items) != 1 || report.Items[0].Disposition != "enqueued" ||
		report.Items[0].WorkState != "pending" {
		t.Fatalf("replay did not rearm work for the aborted upload: %+v %v", report.Items, err)
	}
	// The fixture caches one session, so discard the aborted in-memory view
	// while keeping the durable receipt that the replay used.
	fixture.session, fixture.dropAcks = api.ObjectMultipartUpload{}, false
	fixture.parts = make(map[int32][]byte)
	runRepairTestWorker(t, worker, policy.ID)
	done, err := seed.readWork(ctx, key, first.ID)
	if err != nil || done.State != "completed" || done.Upload == oldUpload || done.TargetVersion == "" {
		t.Fatalf("replay did not verify a new multipart copy: %+v %v", done, err)
	}
}
