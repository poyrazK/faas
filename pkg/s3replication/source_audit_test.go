package s3replication

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

func TestReplicationSourceAuditFindsMissedCaptureAndResumes(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	backfill := BackfillRunner{Store: store, Placement: placement}
	if done, err := backfill.RunPage(ctx, policy.ID); err != nil || !done {
		t.Fatalf("empty baseline should finish backfill: %t, %v", done, err)
	}

	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	worker := Worker{Store: store, Placement: placement}
	const keys = auditPageSize + 1
	const missingKey = "docs/000"
	var missed qualificationObject
	for i := range keys {
		key := fmt.Sprintf("docs/%03d", i)
		object, err := seed.put(ctx, key, "", strings.NewReader(key))
		if err != nil {
			t.Fatal(err)
		}
		if key == missingKey {
			missed = object
			mustExec(t, pool, "DELETE FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2", policy.ID, object.ID)
			continue
		}
		runRepairTestWorker(t, worker, policy.ID)
	}

	destination := AuditRunner{Store: store, Placement: placement}
	destinationID, err := destination.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := destination.RunPage(ctx, policy.ID, destinationID); err != nil || !done {
		t.Fatalf("destination should have one clean audit page: %t, %v", done, err)
	}
	clean, err := store.AuditReport(ctx, policy.ID, destinationID, "")
	if err != nil || len(clean.Findings) != 0 || clean.KeysReviewed != keys-1 {
		t.Fatalf("destination should see only recorded replicas: %+v, %v", clean, err)
	}

	runner := SourceAuditRunner{Store: store, Placement: placement}
	id, err := runner.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := runner.RunPage(ctx, policy.ID, id); err != nil || done {
		t.Fatalf("first source page failed: %t, %v", done, err)
	}
	partial, err := store.SourceAuditReport(ctx, policy.ID, id, "")
	if err != nil || partial.CompletedAt != nil || partial.Pages != 1 ||
		partial.KeysReviewed != auditPageSize || partial.Gaps != 1 || len(partial.Findings) != 1 {
		t.Fatalf("unexpected source audit checkpoint: %+v, %v", partial, err)
	}
	snapshot := scrapeReplication(t, NewMetricsHandler(store), policy)
	if snapshot.value(t, "source_audit_keys", "state", "gap") != 0 || snapshot.value(t, "source_audit_after_backfill") != 0 {
		t.Fatal("unfinished source scans must never publish alerting evidence")
	}

	replacement := SourceAuditRunner{Store: Store{Pool: pool}, Placement: placement}
	resumedID, err := replacement.Start(ctx, policy.ID)
	if err != nil || resumedID != id {
		t.Fatalf("replacement started a different audit: %s, %v", resumedID, err)
	}
	for range 2 {
		if done, err := replacement.RunPage(ctx, policy.ID, resumedID); err != nil || !done {
			t.Fatalf("replacement should complete the saved scan idempotently: %t, %v", done, err)
		}
	}
	report, err := store.SourceAuditReport(ctx, policy.ID, id, "")
	if err != nil || report.CompletedAt == nil || report.Pages != 2 || report.KeysReviewed != keys ||
		report.Replicated != keys-1 || report.Gaps != 1 || len(report.Findings) != 1 ||
		report.Findings[0] != (SourceAuditFinding{Key: missingKey, SourceVersionID: missed.ID, Code: "gap"}) {
		t.Fatalf("source audit did not resume and report one exact-version gap: %+v, %v", report, err)
	}
	status, err := store.Status(ctx, policy.ID)
	if err != nil || status.Pending != 0 || status.RepairQueue.Ready != 0 || status.SourceAudit == nil || status.SourceAudit.Gaps != 1 {
		t.Fatalf("audit should report the gap while leaving both queues empty: %+v, %v", status, err)
	}
	snapshot = scrapeReplication(t, NewMetricsHandler(store), policy)
	if snapshot.value(t, "source_audit_keys", "state", "gap") != 1 ||
		snapshot.value(t, "source_audit_keys", "state", "replicated") != keys-1 ||
		snapshot.value(t, "source_audit_after_backfill") != 1 ||
		snapshot.value(t, "source_audit_last_completed_timestamp_seconds") <= 0 {
		t.Fatal("completed post-backfill scan should publish coverage and gap metrics")
	}
}

