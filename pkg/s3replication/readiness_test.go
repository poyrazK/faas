package s3replication

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type readinessTargetClient struct {
	objectClient
	target    string
	readKeys  []string
	afterSign func(api.ObjectSignRequest)
}

func (c *readinessTargetClient) GetObjectBucketVersioning(ctx context.Context, app, bucket string) (api.ObjectBucketVersioning, error) {
	if bucket != c.target {
		return api.ObjectBucketVersioning{}, errors.New("source placement unavailable")
	}
	return c.objectClient.GetObjectBucketVersioning(ctx, app, bucket)
}

func (c *readinessTargetClient) ListObjectBucketVersions(ctx context.Context, app, bucket string, req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
	if bucket != c.target {
		return api.ObjectVersionList{}, errors.New("source placement unavailable")
	}
	return c.objectClient.ListObjectBucketVersions(ctx, app, bucket, req)
}

func (c *readinessTargetClient) SignBucketObject(ctx context.Context, app, bucket string, req api.ObjectSignRequest) (api.ObjectSignedRequest, error) {
	if bucket != c.target || req.Method != http.MethodGet || !immutableID(req.VersionID) {
		return api.ObjectSignedRequest{}, errors.New("readiness may only read an exact destination version")
	}
	c.readKeys = append(c.readKeys, req.Key)
	signed, err := c.objectClient.SignBucketObject(ctx, app, bucket, req)
	if err == nil && c.afterSign != nil {
		c.afterSign(req)
	}
	return signed, err
}

func TestReplicaReadinessDrillUsesSavedCoverageAndTargetOnly(t *testing.T) {
	ctx := t.Context()
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	keys := []string{"docs/pass", "docs/corrupt", "docs/changed", "docs/missing", "docs/deleted", "docs/budget", "docs/unrecorded", "outside"}

	evidenceOnly := ReplicaReadinessRequest{PolicyID: policy.ID, MaxAuditAge: DefaultReplicaAuditMaxAge, MaxBytes: DefaultScrubReadBudget}
	missingAudit, err := (ReplicaReadinessRunner{Store: store}).Run(ctx, evidenceOnly)
	if err != nil || missingAudit.CoverageState != "unknown" || missingAudit.DrillState != "not_run" ||
		!slices.Contains(missingAudit.CoverageReasons, "source_audit_missing") {
		t.Fatalf("evidence-only readiness without a completed audit: %+v, %v", missingAudit, err)
	}

	for _, key := range keys[:6] {
		if _, err := seed.put(ctx, key, "", strings.NewReader(key)); err != nil {
			t.Fatal(err)
		}
		runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)
	}
	mustExec(t, pool, `INSERT INTO object_replication_backfills(policy_id,completed_at) VALUES($1,now()-interval '1 hour')
ON CONFLICT (policy_id) DO UPDATE SET completed_at=excluded.completed_at`, policy.ID)
	auditID := uuid.NewString()
	mustExec(t, pool, `INSERT INTO object_replication_source_audits(id,policy_id,started_at,completed_at,replicated)
VALUES ($1,$2,now()-interval '10 minutes',now()-interval '1 minute',6)`, auditID, policy.ID)
	mustExec(t, pool, "INSERT INTO object_replication_source_audits(id,policy_id) VALUES($1,$2)", uuid.NewString(), policy.ID)

	f.mu.Lock()
	target := f.buckets[policy.TargetBucket]
	pass := target[keys[0]][0].version
	target[keys[1]][0].data[0] ^= 1
	target[keys[2]] = append(target[keys[2]], fixtureObject{
		version: Version{ID: uuid.NewString(), ETag: target[keys[2]][0].version.ETag},
	})
	delete(target, keys[3])
	target[keys[4]] = append(target[keys[4]], fixtureObject{version: Version{ID: uuid.NewString(), Deleted: true}})
	f.mu.Unlock()

	client := &readinessTargetClient{objectClient: f, target: policy.TargetBucket}
	runner := ReplicaReadinessRunner{Store: store, Placement: APIPlacement{Client: client}}
	req := evidenceOnly
	req.Keys, req.MaxBytes = keys, int64(len(keys[0])+len(keys[1])+2)
	report, err := runner.Run(ctx, req)
	if err != nil || report.CoverageState != "covered_at_audit" || report.SourceAudit == nil || report.SourceAudit.ID != auditID ||
		report.DrillState != "failed" || report.ReceiptVersion != 1 || report.BytesRead != req.MaxBytes-2 ||
		!slices.Equal(client.readKeys, keys[:2]) || report.FinishedAt.IsZero() || len(report.Samples) != len(keys) {
		t.Fatalf("unexpected readiness receipt: %+v, %v", report, err)
	}
	want := []string{"verified", "checksum_mismatch", "head_changed", "missing", "delete_marker", "budget_exceeded", "no_recorded_replica", "outside_policy"}
	for i, sample := range report.Samples {
		if sample.Key != keys[i] || sample.Outcome != want[i] {
			t.Errorf("sample %d = %+v, want %s", i, sample, want[i])
		}
	}
	if verified, corrupt, budget := report.Samples[0], report.Samples[1], report.Samples[5]; verified.TargetVersionID != pass.ID ||
		verified.ExpectedSHA256 == "" || verified.ObservedSHA256 != verified.ExpectedSHA256 ||
		corrupt.ObservedSHA256 == "" || corrupt.ExpectedSHA256 == corrupt.ObservedSHA256 ||
		budget.RequiredReadBytes != int64(len(keys[5]))+1 {
		t.Fatalf("readiness receipt lost exact checksum or budget evidence: %+v", report.Samples)
	}

	if _, err := seed.put(ctx, "docs/pending", "", strings.NewReader("outstanding replica")); err != nil {
		t.Fatal(err)
	}
	req.Keys, req.MaxAuditAge = keys[:1], time.Minute
	client.afterSign = func(api.ObjectSignRequest) {
		f.mu.Lock()
		defer f.mu.Unlock()
		target[keys[0]] = append(target[keys[0]], fixtureObject{version: Version{ID: uuid.NewString(), ETag: pass.ETag}})
	}
	stale, err := runner.Run(ctx, req)
	if err != nil || stale.CoverageState != "unknown" || !slices.Contains(stale.CoverageReasons, "source_audit_stale") ||
		stale.PendingCopies != 1 || stale.OldestCopyAt == nil || !slices.Contains(stale.CoverageReasons, "copy_work_outstanding") ||
		len(stale.Samples) != 1 || stale.Samples[0].Outcome != "head_changed" || stale.Samples[0].BytesRead == 0 {
		t.Fatalf("stale coverage or replacement during the verified read was missed: %+v, %v", stale, err)
	}
}
