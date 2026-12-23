package s3replication

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

func TestReplicationMetricsDrainAfterWorkerInterruption(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	ctx := t.Context()
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newFixturePlacement(t, pool, policy, account, app)
	f.publish(ctx, t, "metrics-probe", true)
	mustExec(t, pool, "UPDATE object_replication_work SET enqueued_at=now()-interval '12 minutes' WHERE policy_id=$1", policy.ID)
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	handler := NewMetricsHandler(store)
	assert := func(snapshot replicationScrape, name string, want float64, labels ...string) {
		t.Helper()
		if got := snapshot.value(t, name, labels...); got != want {
			t.Fatalf("%s %v = %f, want %f", name, labels, got, want)
		}
	}
	before := scrapeReplication(t, handler, policy)
	assert(before, "queue_items", 1, "origin", "live", "state", "ready")
	if lag := before.value(t, "oldest_outstanding_seconds", "origin", "live"); lag < 720 {
		t.Fatalf("live lag failed to expose the backlog: %f", lag)
	}
	assert(before, "lease_active", 0)
	assert(before, "last_verified_timestamp_seconds", 0)

	interrupted := Worker{Store: interruptedFinish{store}, Placement: placement}
	if worked, err := interrupted.RunOnce(ctx, policy.ID); !worked || err == nil {
		t.Fatalf("expected the worker to stop after a persisted attempt: %t, %v", worked, err)
	}
	stopping := scrapeReplication(t, handler, policy)
	assert(stopping, "lease_active", 1)
	assert(stopping, "last_progress_timestamp_seconds", 0)
	mustExec(t, pool, "UPDATE object_replication_policies SET lease_until=now()-interval '1 second' WHERE id=$1", policy.ID)
	expired := scrapeReplication(t, handler, policy)
	assert(expired, "lease_active", 0)
	if expired.value(t, "lease_expires_timestamp_seconds") <= 0 {
		t.Fatal("an expired lease should still expose its expiry")
	}

	replacement := Worker{Store: Store{Pool: pool}, Placement: placement}
	if worked, err := replacement.RunOnce(ctx, policy.ID); !worked || err != nil {
		t.Fatalf("replacement worker did not resume: %t, %v", worked, err)
	}
	// Reconstruct the exporter too. Durable observations survive a restart.
	after := scrapeReplication(t, NewMetricsHandler(store), policy)
	assert(after, "oldest_outstanding_seconds", 0, "origin", "live")
	assert(after, "oldest_ready_seconds", 0)
	assert(after, "queue_items", 0, "origin", "live", "state", "ready")
	assert(after, "lease_active", 0)
	assert(after, "lease_expires_timestamp_seconds", 0)
	assert(after, "recovery_attempts_total", 1, "operation", "put")
	histogram := after.metric(t, "verification_seconds", "operation", "put").GetHistogram()
	if histogram.GetSampleCount() != 1 || histogram.GetSampleSum() < 720 {
		t.Fatalf("expected a verified duration including time in queue: %+v", histogram)
	}
	for _, b := range histogram.GetBucket() {
		if b.GetUpperBound() == 600 && b.GetCumulativeCount() != 0 ||
			b.GetUpperBound() == 1800 && b.GetCumulativeCount() != 1 {
			t.Fatalf("wrong cumulative latency bucket: %+v", b)
		}
	}
	if last := after.value(t, "last_verified_timestamp_seconds"); last <= 0 ||
		last != after.value(t, "last_progress_timestamp_seconds") {
		t.Fatalf("verified replica did not update progress: %f", last)
	}
}