type sourceAuditListing struct {
	objectClient
	list func(context.Context, string, string, api.ObjectVersionListRequest) (api.ObjectVersionList, error)
}

func (l sourceAuditListing) ListObjectBucketVersions(ctx context.Context, app, bucket string, req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
	return l.list(ctx, app, bucket, req)
}

func TestSourceAuditRetainsGapUntilCurrentVersionIsVerified(t *testing.T) {
	pool, account, app, policy := replicationTestFixture(t, pgtest.Open(t))
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	const key = "docs/gap"
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	version, err := seed.put(ctx, key, "", strings.NewReader("source"))
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, "DELETE FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2", policy.ID, version.ID)

	runAudit := func(client objectClient) SourceAuditReport {
		t.Helper()
		audit := SourceAuditRunner{Store: store, Placement: APIPlacement{Client: client}}
		id, err := audit.Start(ctx, policy.ID)
		if err != nil {
			t.Fatal(err)
		}
		done := false
		for range 2 {
			if done, err = audit.RunPage(ctx, policy.ID, id); err != nil {
				t.Fatal(err)
			}
			if done {
				break
			}
		}
		if !done {
			t.Fatal("source audit did not complete")
		}
		report, err := store.SourceAuditReport(ctx, policy.ID, id, "")
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	first := runAudit(f)
	if first.Gaps != 1 {
		t.Fatalf("first audit did not record a gap: %+v", first)
	}
	historyOnly := sourceAuditListing{objectClient: f, list: func(context.Context, string, string, api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
		return api.ObjectVersionList{Items: []api.ObjectVersion{{Key: key, VersionID: version.ID}}}, nil
	}}
	movedHead := uuid.NewString()
	acrossBoundary := sourceAuditListing{objectClient: f, list: func(_ context.Context, _, _ string, req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
		if req.KeyMarker == "" {
			return api.ObjectVersionList{
				Items: []api.ObjectVersion{{Key: key, VersionID: version.ID}}, NextKeyMarker: key, NextVersionIDMarker: version.ID,
			}, nil
		}
		return api.ObjectVersionList{Items: []api.ObjectVersion{{Key: key, VersionID: movedHead, ETag: `"moved"`, IsLatest: true}}}, nil
	}}
	second := runAudit(acrossBoundary)
	open, err := store.SourceOpenGaps(ctx, policy.ID, "")
	if err != nil || len(open.Findings) != 1 || open.Findings[0].AuditID != first.ID ||
		second.Pages != 2 || second.Unverified != 1 || len(second.Findings) != 1 ||
		second.Findings[0] != (SourceAuditFinding{Key: key, SourceVersionID: version.ID, Code: "unverified"}) {
		t.Fatalf("historical listing retired the known gap: report=%+v open=%+v err=%v", second, open, err)
	}

	f.mu.Lock()
	delete(f.buckets[policy.SourceBucket], key)
	f.mu.Unlock()
	third := runAudit(historyOnly)
	open, err = store.SourceOpenGaps(ctx, policy.ID, "")
	if err != nil || len(open.Findings) != 0 || third.Unverified != 0 {
		t.Fatalf("confirmed absence did not retire the gap: report=%+v open=%+v err=%v", third, open, err)
	}
}

