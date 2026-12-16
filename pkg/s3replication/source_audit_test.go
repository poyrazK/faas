package s3replication

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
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

func TestReplicationSourceAuditRechecksSuspectedGaps(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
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
}