func TestReplicationMetricsSeparateBackfillAndKeyWait(t *testing.T) {
	pool, _, _, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	if err := store.Enroll(t.Context(), policy); err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, `
INSERT INTO object_replication_work (policy_id,event_id,object_key,source_version_id,source_etag,size_bytes,state,available_at)
VALUES ($1,'write:first','docs/blocked',$2,'"etag"',1,'blocked',now()),
       ($1,'write:follower','docs/blocked',$3,'"etag"',1,'pending',now()),
       ($1,'write:retry','docs/retry',$4,'"etag"',1,'pending',now()+interval '10 minutes'),
       ($1,'backfill:fourth','docs/backfill',$5,'"etag"',1,'pending',now())`,
		policy.ID, uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString())
	mustExec(t, pool, "INSERT INTO object_replication_backfills (policy_id,pages,versions_scanned,key_marker) VALUES ($1,2,31,'docs/page')", policy.ID)
	if err := store.SetEnabled(t.Context(), policy.ID, false); err != nil {
		t.Fatal(err)
	}
	snapshot := scrapeReplication(t, NewMetricsHandler(store), policy)
	for state, want := range map[string]float64{"blocked": 1, "key_wait": 1, "delayed": 1, "ready": 0} {
		if got := snapshot.value(t, "queue_items", "origin", "live", "state", state); got != want {
			t.Fatalf("live queue %s = %f, want %f", state, got, want)
		}
	}
	if snapshot.value(t, "queue_items", "origin", "backfill", "state", "ready") != 1 ||
		snapshot.value(t, "policy_enabled") != 0 || snapshot.value(t, "backfill_started") != 1 ||
		snapshot.value(t, "backfill_enumeration_completed") != 0 || snapshot.value(t, "backfill_pages_total") != 2 ||
		snapshot.value(t, "backfill_versions_scanned_total") != 31 {
		t.Fatal("expected a paused policy with its backfill progress and queue separately visible")
	}
}

func TestReplicationRepairMetricsAndStatusAfterWorkerInterruption(t *testing.T) {
	store, f, placement, req, _, _ := prepareMissingReplica(t)
	ctx := t.Context()
	handler := NewMetricsHandler(store)
	checkQueue := func(want RepairQueueStatus) replicationScrape {
		t.Helper()
		status, err := store.Status(ctx, req.PolicyID)
		if err != nil {
			t.Fatal(err)
		}
		got := status.RepairQueue
		if got.Ready != want.Ready || got.Delayed != want.Delayed || got.KeyWait != want.KeyWait ||
			got.Blocked != want.Blocked || (got.OldestReadySeconds == 0) != (want.Ready == 0) {
			t.Fatalf("repair queue status = %+v, want %+v", got, want)
		}
		snapshot := scrapeReplication(t, handler, f.policy)
		for state, count := range map[string]int64{"ready": got.Ready, "delayed": got.Delayed, "key_wait": got.KeyWait, "blocked": got.Blocked} {
			if value := snapshot.value(t, "repair_queue_items", "state", state); value != float64(count) {
				t.Fatalf("repair metric for %s = %v, want %d", state, value, count)
			}
		}
		return snapshot
	}

	checkQueue(RepairQueueStatus{})
	job, err := (RepairRunner{Store: store, Placement: placement}).Plan(ctx, req, true)
	if err != nil || job.State != "pending" {
		t.Fatalf("enqueuing repair: %+v, %v", job, err)
	}
	pool := store.Pool
	mustExec(t, pool, `UPDATE object_replication_repairs
SET enqueued_at=now()-interval '12 minutes',available_at=now()+interval '10 minutes' WHERE id=$1`, job.ID)
	waiting := checkQueue(RepairQueueStatus{Delayed: 1})
	if waiting.value(t, "repair_oldest_ready_seconds") != 0 ||
		waiting.value(t, "repair_last_verified_timestamp_seconds") != 0 {
		t.Fatal("a repair waiting for retry must have no runnable age or verification time")
	}

	mustExec(t, pool, "UPDATE object_replication_repairs SET available_at=enqueued_at WHERE id=$1", job.ID)
	mustExec(t, pool, `
INSERT INTO object_replication_work (policy_id,event_id,object_key,source_version_id,source_etag,size_bytes,state,upload_id,payload_proof)
VALUES ($1,'write:unsettled',$2,$3,'"etag"',1,'pending',$4,'{}')`,
		req.PolicyID, req.Key, uuid.NewString(), uuid.NewString())
	checkQueue(RepairQueueStatus{KeyWait: 1})
	mustExec(t, pool, `UPDATE object_replication_work SET state='superseded',finished_at=now()
WHERE policy_id=$1 AND event_id='write:unsettled'`, req.PolicyID)
	ready := checkQueue(RepairQueueStatus{Ready: 1})
	if age := ready.value(t, "repair_oldest_ready_seconds"); age < 720 {
		t.Fatalf("old repair exposed runnable age %v", age)
	}

	mustExec(t, pool, "UPDATE object_replication_repairs SET state='blocked',finished_at=now() WHERE id=$1", job.ID)
	blocked := checkQueue(RepairQueueStatus{Blocked: 1})
	if blocked.value(t, "repair_last_progress_timestamp_seconds") != 0 ||
		blocked["faas_s3_replication_repair_verification_seconds"] != nil {
		t.Fatal("blocking a repair must never record repair progress or a verification sample")
	}
	if err := store.RetryRepair(ctx, req.PolicyID, job.ID); err != nil {
		t.Fatal(err)
	}

	interrupted := Worker{Store: interruptedFinish{store}, Placement: placement}
	if worked, err := interrupted.RunOnce(ctx, req.PolicyID); !worked || err == nil {
		t.Fatalf("expected an interrupted worker after its persisted target attempt: %t, %v", worked, err)
	}
	stopping := checkQueue(RepairQueueStatus{Ready: 1})
	if stopping.value(t, "lease_active") != 1 || stopping["faas_s3_replication_repair_verification_seconds"] != nil {
		t.Fatal("an uncommitted worker completion cannot count as verification")
	}

	mustExec(t, pool, "UPDATE object_replication_policies SET lease_until=now()-interval '1 second' WHERE id=$1", req.PolicyID)
	runRepairTestWorker(t, Worker{Store: Store{Pool: pool}, Placement: placement}, req.PolicyID)
	handler = NewMetricsHandler(Store{Pool: pool})
	after := checkQueue(RepairQueueStatus{})
	histogram := after.metric(t, "repair_verification_seconds", "operation", "put").GetHistogram()
	if histogram.GetSampleCount() != 1 || histogram.GetSampleSum() < 720 {
		t.Fatalf("expected one durable verification sample including time in queue: %+v", histogram)
	}
	status, err := store.Status(ctx, req.PolicyID)
	if err != nil || status.RepairQueue.LastVerifiedAt == nil || len(status.Repairs) != 1 || status.Repairs[0].State != "completed" {
		t.Fatalf("successful verification was missing from status: %+v, %v", status, err)
	}
	last := after.value(t, "repair_last_verified_timestamp_seconds")
	if math.Abs(last-float64(status.RepairQueue.LastVerifiedAt.UnixMicro())/1e6) > 1e-6 ||
		math.Abs(last-after.value(t, "repair_last_progress_timestamp_seconds")) > 1e-6 {
		t.Fatalf("repair progress or verification did not match the completed repair at %v", status.RepairQueue.LastVerifiedAt)
	}
}