func TestReplicationSourceAuditRechecksSuspectedGaps(t *testing.T) {
	// Exercise audit publication in the same isolated-schema layout as boot tests.
	pool, account, app, policy := replicationTestFixture(t, pgtest.Open(t))
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	objects := make(map[string]qualificationObject)
	for _, key := range []string{"docs/queued", "docs/blocked", "docs/late-capture", "docs/overwritten", "docs/unavailable", "docs/gap", "docs/large"} {
		object, err := seed.put(ctx, key, "", strings.NewReader(key))
		if err != nil {
			t.Fatal(err)
		}
		objects[key] = object
		switch key {
		case "docs/queued":
		case "docs/blocked":
			mustExec(t, pool, "UPDATE object_replication_work SET state='blocked',finished_at=now() WHERE policy_id=$1 AND source_version_id=$2", policy.ID, object.ID)
		default:
			mustExec(t, pool, "DELETE FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2", policy.ID, object.ID)
		}
	}

	placement.Client = sourceAuditListing{objectClient: f, list: func(ctx context.Context, app, bucket string, req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
		if req.Limit == 1 {
			switch req.Prefix {
			case "docs/late-capture":
				object := objects[req.Prefix]
				mustExecContext(ctx, t, pool, `INSERT INTO object_replication_work
(policy_id,event_id,object_key,source_version_id,source_etag,size_bytes) VALUES ($1,'write:late-capture',$2,$3,$4,$5)`,
					policy.ID, object.Key, object.ID, object.ETag, object.Size)
			case "docs/overwritten":
				if _, err := seed.put(ctx, req.Prefix, objects[req.Prefix].ETag, strings.NewReader("new version")); err != nil {
					t.Fatal(err)
				}
			case "docs/unavailable":
				return api.ObjectVersionList{}, errors.New("source lookup failed")
			case "docs/queued", "docs/blocked", "docs/large":
				t.Fatalf("source audit performed an unnecessary recheck for %s", req.Prefix)
			}
			return f.ListObjectBucketVersions(ctx, app, bucket, req)
		}

		page, err := f.ListObjectBucketVersions(ctx, app, bucket, req)
		for i := range page.Items {
			if page.Items[i].Key == "docs/large" {
				page.Items[i].SizeBytes = MaxPilotObjectBytes + 1
			}
		}
		slices.Reverse(page.Items)
		return page, err
	}}
	runner := SourceAuditRunner{Store: store, Placement: placement}
	id, err := runner.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := runner.RunPage(ctx, policy.ID, id); err != nil || !done {
		t.Fatalf("source audit should finish with bounded errors: %t, %v", done, err)
	}
	report, err := store.SourceAuditReport(ctx, policy.ID, id, "")
	if err != nil || report.Gaps != 1 || report.Queued != 2 || report.Blocked != 1 || report.Unverified != 1 ||
		report.Deferred != 1 || report.CurrentSkipped != 1 || len(report.Findings) != 3 ||
		report.Findings[0].Key != "docs/gap" || report.Findings[0].Code != "gap" ||
		report.Findings[1].Key != "docs/overwritten" || report.Findings[1].Code != "deferred" ||
		report.Findings[2].Key != "docs/unavailable" || report.Findings[2].Code != "unverified" {
		t.Fatalf("received wrong coverage for changed, queued, or unverified source versions: %+v, %v", report, err)
	}
	// This report was completed before backfill finished; completing
	// backfill must not turn old findings into fresh alert inputs.
	mustExec(t, pool, "INSERT INTO object_replication_backfills (policy_id,completed_at) VALUES ($1,now())", policy.ID)
	snapshot := scrapeReplication(t, NewMetricsHandler(store), policy)
	if snapshot.value(t, "source_audit_keys", "state", "gap") != 1 || snapshot.value(t, "source_audit_after_backfill") != 0 {
		t.Fatal("pre-backfill report is visible but ineligible for source gap alerts")
	}

	interrupted, err := runner.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, "UPDATE object_replication_source_audits SET interrupted=true,completed_at=now() WHERE id=$1 AND pages=0", interrupted)
	snapshot = scrapeReplication(t, NewMetricsHandler(store), policy)
	if snapshot.value(t, "source_audit_keys", "state", "gap") != 0 || snapshot.value(t, "source_audit_after_backfill") != 1 {
		t.Fatal("a post-backfill audit must exclude pre-backfill gaps from its alert count")
	}
	open, err := store.SourceOpenGaps(ctx, policy.ID, "")
	want := SourceOpenGap{Key: "docs/gap", SourceVersionID: report.Findings[0].SourceVersionID, AuditID: id}
	if err != nil || !slices.Equal(open.Findings, []SourceOpenGap{want}) {
		t.Fatalf("the interrupted audit hid the older replay evidence: %+v, %v", open, err)
	}
	open, err = store.SourceOpenGaps(ctx, policy.ID, want.Key)
	if err != nil || len(open.Findings) != 0 {
		t.Fatalf("the existing policy should have an empty page after its last gap: %+v, %v", open, err)
	}
	if _, err := store.SourceOpenGaps(ctx, "3d257b28-92db-4de6-8906-96173dd0d4b0", ""); !errors.Is(err, ErrPolicyUnavailable) {
		t.Fatalf("the report should reject an unknown policy: %v", err)
	}
}

