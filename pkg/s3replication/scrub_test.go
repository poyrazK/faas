package s3replication

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

type scrubReadHook struct {
	objectClient
	beforeRead func(string, api.ObjectSignRequest) error
}

func (h scrubReadHook) SignBucketObject(ctx context.Context, app, bucket string, req api.ObjectSignRequest) (api.ObjectSignedRequest, error) {
	if req.Method == http.MethodGet {
		if err := h.beforeRead(bucket, req); err != nil {
			return api.ObjectSignedRequest{}, err
		}
	}
	return h.objectClient.SignBucketObject(ctx, app, bucket, req)
}

func TestReplicaScrubDetectsSameMetadataCorruptionAndResumes(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	copier := Worker{Store: store, Placement: placement}
	const badKey = "docs/002"
	const payload = "replica bytes"
	for _, key := range []string{"docs/001", badKey, "docs/003"} {
		if _, err := seed.put(ctx, key, "", strings.NewReader(payload)); err != nil {
			t.Fatal(err)
		}
		runRepairTestWorker(t, copier, policy.ID)
	}

	f.mu.Lock()
	replica := &f.buckets[policy.TargetBucket][badKey][0]
	version := replica.version.ID
	replica.data = append([]byte(nil), replica.data...)
	replica.data[0] ^= 1
	f.mu.Unlock()

	metadata := AuditRunner{Store: store, Placement: placement}
	auditID, err := metadata.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := metadata.RunPage(ctx, policy.ID, auditID); err != nil || !done {
		t.Fatalf("metadata audit did not complete: %t, %v", done, err)
	}
	audit, err := store.AuditReport(ctx, policy.ID, auditID, "")
	if err != nil || audit.Matched != 3 || len(audit.Findings) != 0 {
		t.Fatalf("metadata should still match the recorded replica versions: %+v, %v", audit, err)
	}

	runner := ScrubRunner{Store: store, Placement: placement}
	id, err := runner.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	interrupted := runner
	stopCtx, stop := context.WithCancel(ctx)
	defer stop()
	interrupted.Placement.Client = scrubReadHook{objectClient: f, beforeRead: func(bucket string, req api.ObjectSignRequest) error {
		if bucket == policy.TargetBucket && req.Key == badKey {
			stop()
			return context.Canceled
		}
		return nil
	}}
	if _, err := interrupted.RunBatch(stopCtx, policy.ID, id, DefaultScrubReadBudget); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected interruption on the second object: %v", err)
	}
	before, err := store.ScrubReport(ctx, policy.ID, id, "")
	if err != nil || before.CompletedAt != nil || before.Verified != 1 || before.BytesRead != int64(len(payload)) {
		t.Fatalf("interruption lost the first committed object: %+v, %v", before, err)
	}
	replacement := ScrubRunner{Store: Store{Pool: pool}, Placement: placement}
	resumed, err := replacement.Start(ctx, policy.ID)
	if err != nil || resumed != id {
		t.Fatalf("replacement started a new scrub: %s, %v", resumed, err)
	}
	const oneRead = int64(len(payload)) + 1
	batch, err := replacement.RunBatch(ctx, policy.ID, resumed, oneRead-1)
	if err != nil || batch.BatchBytesRead != 0 || batch.NextReadBytes != oneRead {
		t.Fatalf("scrub exceeded or misreported its budget: %+v, %v", batch, err)
	}
	batch, err = replacement.RunBatch(ctx, policy.ID, resumed, oneRead)
	if err != nil || batch.BatchBytesRead != int64(len(payload)) || batch.NextReadBytes != oneRead {
		t.Fatalf("budget should cover just the previously interrupted object: %+v, %v", batch, err)
	}
	if _, err := replacement.RunBatch(ctx, policy.ID, resumed, oneRead); err != nil {
		t.Fatal(err)
	}
	report, err := store.ScrubReport(ctx, policy.ID, resumed, "")
	if err != nil || report.CompletedAt == nil || report.ObjectsReviewed != 3 || report.Verified != 2 ||
		report.BytesRead != 3*int64(len(payload)) || report.Mismatches != 1 || len(report.Findings) != 1 ||
		report.Findings[0] != (ScrubFinding{Key: badKey, TargetVersionID: version, Code: "checksum_mismatch"}) {
		t.Fatalf("scrub missed same-size corruption or double-counted a read: %+v, %v", report, err)
	}
	snapshot := scrapeReplication(t, NewMetricsHandler(store), policy)
	if snapshot.value(t, "scrub_bytes_read") != float64(report.BytesRead) ||
		snapshot.value(t, "scrub_objects", "outcome", "checksum_mismatch") != 1 ||
		snapshot.value(t, "scrub_objects", "outcome", "verified") != 2 ||
		snapshot.value(t, "scrub_last_completed_timestamp_seconds") <= 0 {
		t.Fatal("completed scrub coverage and byte count are missing from metrics")
	}
}

