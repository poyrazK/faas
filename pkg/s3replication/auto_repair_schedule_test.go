package s3replication

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

type autoRepairPausePlacement struct {
	Placement
	pause func(context.Context) error
}

func (p autoRepairPausePlacement) Stage(ctx context.Context, work Work) (StagedPayload, error) {
	payload, err := p.Placement.Stage(ctx, work)
	if err != nil {
		return payload, err
	}
	if err := p.pause(ctx); err != nil {
		payload.Close()
		return StagedPayload{}, err
	}
	return payload, nil
}

func seedAutoRepairScrub(t *testing.T, keys []string) (Store, Policy, APIPlacement, string) {
	t.Helper()
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seeder := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	for _, key := range keys {
		if _, err := seeder.put(ctx, key, "", strings.NewReader(key)); err != nil {
			t.Fatal(err)
		}
		runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)
		f.mu.Lock()
		f.buckets[policy.TargetBucket][key][0].data[0] ^= 1
		f.mu.Unlock()
	}
	scrubber := ScrubRunner{Store: store, Placement: placement}
	id, err := scrubber.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scrubber.RunBatch(ctx, policy.ID, id, DefaultScrubReadBudget); err != nil {
		t.Fatal(err)
	}
	return store, policy, placement, id
}

func TestAutomaticCorruptionRepairPausesAndResumesAtHourlyLimit(t *testing.T) {
	ctx := t.Context()
	keys := []string{"docs/a", "docs/b", "docs/c", "docs/d"}
	store, policy, placement, scrubID := seedAutoRepairScrub(t, keys)
	pool := store.Pool
	runner := RepairRunner{Store: store, Placement: placement}
	config := AutoRepairScheduleConfig{Enabled: true, Limit: 10, MaxBytes: DefaultScrubReadBudget, HourlyLimit: 1}
	expectNoBatch := func() {
		t.Helper()
		if report, err := runner.RunScheduledAutoRepair(ctx, policy.ID); err != nil || report != nil {
			t.Fatalf("unexpected automatic batch: %+v, %v", report, err)
		}
	}
	checkJobs := func(jobs, automatic, admissions int) {
		t.Helper()
		var n, auto, charged int
		err := pool.QueryRow(ctx, `
SELECT count(r.id), count(r.id) FILTER (WHERE r.automatic),cardinality(s.recent_admissions)
FROM object_replication_auto_repair_schedules s LEFT JOIN object_replication_repairs r ON r.policy_id=s.policy_id
WHERE s.policy_id=$1 GROUP BY s.recent_admissions`, policy.ID).Scan(&n, &auto, &charged)
		if err != nil || n != jobs || auto != automatic || charged != admissions {
			t.Fatalf("jobs=%d automatic=%d admissions=%d, %v, want %d/%d/%d", n, auto, charged, err, jobs, automatic, admissions)
		}
	}

	expectNoBatch()
	if err := store.ConfigureAutoRepairSchedule(ctx, policy.ID, config); err != nil {
		t.Fatal(err)
	}
	paused := RepairRunner{Store: store, Placement: autoRepairPausePlacement{Placement: placement, pause: func(ctx context.Context) error {
		disabled := config
		disabled.Enabled = false
		return store.ConfigureAutoRepairSchedule(ctx, policy.ID, disabled)
	}}}
	stopped, err := paused.RunScheduledAutoRepair(ctx, policy.ID)
	if err != nil || stopped == nil || stopped.State != "paused" || stopped.Outcomes.Enqueued != 0 || stopped.LastBatchFailed {
		t.Fatalf("disable during verification did not prevent admission: %+v, %v", stopped, err)
	}
	checkJobs(0, 0, 0)
	expectNoBatch()

	if err := store.ConfigureAutoRepairSchedule(ctx, policy.ID, config); err != nil {
		t.Fatal(err)
	}
	policyPaused := RepairRunner{Store: store, Placement: autoRepairPausePlacement{Placement: placement, pause: func(ctx context.Context) error {
		return store.SetEnabled(ctx, policy.ID, false)
	}}}
	stopped, err = policyPaused.RunScheduledAutoRepair(ctx, policy.ID)
	if err != nil || stopped == nil || stopped.State != "paused" || stopped.Outcomes.Enqueued != 0 {
		t.Fatalf("policy pause during verification did not prevent admission: %+v, %v", stopped, err)
	}
	checkJobs(0, 0, 0)
	if err := store.SetEnabled(ctx, policy.ID, true); err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, "UPDATE object_replication_auto_repair_schedules SET next_batch_at=now() WHERE policy_id=$1", policy.ID)

	limited, err := runner.RunScheduledAutoRepair(ctx, policy.ID)
	if err != nil || limited == nil || limited.State != "rate_wait" || limited.ScrubID != scrubID ||
		limited.NextAdmissionAt == nil || time.Until(*limited.NextAdmissionAt) < 59*time.Minute ||
		limited.Outcomes.Enqueued != 1 || limited.EnqueuedLastHour != 1 {
		t.Fatalf("automatic batch did not respect the rolling cap: %+v, %v", limited, err)
	}
	checkJobs(1, 1, 1)
	mustExec(t, pool, "UPDATE object_replication_auto_repair_schedules SET next_batch_at=now() WHERE policy_id=$1", policy.ID)
	expectNoBatch()

	// A worker can lose its checkpoint after the first job and quota charge commit.
	mustExec(t, pool, `UPDATE object_replication_auto_repair_schedules
SET cursor='',outcomes='{}',next_admission_at=NULL WHERE policy_id=$1`, policy.ID)
	replay, err := runner.RunScheduledAutoRepair(ctx, policy.ID)
	if err != nil || replay == nil || replay.State != "rate_wait" || replay.Outcomes.Enqueued != 1 || replay.Outcomes.Existing != 0 {
		t.Fatalf("replay lost the committed automatic outcome: %+v, %v", replay, err)
	}
	checkJobs(1, 1, 1)

	manual, err := runner.PlanCorruption(ctx, CorruptionRepairRequest{PolicyID: policy.ID, ScrubID: scrubID, Key: keys[1]}, true)
	if err != nil || manual.ID == "" || manual.Automatic {
		t.Fatalf("manual repair was blocked by the automatic cap or labeled automatic: %+v, %v", manual, err)
	}
	checkJobs(2, 1, 1)
	mustExec(t, pool, `UPDATE object_replication_auto_repair_schedules
SET recent_admissions=ARRAY[now()-interval '61 minutes'],next_batch_at=now(),next_admission_at=now()
WHERE policy_id=$1`, policy.ID)
	if err := store.SetEnabled(ctx, policy.ID, false); err != nil {
		t.Fatal(err)
	}
	expectNoBatch()
	if err := store.SetEnabled(ctx, policy.ID, true); err != nil {
		t.Fatal(err)
	}
	resumed, err := runner.RunScheduledAutoRepair(ctx, policy.ID)
	if err != nil || resumed == nil || resumed.State != "rate_wait" || resumed.Outcomes.Enqueued != 2 || resumed.Outcomes.Existing != 1 {
		t.Fatalf("automatic batch did not resume at the deferred finding: %+v, %v", resumed, err)
	}
	checkJobs(3, 2, 1)
	status, err := store.Status(ctx, policy.ID)
	if err != nil || status.AutoRepair == nil || status.AutoRepair.State != "rate_wait" || len(status.Repairs) != 3 {
		t.Fatalf("automatic repair status did not include its schedule and journal: %+v, %v", status, err)
	}
	for range 3 {
		runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)
	}
	completed, err := runner.PlanCorruption(ctx, CorruptionRepairRequest{PolicyID: policy.ID, ScrubID: scrubID, Key: keys[0]}, false)
	if err != nil || completed.State != "completed" || !completed.Automatic || completed.TargetVersion == "" {
		t.Fatalf("replication worker did not verify the queued automatic repair: %+v, %v", completed, err)
	}
	checkJobs(3, 2, 1)
}