func TestReplicationSourceAuditCompletesWindowAndCarriesCursor(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	runner := SourceAuditRunner{Store: store, Placement: placement}
	appendKeys := func(start, count int) {
		t.Helper()
		for i := start; i < start+count; i++ {
			key := fmt.Sprintf("docs/%04d", i)
			object, err := seed.put(ctx, key, "", strings.NewReader(key))
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				mustExecContext(ctx, t, pool, "DELETE FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2", policy.ID, object.ID)
			}
		}
	}
	appendKeys(0, auditPageSize)
	id, err := runner.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, "UPDATE object_replication_source_audits SET started_at=now()-make_interval(secs=>$2) WHERE id=$1",
		id, int64((sourceAuditWindow+time.Minute)/time.Second))
	appendKeys(auditPageSize, auditPageSize)
	if done, err := runner.RunPage(ctx, policy.ID, id); err != nil || !done {
		t.Fatalf("window did not finish while new source keys were being appended: %t, %v", done, err)
	}
	first, err := store.SourceAuditReport(ctx, policy.ID, id, "")
	if err != nil || first.CompletedAt == nil || !first.Partial || first.KeysReviewed != auditPageSize ||
		first.Gaps != 1 || len(first.Findings) != 1 || first.Findings[0].Key != "docs/0000" {
		t.Fatalf("first segment should publish its confirmed gap and partial coverage: %+v, %v", first, err)
	}
	readiness := ReplicaReadinessReceipt{SourceAudit: &first.SourceAuditSummary, SnapshotAt: time.Now().UTC()}
	readiness.evaluateCoverage(2 * sourceAuditWindow)
	if readiness.CoverageState != "unknown" || !slices.Contains(readiness.CoverageReasons, "source_audit_partial") {
		t.Fatalf("partial source audit incorrectly attested full coverage: %+v", readiness)
	}
	replay, err := (SourceReplayRunner{Store: store, Placement: placement}).PlanBatch(ctx,
		SourceReplayRequest{PolicyID: policy.ID, AuditID: id, Limit: 1}, false)
	if err != nil || len(replay.Items) != 1 || replay.Items[0].Disposition != "eligible" {
		t.Fatalf("completed partial audit should make confirmed gaps available for replay: %+v, %v", replay, err)
	}

	next, err := runner.Start(ctx, policy.ID)
	if err != nil || next == id {
		t.Fatalf("start continuation with a new audit ID: %q, %v", next, err)
	}
	if done, err := runner.RunPage(ctx, policy.ID, next); err != nil || !done {
		t.Fatalf("continuation did not reach the end: %t, %v", done, err)
	}
	second, err := store.SourceAuditReport(ctx, policy.ID, next, "")
	if err != nil || !second.Partial || second.KeysReviewed != auditPageSize || len(second.Findings) != 0 {
		t.Fatalf("continuation should cover the remaining keys once: %+v, %v", second, err)
	}

	wrapped, err := runner.Start(ctx, policy.ID)
	if err != nil || wrapped == next {
		t.Fatalf("start new full audit after the continuation: %q, %v", wrapped, err)
	}
	for i := range 2 {
		if done, err := runner.RunPage(ctx, policy.ID, wrapped); err != nil || done != (i == 1) {
			t.Fatalf("full scan page %d: %t, %v", i, done, err)
		}
	}
	full, err := store.SourceAuditReport(ctx, policy.ID, wrapped, "")
	if err != nil || full.Partial || full.KeysReviewed != 2*auditPageSize {
		t.Fatalf("a fresh full scan should start from the beginning: %+v, %v", full, err)
	}
}

