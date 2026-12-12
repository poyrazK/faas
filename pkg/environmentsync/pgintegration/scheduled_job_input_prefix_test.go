package pgintegration_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// A GitOps schedule with input_prefix (ADR-20261211103408 amendment 1): the
// apply succeeds before the workload's bucket exists, activation binds the
// prefix once it does, and the listed prefix run of a scheduled occurrence,
// with several tasks and per-object inputs, proves serving.
func TestGitOpsPrefixScheduleBindsAtActivationAndServesWithPrefixRun(t *testing.T) {
	buildArtifactStores(t, func(t *testing.T, basic gitOpsTestStore, _ *pgxpool.Pool) {
		ctx := t.Context()
		schedule := &api.EnvironmentJobSchedule{Cron: "15 * * * *", Timezone: "UTC",
			InputPrefix: &api.EnvironmentJobInputPrefix{Bucket: "uploads", Prefix: "in/", OutputPrefix: "out/"}}
		lease, _, intent, plan := sourceScheduledJobFixtureWith(t, basic, "github", "source", true, schedule)
		prefixes := basic.(state.JobPrefixRunStore)
		if _, err := prefixes.JobInputPrefix(ctx, intent.AccountID, intent.JobID); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("a prefix was stored before its bucket existed: %v", err)
		}
		buckets := basic.(state.ObjectBucketStore)
		bucket, err := buckets.ReserveObjectBucket(ctx, state.ObjectBucket{ID: uuid.NewString(), AccountID: intent.AccountID, AppID: intent.AppID,
			Name: "uploads", Scope: api.DefaultEnvScope, Region: "us-east-1", BackendID: "external", BackendFingerprint: strings.Repeat("a", 64),
			PhysicalName: "gregale-" + uuid.NewString()}, 10)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := buckets.ClaimObjectBucket(ctx, bucket.AccountID, bucket.AppID, bucket.ID, "create", "provisioning"); err != nil {
			t.Fatal(err)
		}
		if err := buckets.FinishObjectBucket(ctx, bucket.ID, "create", "ready"); err != nil {
			t.Fatal(err)
		}

		prep := basic.(state.EnvironmentGitOpsPreparationStore)
		requests, err := prep.EnvironmentGitOpsSourceRequests(ctx, lease, plan)
		if err != nil || len(requests) != 1 {
			t.Fatal("source request", err)
		}
		candidates, err := prep.PrepareEnvironmentGitOpsCandidates(ctx, lease, plan, map[string]state.EnvironmentWorkloadSourceArtifact{requests[0].Resource: sourceArtifact(t, requests[0])})
		if err != nil || len(candidates) != 1 {
			t.Fatal("candidate", err)
		}
		origin, err := basic.DeploymentByID(ctx, candidates[0].DeploymentID)
		if err != nil {
			t.Fatal(err)
		}
		publishReuseSourceArtifact(t, basic, origin)
		graph, err := basic.(state.EnvironmentGitOpsGraphPreparationStore).ReconcileEnvironmentGitOpsPreparation(ctx, lease, plan)
		if err != nil || graph.Phase != "prepared" {
			t.Fatal("prepare graph", err)
		}
		activation := basic.(state.EnvironmentGitOpsGraphActivationStore)
		qualifications, err := basic.(state.EnvironmentGitOpsQualificationStore).QueueEnvironmentGitOpsQualification(ctx, lease, plan)
		if err != nil || len(qualifications) != 1 {
			t.Fatal("qualification request", err)
		}
		qualifyScheduledSourceJob(t, basic, qualifications[0])
		if _, active, err := activation.ActivateEnvironmentGitOpsWorkloadGraph(ctx, lease, plan); err != nil || !active {
			t.Fatal("activation", err)
		}
		stored, err := prefixes.JobInputPrefix(ctx, intent.AccountID, intent.JobID)
		if err != nil || stored.Spec.BucketID != bucket.ID || stored.Spec.AppID != intent.AppID || stored.Spec.Prefix != "in/" || stored.Spec.OutputPrefix != "out/" {
			t.Fatalf("activation did not bind the prefix: %+v %v", stored, err)
		}
		job, err := basic.JobGetByID(ctx, intent.JobID)
		if err != nil || job.Status != "active" {
			t.Fatal("active job", err)
		}

		// A scheduled prefix run: its listing records the occurrence, and the
		// run has two tasks with one object input each.
		scheduledFor := time.Now().UTC()
		listing := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: job.AccountID, TriggerKind: "scheduled",
			Spec: stored.Spec, ScheduledFor: &scheduledFor, ScheduleRevision: job.ScheduleRevision}
		if err := prefixes.CreateJobPrefixListing(ctx, listing); err != nil {
			t.Fatal(err)
		}
		claimed, ok, err := prefixes.ClaimJobPrefixListing(ctx, time.Minute)
		if err != nil || !ok || claimed.RunID != listing.RunID {
			t.Fatal("claim listing", ok, err)
		}
		inputs := []state.JobInput{{ID: "0", Ref: "obj://" + intent.AppID + "/" + bucket.ID + "/in/a"}, {ID: "1", Ref: "obj://" + intent.AppID + "/" + bucket.ID + "/in/b"}}
		run, _, err := basic.JobRunCreate(ctx, job.ID, job.AccountID, "scheduled", nil, nil, nil, job.EnvOverrides, 2, state.JobRunOptions{ID: listing.RunID, Inputs: inputs})
		if err != nil {
			t.Fatal(err)
		}
		if err := prefixes.RecordJobPrefixOccurrence(ctx, state.JobPrefixOccurrence{Listing: claimed, Policy: job.SchedulePolicy, Status: "queued"}); err != nil {
			t.Fatal(err)
		}
		if err := prefixes.RecordJobPrefixListingResult(ctx, listing.RunID, claimed.LeaseToken, state.JobPrefixListingResult{
			Listed: 2, Selected: 2, Tasks: 2, BucketName: bucket.Name, ListedAt: scheduledFor}); err != nil {
			t.Fatal(err)
		}
		if err := prefixes.FinishJobPrefixListing(ctx, listing.RunID, claimed.LeaseToken, state.JobPrefixListingListed); err != nil {
			t.Fatal(err)
		}
		serving := basic.(state.EnvironmentGitOpsWorkloadServingStore)
		if _, ready, err := serving.PrepareEnvironmentGitOpsWorkloadServing(ctx, lease, plan, nil); err != nil || ready {
			t.Fatal("serving before the prefix run finished", ready, err)
		}
		for task := 0; task < 2; task++ {
			placement := qualificationPlacement(t, basic, 4096)
			if _, err := basic.CreateAndClaimJobInstance(ctx, uuid.NewString(), job.ID, run.ID, task, string(state.StateColdBooting), job.RAMMB,
				placement.NodeID, placement.WakeID, uuid.NewString(), time.Now().Add(time.Minute), placement.NodeID); err != nil {
				t.Fatal(err)
			}
			if _, err := basic.JobRunRecompute(ctx, run.ID); err != nil {
				t.Fatal(err)
			}
			if err := basic.JobTaskMarkTerminal(ctx, run.ID, task, "succeeded", 0, "succeeded", "", time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := basic.JobRunRecompute(ctx, run.ID); err != nil {
			t.Fatal(err)
		}
		served, ready, err := serving.PrepareEnvironmentGitOpsWorkloadServing(ctx, lease, plan, nil)
		if err != nil || !ready || len(served.ScheduledJobAcks) != 1 || served.ScheduledJobAcks[0].JobRunID != run.ID {
			t.Fatalf("the prefix run did not prove serving: %+v ready=%v %v", served.ScheduledJobAcks, ready, err)
		}
	})
}