func TestAutomaticCorruptionRepairSharesCapAcrossConcurrentAdmissions(t *testing.T) {
	ctx := t.Context()
	keys := []string{"docs/first", "docs/second"}
	store, policy, placement, scrubID := seedAutoRepairScrub(t, keys)
	if err := store.ConfigureAutoRepairSchedule(ctx, policy.ID, AutoRepairScheduleConfig{
		Enabled: true, Limit: 2, MaxBytes: DefaultScrubReadBudget, HourlyLimit: 1,
	}); err != nil {
		t.Fatal(err)
	}
	token := uuid.NewString()
	if _, err := workdb.New().ClaimReplicationAutoRepairSchedule(ctx, store.Pool, workdb.ClaimReplicationAutoRepairScheduleParams{
		PolicyID: policy.ID, Token: token, LeaseSeconds: scrubLeaseSeconds,
	}); err != nil {
		t.Fatal(err)
	}

	type result struct {
		repair RepairResult
		err    error
	}
	results := make(chan result, len(keys))
	start := make(chan struct{})
	for _, key := range keys {
		go func() {
			<-start
			repair, err := (RepairRunner{Store: store, Placement: placement}).planCorruption(ctx,
				CorruptionRepairRequest{PolicyID: policy.ID, ScrubID: scrubID, Key: key}, true, nil, token)
			results <- result{repair, err}
		}()
	}
	close(start)
	enqueued, limited := 0, 0
	for range keys {
		got := <-results
		var rate *automaticRepairRateWait
		switch {
		case got.err == nil && got.repair.Automatic && got.repair.enqueued:
			enqueued++
		case errors.As(got.err, &rate):
			limited++
		default:
			t.Errorf("unexpected concurrent admission: %+v, %v", got.repair, got.err)
		}
	}
	if enqueued != 1 || limited != 1 {
		t.Fatalf("concurrent admissions queued %d and limited %d, want 1 and 1", enqueued, limited)
	}
}