func TestPartialSourceAuditKeepsUnresolvedGapsVisible(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	backfill := BackfillRunner{Store: store, Placement: placement}
	if done, err := backfill.RunPage(ctx, policy.ID); err != nil || !done {
		t.Fatalf("empty baseline should finish backfill: %t %v", done, err)
	}
	mustExec(t, pool, "UPDATE object_replication_backfills SET completed_at=now()-interval '3 days' WHERE policy_id=$1", policy.ID)
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	runner := SourceAuditRunner{Store: store, Placement: placement}
	appendKeys := func(start, count int) {
		t.Helper()
		for i := start; i < start+count; i++ {
			key := fmt.Sprintf("docs/%04d", i)
			object, err := seed.put(ctx, key, "", strings.NewReader(key))
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				mustExecContext(ctx, t, pool, "DELETE FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2", policy.ID, object.ID)
			}
		}
	}
	appendKeys(0, auditPageSize)
	id, err := runner.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, "UPDATE object_replication_source_audits SET started_at=now()-make_interval(secs=>$2) WHERE id=$1",
		id, int64((sourceAuditWindow+time.Minute)/time.Second))
	appendKeys(auditPageSize, auditPageSize)
	if done, err := runner.RunPage(ctx, policy.ID, id); err != nil || !done {
		t.Fatalf("window did not finish while new source keys were being appended: %t, %v", done, err)
	}
	first, err := store.SourceAuditReport(ctx, policy.ID, id, "")
	if err != nil || first.CompletedAt == nil || !first.Partial || first.KeysReviewed != auditPageSize ||
		first.Gaps != 1 || len(first.Findings) != 1 || first.Findings[0].Key != "docs/0000" {
		t.Fatalf("first segment should publish its confirmed gap and partial coverage: %+v, %v", first, err)
	}
	readiness := ReplicaReadinessReceipt{SourceAudit: &first.SourceAuditSummary, SnapshotAt: time.Now().UTC()}
	readiness.evaluateCoverage(2 * sourceAuditWindow)
	if readiness.CoverageState != "unknown" || !slices.Contains(readiness.CoverageReasons, "source_audit_partial") {
		t.Fatalf("partial source audit incorrectly attested full coverage: %+v", readiness)
	}
	replay, err := (SourceReplayRunner{Store: store, Placement: placement}).PlanBatch(ctx,
		SourceReplayRequest{PolicyID: policy.ID, AuditID: id, Limit: 1}, false)
	if err != nil || len(replay.Items) != 1 || replay.Items[0].Disposition != "eligible" {
		t.Fatalf("completed partial audit should make confirmed gaps available for replay: %+v, %v", replay, err)
	}

	firstMetrics := scrapeReplication(t, NewMetricsHandler(store), policy)
	if firstMetrics.value(t, "source_audit_after_backfill") != 1 ||
		firstMetrics.value(t, "source_audit_keys", "state", "gap") != 1 {
		t.Fatal("first segment should publish an eligible gap to the alert")
	}
	next, err := runner.Start(ctx, policy.ID)
	if err != nil || next == id {
		t.Fatalf("start continuation with a new audit ID: %q, %v", next, err)
	}
	if done, err := runner.RunPage(ctx, policy.ID, next); err != nil || !done {
		t.Fatalf("continuation did not reach the end: %t, %v", done, err)
	}
	second, err := store.SourceAuditReport(ctx, policy.ID, next, "")
	if err != nil || !second.Partial || second.KeysReviewed != auditPageSize || len(second.Findings) != 0 {
		t.Fatalf("continuation should cover the remaining keys once: %+v, %v", second, err)
	}

	replay, err = (SourceReplayRunner{Store: store, Placement: placement}).PlanBatch(ctx,
		SourceReplayRequest{PolicyID: policy.ID, AuditID: id, Limit: 1}, false)
	if err != nil || len(replay.Items) != 1 || replay.Items[0].Disposition != "eligible" {
		t.Fatalf("the earlier gap unexpectedly resolved: %+v, %v", replay, err)
	}
	secondMetrics := scrapeReplication(t, NewMetricsHandler(store), policy)
	if got := secondMetrics.value(t, "source_audit_keys", "state", "gap"); got != 1 {
		t.Fatalf("continuation exported %v gaps even though the earlier key still has an eligible replay", got)
	}
	open, err := store.SourceOpenGaps(ctx, policy.ID, "")
	want := SourceOpenGap{Key: first.Findings[0].Key, SourceVersionID: first.Findings[0].SourceVersionID, AuditID: id}
	if err != nil || len(open.Findings) != 1 || open.Findings[0] != want || open.NextAfter != "" {
		t.Fatalf("open gap report lost the original replay audit: %+v, %v", open, err)
	}
	if _, err := (SourceReplayRunner{Store: store, Placement: placement}).PlanBatch(ctx,
		SourceReplayRequest{PolicyID: policy.ID, AuditID: id, Limit: 1}, true); err != nil {
		t.Fatal(err)
	}
	wrapped, err := runner.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if done, err := runner.RunPage(ctx, policy.ID, wrapped); err != nil || done != (i == 1) {
			t.Fatalf("recheck page %d: %t, %v", i, done, err)
		}
	}
	if got := scrapeReplication(t, NewMetricsHandler(store), policy).value(t, "source_audit_keys", "state", "gap"); got != 0 {
		t.Fatalf("conclusively rechecked gap is still exported: %v", got)
	}
	open, err = store.SourceOpenGaps(ctx, policy.ID, "")
	if err != nil || len(open.Findings) != 0 {
		t.Fatalf("open gap report retained the resolved finding: %+v, %v", open, err)
	}
}