type replicationScrape map[string]*dto.MetricFamily

func scrapeReplication(t *testing.T, handler http.Handler, policy Policy) replicationScrape {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics scrape returned %d: %s", rec.Code, rec.Body.String())
	}
	for _, private := range []string{policy.Prefix, policy.SourceBucket, policy.TargetBucket} {
		if strings.Contains(rec.Body.String(), private) {
			t.Fatalf("metrics contain a private bucket or object identifier: %s", private)
		}
	}
	parser := expfmt.NewTextParser(model.LegacyValidation)
	snapshot, err := parser.TextToMetricFamilies(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func (s replicationScrape) metric(t *testing.T, name string, labels ...string) *dto.Metric {
	t.Helper()
	family := s["faas_s3_replication_"+name]
	if family != nil {
		for _, metric := range family.Metric {
			labelsFound := 0
			for i := 0; i < len(labels); i += 2 {
				for _, label := range metric.Label {
					if label.GetName() == labels[i] && label.GetValue() == labels[i+1] {
						labelsFound += 2
					}
				}
			}
			if labelsFound == len(labels) {
				return metric
			}
		}
	}
	t.Fatalf("metric %s with labels %v was not collected", name, labels)
	return nil
}

func (s replicationScrape) value(t *testing.T, name string, labels ...string) float64 {
	t.Helper()
	metric := s.metric(t, name, labels...)
	if metric.Gauge != nil {
		return metric.Gauge.GetValue()
	}
	return metric.GetCounter().GetValue()
}