func TestReplicaScrubUsesProofForExactRepairedVersion(t *testing.T) {
	store, f, placement, req, missing, _ := prepareMissingReplica(t)
	ctx := t.Context()
	repair := RepairRunner{Store: store, Placement: placement}
	job, err := repair.Plan(ctx, req, true)
	if err != nil {
		t.Fatal(err)
	}
	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, req.PolicyID)
	repaired, err := repair.Plan(ctx, req, false)
	if err != nil || repaired.State != "completed" || repaired.TargetVersion == missing.ID ||
		repaired.ID != job.ID {
		t.Fatalf("expected a repaired destination version: %+v, %v", repaired, err)
	}

	runner := ScrubRunner{Store: store, Placement: placement}
	run := func() ScrubReport {
		t.Helper()
		id, err := runner.Start(ctx, req.PolicyID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := runner.RunBatch(ctx, req.PolicyID, id, DefaultScrubReadBudget); err != nil {
			t.Fatal(err)
		}
		report, err := store.ScrubReport(ctx, req.PolicyID, id, "")
		if err != nil || report.CompletedAt == nil {
			t.Fatalf("scrub did not complete: %+v, %v", report, err)
		}
		return report
	}
	if verified := run(); verified.Verified != 1 || verified.BytesRead <= 0 || len(verified.Findings) != 0 {
		t.Fatalf("scrub should use the completed repair's proof: %+v", verified)
	}

	// Lose proof for the current replica while retaining the original copy's
	// completed work and checksum. The older record cannot prove this head.
	mustExec(t, store.Pool, "DELETE FROM object_replication_repairs WHERE id=$1", job.ID)
	runner.Placement.Client = scrubReadHook{objectClient: f, beforeRead: func(_ string, _ api.ObjectSignRequest) error {
		t.Fatal("scrub tried to read a replica that lacked version-bound proof")
		return nil
	}}
	unproven := run()
	if unproven.Unproven != 1 || unproven.BytesRead != 0 || len(unproven.Findings) != 1 ||
		unproven.Findings[0] != (ScrubFinding{Key: req.Key, TargetVersionID: repaired.TargetVersion, Code: "unproven"}) {
		t.Fatalf("scrub reused an older version's checksum: %+v", unproven)
	}
}

const pacedReplicaVersion = "424aed42-e2c8-4610-8c47-378a9bdfbecf"

type pacedReplicaClient struct {
	objectClient
}

func (pacedReplicaClient) SignBucketObject(_ context.Context, _, _ string,
	_ api.ObjectSignRequest,
) (api.ObjectSignedRequest, error) {
	return api.ObjectSignedRequest{Method: http.MethodGet, URL: "http://127.0.0.1/fixture", ExpiresAt: time.Now().Add(time.Minute)}, nil
}

func (pacedReplicaClient) ListObjectBucketVersions(_ context.Context, _, _ string,
	req api.ObjectVersionListRequest,
) (api.ObjectVersionList, error) {
	return api.ObjectVersionList{Items: []api.ObjectVersion{
		{Key: req.Prefix, VersionID: pacedReplicaVersion, ETag: `"target"`, IsLatest: true, SizeBytes: MaxPilotObjectBytes},
	}}, nil
}

type pacedReplicaResponse struct{}

func (pacedReplicaResponse) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Etag":             []string{`"target"`},
			"X-Amz-Version-Id": []string{pacedReplicaVersion},
		},
		Body:          &pacedReplicaBody{ctx: req.Context(), remaining: MaxPilotObjectBytes},
		ContentLength: MaxPilotObjectBytes,
		Request:       req,
	}, nil
}

type pacedReplicaBody struct {
	ctx       context.Context
	remaining int64
}

func (*pacedReplicaBody) Close() error { return nil }

func (b *pacedReplicaBody) Read(p []byte) (int, error) {
	if b.remaining == 0 {
		return 0, io.EOF
	}
	n := min(int64(len(p)), b.remaining)
	delay := time.Duration(n) * time.Second / time.Duration(api.MinObjectGatewayTransferBytesPerSecond)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-b.ctx.Done():
		return 0, b.ctx.Err()
	case <-timer.C:
		clear(p[:n])
		b.remaining -= n
		return int(n), nil
	}
}

func TestReplicaVerificationSupportsGatewayMinimumPace(t *testing.T) {
	transport := http.DefaultTransport
	http.DefaultTransport = pacedReplicaResponse{}
	t.Cleanup(func() { http.DefaultTransport = transport })
	placement := APIPlacement{Client: pacedReplicaClient{}}
	policy := Policy{App: "demo", TargetBucket: "target"}
	head := workdb.ListReplicationScrubHeadsRow{
		ObjectKey: "docs/large", SizeBytes: MaxPilotObjectBytes, TargetVersionID: pacedReplicaVersion,
		TargetEtag: `"target"`, Sha256: "Sbwg3xXkEqZEckIeE/6G/xxRZeGLKvzPFg1NwZ/mihQ=",
	}
	t.Run("scrub", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			state, count := (ScrubRunner{Placement: placement}).readReplica(t.Context(), policy, head)
			if state != "verified" || count != MaxPilotObjectBytes {
				t.Fatalf("scrub did not verify the paced read: %s, %d bytes", state, count)
			}
		})
	})
	t.Run("readiness", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			started := time.Now()
			remaining := int64(MaxPilotObjectBytes + 1)
			got := (ReplicaReadinessRunner{Placement: placement}).verifyReplicaRead(t.Context(), policy, head, true, &remaining)
			if got.Outcome != "verified" || remaining != 0 {
				t.Fatalf("readiness did not verify the paced read: %+v, %d remaining", got, remaining)
			}
			receipt := ReplicaReadinessReceipt{
				ReceiptVersion: 1, PolicyID: pacedReplicaVersion, SnapshotAt: started,
				FinishedAt: time.Now(), Samples: []ReplicaReadinessSample{got},
			}
			if err := validateRecoveryReceipt(receipt, receipt.PolicyID, time.Now()); err != nil {
				t.Fatalf("just-completed paced drill was rejected for recovery: %v", err)
			}
		})
	})
}