func TestExpiredSourceAuditPublishesSavedGapAfterListingError(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	backfill := BackfillRunner{Store: store, Placement: placement}
	if done, err := backfill.RunPage(ctx, policy.ID); err != nil || !done {
		t.Fatalf("empty baseline should finish backfill: %t %v", done, err)
	}
	if err := store.ConfigureSourceAuditSchedule(ctx, policy.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, "UPDATE object_replication_backfills SET completed_at=now()-interval '3 days' WHERE policy_id=$1", policy.ID)
	mustExec(t, pool, "UPDATE object_replication_source_audit_schedules SET configured_at=now()-interval '2 days' WHERE policy_id=$1", policy.ID)
	const deadlineMetric = "source_audit_freshness_deadline_timestamp_seconds"
	deadline := scrapeReplication(t, NewMetricsHandler(store), policy).value(t, deadlineMetric)
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	gap, err := seed.put(ctx, "docs/a", "", strings.NewReader("gap"))
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, "DELETE FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2", policy.ID, gap.ID)
	if _, err := seed.put(ctx, "docs/b", "", strings.NewReader("pending")); err != nil {
		t.Fatal(err)
	}
	failed := false
	placement.Client = sourceAuditListing{objectClient: f, list: func(ctx context.Context, app, bucket string, req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
		if req.Limit == auditPageSize {
			if failed {
				return api.ObjectVersionList{}, errors.New("source listing unavailable")
			}
			req.Limit = 1
		}
		return f.ListObjectBucketVersions(ctx, app, bucket, req)
	}}
	audit := SourceAuditRunner{Store: store, Placement: placement}
	id, err := audit.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := audit.RunPage(ctx, policy.ID, id); err != nil || done {
		t.Fatalf("first page should checkpoint a gap: done=%t %v", done, err)
	}
	mustExec(t, pool, "UPDATE object_replication_source_audits SET started_at=now()-interval '25 hours' WHERE id=$1", id)
	failed = true
	if done, err := audit.RunPage(ctx, policy.ID, id); err == nil || !done {
		t.Fatalf("expired audit did not close on listing failure: done=%t %v", done, err)
	}
	report, err := store.SourceAuditReport(ctx, policy.ID, id, "")
	if err != nil || report.Gaps != 1 || !report.Partial || report.CompletedAt == nil || report.Pages != 1 {
		t.Fatalf("expired audit did not retain only the committed page: %+v %v", report, err)
	}
	replay := SourceReplayRunner{Store: store, Placement: placement}
	result, err := replay.PlanBatch(ctx, SourceReplayRequest{PolicyID: policy.ID, AuditID: id, Limit: 1}, false)
	if err != nil || len(result.Items) != 1 || result.Items[0].Disposition != "eligible" {
		t.Fatalf("confirmed gap should be replayable: %+v %v", result, err)
	}
	if got := scrapeReplication(t, NewMetricsHandler(store), policy).value(t, deadlineMetric); got != deadline {
		t.Fatalf("interrupted audit advanced the freshness deadline: %v, want %v", got, deadline)
	}
	if _, err := audit.RunScheduled(ctx, policy.ID, 1); err == nil {
		t.Fatal("an interrupted audit delayed the next scheduled attempt")
	}
	continuation, err := audit.Start(ctx, policy.ID)
	if err != nil || continuation == id {
		t.Fatalf("a fresh window did not start after closure: %s %v", continuation, err)
	}
	saved, err := readSourceAudit(ctx, pool, policy.ID, continuation)
	if err != nil || !saved.Continued || saved.KeyMarker != "docs/a" || saved.StartAfterKey.String != "docs/a" {
		t.Fatalf("the fresh window did not retain the last safe cursor: %+v %v", saved, err)
	}
}

func TestSourceAuditPreservesGapAtUnobservedContinuationKey(t *testing.T) {
	pool, account, app, policy := replicationTestFixture(t, pgtest.Open(t))
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	const key = "docs/gap"
	gap, err := seed.put(ctx, key, "", strings.NewReader("source"))
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, "DELETE FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2", policy.ID, gap.ID)
	audit := SourceAuditRunner{Store: store, Placement: placement}
	id, err := audit.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := audit.RunPage(ctx, policy.ID, id); err != nil || !done {
		t.Fatalf("initial audit: done=%v err=%v", done, err)
	}
	open, err := store.SourceOpenGaps(ctx, policy.ID, "")
	if err != nil || len(open.Findings) != 1 {
		t.Fatalf("initial gap missing: %+v %v", open, err)
	}
	queued, err := seed.put(ctx, "docs/a", "", strings.NewReader("queued"))
	if err != nil {
		t.Fatal(err)
	}
	const marker = "3772713d-e6e7-4a03-a504-e9695c8ba9f9"
	const previous = "bf39047f-83c1-4235-8cea-bfac45beea86"
	audit.Placement.Client = sourceAuditListing{objectClient: f, list: func(ctx context.Context, app, bucket string, req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
		if req.Limit != auditPageSize {
			return f.ListObjectBucketVersions(ctx, app, bucket, req)
		}
		if req.KeyMarker == "" {
			return api.ObjectVersionList{
				Items:         []api.ObjectVersion{{Key: "docs/a", VersionID: queued.ID, ETag: queued.ETag, SizeBytes: 6, IsLatest: true}},
				NextKeyMarker: key, NextVersionIDMarker: marker,
			}, nil
		}
		return api.ObjectVersionList{
			Items: []api.ObjectVersion{{Key: key, VersionID: previous, ETag: `"previous"`, SizeBytes: 8}},
		}, nil
	}}
	id, err = audit.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := audit.RunPage(ctx, policy.ID, id); err != nil || done {
		t.Fatalf("first continuation page: done=%v err=%v", done, err)
	}
	done, err := audit.RunPage(ctx, policy.ID, id)
	open, queryErr := store.SourceOpenGaps(ctx, policy.ID, "")
	if queryErr != nil || len(open.Findings) != 1 {
		t.Fatalf("continuation retired a gap without observing its current key: done=%v err=%v gaps=%+v queryErr=%v", done, err, open, queryErr)
	}
}

type sourceAuditNullBoundaryClient struct {
	objectClient
}

func (sourceAuditNullBoundaryClient) ListObjectBucketVersions(_ context.Context, _, _ string, req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
	const boundary, etag = "docs/null", `"current"`
	switch {
	case req.Limit == 1 && req.Prefix == boundary:
		return api.ObjectVersionList{Items: []api.ObjectVersion{
			{Key: boundary, VersionID: "null", ETag: etag, SizeBytes: 10, IsLatest: true},
		}}, nil
	case req.KeyMarker == "":
		return api.ObjectVersionList{NextKeyMarker: boundary, Items: []api.ObjectVersion{
			{Key: "docs/a", VersionID: "95a671ac-f48c-481b-91b0-576697b104b0", ETag: etag, SizeBytes: 10, IsLatest: true},
		}}, nil
	case req.KeyMarker == boundary && req.VersionIDMarker == "":
		return api.ObjectVersionList{Items: []api.ObjectVersion{
			{Key: "docs/z", VersionID: "688bd14b-9347-4b67-bfcf-6e17576e62c8", ETag: etag, SizeBytes: 10, IsLatest: true},
		}}, nil
	default:
		return api.ObjectVersionList{}, errors.New("unexpected listing request")
	}
}

func (sourceAuditNullBoundaryClient) BatchBucketObjectSyncHeadWithTags(_ context.Context, _, _ string, req api.ObjectSyncHeadBatchRequest,
	_ api.ObjectSyncHeadTagScope,
) (api.ObjectSyncHeadBatch, error) {
	if len(req.Entries) != 1 || req.Entries[0].Key != "docs/null" {
		return api.ObjectSyncHeadBatch{}, errors.New("unexpected HEAD")
	}
	size := int64(10)
	return api.ObjectSyncHeadBatch{Entries: []api.ObjectSyncHeadResult{
		{ObjectSyncHeadTarget: req.Entries[0], Status: api.ObjectSyncHeadObserved, ETag: `"current"`, SizeBytes: &size},
	}}, nil
}

func TestSourceAuditSkipsConfirmedNullAtKeyOnlyContinuation(t *testing.T) {
	audit := SourceAuditRunner{Placement: APIPlacement{Client: sourceAuditNullBoundaryClient{}}}
	policy := Policy{Prefix: "docs/"}
	first, err := audit.readPage(t.Context(), policy, workdb.ObjectReplicationSourceAudit{})
	if err != nil || first.next.key != "docs/null" || first.lastReviewedKey != "docs/a" {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	next, err := audit.readPage(t.Context(), policy, workdb.ObjectReplicationSourceAudit{
		KeyMarker: first.next.key, VersionMarker: first.next.version, LastReviewedKey: first.lastReviewedKey,
	})
	if err != nil || len(next.candidates) != 1 || next.skipped != 1 {
		t.Fatalf("resume cannot get past a live null version: %+v, %v", next, err)
	}
}

func TestSourceAuditReplaysCurrentVersionOmittedAtContinuation(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	fixture := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: fixture}
	if done, err := (BackfillRunner{Store: store, Placement: placement}).RunPage(ctx, policy.ID); !done || err != nil {
		t.Fatalf("empty baseline: done=%t err=%v", done, err)
	}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	missed := publishSourceReplayGap(t, seed, "docs/missed")
	cursorVersion := uuid.NewString()
	auditPlacement := APIPlacement{Client: sourceAuditListing{objectClient: fixture, list: func(
		ctx context.Context, app, bucket string, req api.ObjectVersionListRequest,
	) (api.ObjectVersionList, error) {
		if req.Limit != auditPageSize || bucket != policy.SourceBucket {
			return fixture.ListObjectBucketVersions(ctx, app, bucket, req)
		}
		switch {
		case req.KeyMarker == "":
			return api.ObjectVersionList{
				Items:         []api.ObjectVersion{{Key: "docs/a", VersionID: uuid.NewString(), DeleteMarker: true, IsLatest: true}},
				NextKeyMarker: missed.Key, NextVersionIDMarker: cursorVersion,
			}, nil
		case req.KeyMarker == missed.Key && req.VersionIDMarker == cursorVersion:
			return api.ObjectVersionList{Items: []api.ObjectVersion{
				{Key: missed.Key, VersionID: uuid.NewString(), ETag: `"older"`, SizeBytes: 5},
			}}, nil
		default:
			return api.ObjectVersionList{}, errors.New("unexpected audit cursor")
		}
	}}}
	audit := SourceAuditRunner{Store: store, Placement: auditPlacement}
	id, err := audit.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if done, err := audit.RunPage(ctx, policy.ID, id); err != nil || done != (i == 1) {
			t.Fatalf("audit page %d: done=%t err=%v", i, done, err)
		}
	}

	replay := SourceReplayRunner{Store: store, Placement: placement}
	report, err := replay.PlanBatch(ctx, SourceReplayRequest{PolicyID: policy.ID, AuditID: id, Limit: 1}, true)
	if err != nil || len(report.Items) != 1 || report.Items[0].SourceVersionID != missed.ID || report.Items[0].Disposition != "enqueued" {
		t.Fatalf("confirmed current version was not replayable: %+v, %v", report, err)
	}
}
