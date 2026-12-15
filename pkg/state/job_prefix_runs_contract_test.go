package state_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type jobPrefixTestStore = contractTestStore

func TestJobPrefixRunsMem(t *testing.T) {
	jobPrefixRunsSuite(t, state.NewMemStore(), state.DefaultLocalNodeName)
}
func TestJobPrefixRunsPG(t *testing.T) {
	st, ctx := pgStore(t)
	jobPrefixRunsSuite(t, st, resolveDefaultLocal(t, ctx, st))
}

// The prefix run store (ADR-20261211103408): a listing reserves a run,
// is leased to one lister, records its objects and result, and a task of
// its run holds a credential only while its attempt holds the lease.
func jobPrefixRunsSuite(t *testing.T, st jobPrefixTestStore, nodeID string) {
	ctx := context.Background()
	b := seedRecoveryBucket(t, st)
	if _, err := st.ClaimObjectBucket(ctx, b.AccountID, b.AppID, b.ID, "create", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishObjectBucket(ctx, b.ID, "create", "ready"); err != nil {
		t.Fatal(err)
	}
	job, err := st.JobCreate(ctx, b.AccountID, "prefix-"+uuid.NewString()[:8], "batch", "registry.example/worker@sha256:"+strings.Repeat("a", 64),
		[]string{"/bin/true"}, 512, 300, 10, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	spec := state.JobPrefixSpec{AppID: b.AppID, BucketID: b.ID, Prefix: "in/", PerTask: 2, OutputPrefix: "out/"}

	// The job's stored prefix.
	if _, err := st.JobInputPrefix(ctx, b.AccountID, job.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("missing prefix = %v", err)
	}
	if err := st.UpsertJobInputPrefix(ctx, state.JobInputPrefix{JobID: job.ID, AccountID: b.AccountID, Spec: spec, Incremental: true}); err != nil {
		t.Fatal(err)
	}
	stored, err := st.JobInputPrefix(ctx, b.AccountID, job.ID)
	if err != nil || !stored.Incremental || stored.Spec.Prefix != "in/" || stored.Spec.OutputPrefix != "out/" {
		t.Fatalf("stored prefix = %+v, %v", stored, err)
	}
	if _, err := st.JobInputPrefix(ctx, uuid.NewString(), job.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-account prefix = %v", err)
	}
	if err := st.ResetJobPrefixCheckpoint(ctx, b.AccountID, job.ID); err != nil {
		t.Fatal(err)
	}

	// A listing is leased to one lister at a time.
	listing := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: b.AccountID, TriggerKind: "manual", Spec: spec, RunRequest: []byte(`{}`)}
	if err := st.CreateJobPrefixListing(ctx, listing); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateJobPrefixListing(ctx, listing); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("duplicate listing = %v", err)
	}
	claimed, ok, err := st.ClaimJobPrefixListing(ctx, time.Minute)
	if err != nil || !ok || claimed.RunID != listing.RunID || claimed.LeaseToken == "" || claimed.Attempts != 1 || claimed.Spec.PerTask != 2 {
		t.Fatalf("claim = %+v %v %v", claimed, ok, err)
	}
	if _, ok, err := st.ClaimJobPrefixListing(ctx, time.Minute); err != nil || ok {
		t.Fatalf("second claim while leased = %v %v", ok, err)
	}
	if held, err := st.HoldJobPrefixListing(ctx, listing.RunID, claimed.LeaseToken, time.Minute); err != nil || !held {
		t.Fatalf("held = %v %v", held, err)
	}
	if held, _ := st.HoldJobPrefixListing(ctx, listing.RunID, uuid.NewString(), time.Minute); held {
		t.Fatal("a stale lease holds the listing")
	}
	if dispatch, err := st.JobPrefixListingForDispatch(ctx, listing.RunID); err != nil || dispatch.Status != state.JobPrefixListingListing {
		t.Fatalf("dispatch view of a listing still listing = %+v, %v", dispatch, err)
	}

	// Objects, result and run.
	modified := time.Now().UTC().Truncate(time.Second)
	objects := []state.JobRunObject{
		{Ordinal: 0, TaskIndex: 0, Key: "in/a.txt", Size: 1, ETag: "e1", LastModified: &modified},
		{Ordinal: 1, TaskIndex: 0, Key: "in/b.txt", Size: 2, VersionID: "v2"},
		{Ordinal: 2, TaskIndex: 1, Key: "in/c.txt", Size: 3},
	}
	stale := uuid.NewString()
	if err := st.ResetJobRunObjects(ctx, listing.RunID, stale); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("reset under a stale lease = %v", err)
	}
	if err := st.InsertJobRunObjects(ctx, listing.RunID, stale, objects); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("insert under a stale lease = %v", err)
	}
	if err := st.ResetJobRunObjects(ctx, listing.RunID, claimed.LeaseToken); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertJobRunObjects(ctx, listing.RunID, claimed.LeaseToken, objects); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.JobRunObjectsForTask(ctx, listing.RunID, 1); len(got) != 1 {
		t.Fatalf("a stale lease wrote objects: %+v", got)
	}
	first, err := st.JobRunObjectsForTask(ctx, listing.RunID, 0)
	if err != nil || len(first) != 2 || first[0].Key != "in/a.txt" || first[1].VersionID != "v2" || first[0].LastModified == nil || !first[0].LastModified.Equal(modified) {
		t.Fatalf("task 0 objects = %+v, %v", first, err)
	}
	listedAt := time.Now().UTC().Truncate(time.Microsecond)
	if err := st.RecordJobPrefixListingResult(ctx, listing.RunID, uuid.NewString(), state.JobPrefixListingResult{Listed: 5, ListedAt: time.Now()}); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("result under a stale lease = %v", err)
	}
	if err := st.RecordJobPrefixListingResult(ctx, listing.RunID, claimed.LeaseToken, state.JobPrefixListingResult{
		Listed: 5, Selected: 3, SkippedExisting: 1, Tasks: 2, BucketName: b.Name, Endpoint: "https://s3.example.test", Region: "us-east-1", ListedAt: listedAt,
	}); err != nil {
		t.Fatal(err)
	}
	run, _, err := st.JobRunCreate(ctx, job.ID, b.AccountID, "manual", nil, nil, nil, nil, 2, state.JobRunOptions{ID: listing.RunID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishJobPrefixListing(ctx, listing.RunID, claimed.LeaseToken, state.JobPrefixListingListed); err != nil {
		t.Fatal(err)
	}
	dispatch, err := st.JobPrefixListingForDispatch(ctx, run.ID)
	if err != nil || dispatch.Status != state.JobPrefixListingListed || dispatch.Endpoint != "https://s3.example.test" || dispatch.BucketName != b.Name ||
		dispatch.Spec.OutputPrefix != "out/" {
		t.Fatalf("dispatch listing = %+v, %v", dispatch, err)
	}
	if cancelled, err := st.CancelJobPrefixListing(ctx, b.AccountID, run.ID); err != nil || cancelled {
		t.Fatalf("cancel of a listed run = %v %v", cancelled, err)
	}

	// A task's credential lives with its attempt.
	instanceID, lease := uuid.NewString(), uuid.NewString()
	if _, err := st.CreateAndClaimJobInstance(ctx, instanceID, job.ID, run.ID, 0, "cold_booting", 512, nodeID, instanceID, lease,
		time.Now().Add(10*time.Minute), nodeID); err != nil {
		t.Fatal(err)
	}
	rt, err := st.JobTaskRuntime(ctx, run.ID, 0)
	if err != nil || !rt.Live(time.Now()) || rt.InstanceID != instanceID || rt.AccountID != b.AccountID || rt.JobID != job.ID {
		t.Fatalf("task runtime = %+v, %v", rt, err)
	}
	capability := state.JobPrefixTaskCapability(run.ID, 0, instanceID, lease)
	if !state.JobPrefixTaskCapabilityMatches(rt, capability) || state.JobPrefixTaskCapabilityMatches(rt, state.JobPrefixTaskCapability(run.ID, 1, instanceID, lease)) {
		t.Fatal("capability does not bind the task")
	}
	workload := st.(state.ObjectWorkloadCredentialStore)
	now := time.Now().UTC().Truncate(time.Second)
	credential := state.ObjectWorkloadCredential{ID: uuid.NewString(), AccountID: b.AccountID, BucketID: b.ID, InstanceID: instanceID,
		AccessKeyID:  state.ObjectWorkloadCredentialAccessKeyPrefix + strings.Repeat("J", 20-len(state.ObjectWorkloadCredentialAccessKeyPrefix)),
		SecretSealed: []byte("seal"), KID: "age1", Permission: state.ObjectBucketPermissionReadWrite, KeyPrefix: "in/",
		JobRunID: run.ID, TaskIndex: 0, WriteKeyPrefix: "out/", CreatedAt: now, ExpiresAt: now.Add(api.WorkloadObjectCredentialTTL)}
	if err := workload.CreateObjectWorkloadCredential(ctx, credential); err != nil {
		t.Fatal(err)
	}
	resolved, bucket, err := st.ResolveObjectS3Credential(ctx, credential.AccessKeyID)
	if err != nil || bucket.ID != b.ID || resolved.KeyPrefix != "in/" || resolved.WriteKeyPrefix != "out/" ||
		resolved.Permission != state.ObjectBucketPermissionReadWrite || resolved.ManagedAppID != b.AppID {
		t.Fatalf("job credential = %+v on %s, %v", resolved, bucket.ID, err)
	}
	if err := st.JobTaskCompleteClaimedWithLogs(ctx, run.ID, 0, instanceID, lease, "succeeded", 0, "", "", "", false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ResolveObjectS3Credential(ctx, credential.AccessKeyID); err == nil {
		t.Fatal("job credential outlived its attempt")
	}
	if rt, err := st.JobTaskRuntime(ctx, run.ID, 0); err != nil || rt.Live(time.Now()) {
		t.Fatalf("finished task runtime = %+v, %v", rt, err)
	}

	// An empty listing moves the incremental checkpoint; a cancelled one
	// is never claimed; a retried one waits for its time.
	empty := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: b.AccountID, TriggerKind: "scheduled", Spec: spec, RunRequest: []byte(`{}`)}
	if err := st.CreateJobPrefixListing(ctx, empty); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err = st.ClaimJobPrefixListing(ctx, time.Minute)
	if err != nil || !ok || claimed.RunID != empty.RunID {
		t.Fatalf("claim empty = %+v %v %v", claimed, ok, err)
	}
	emptyAt := time.Now().UTC().Truncate(time.Microsecond)
	if err := st.RecordJobPrefixListingResult(ctx, empty.RunID, claimed.LeaseToken, state.JobPrefixListingResult{Listed: 4, ListedAt: emptyAt}); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishJobPrefixListing(ctx, empty.RunID, claimed.LeaseToken, state.JobPrefixListingEmpty); err != nil {
		t.Fatal(err)
	}
	if checkpoint, err := st.JobPrefixCheckpoint(ctx, job.ID); err != nil || !checkpoint.Equal(emptyAt) {
		t.Fatalf("checkpoint = %v, %v; want %v", checkpoint, err, emptyAt)
	}
	if listings, err := st.JobPrefixListingsForJob(ctx, b.AccountID, job.ID, 10); err != nil || len(listings) != 2 || listings[0].RunID != empty.RunID {
		t.Fatalf("listings for job = %+v, %v", listings, err)
	}

	// A listing of another prefix does not move the stored prefix's
	// checkpoint; re-storing the same prefix keeps it, a new prefix resets it.
	other := spec
	other.Prefix = "other/"
	elsewhere := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: b.AccountID, TriggerKind: "manual", Spec: other, RunRequest: []byte(`{}`)}
	if err := st.CreateJobPrefixListing(ctx, elsewhere); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err = st.ClaimJobPrefixListing(ctx, time.Minute)
	if err != nil || !ok || claimed.RunID != elsewhere.RunID {
		t.Fatalf("claim other prefix = %+v %v %v", claimed, ok, err)
	}
	if err := st.RecordJobPrefixListingResult(ctx, elsewhere.RunID, claimed.LeaseToken, state.JobPrefixListingResult{Listed: 1, ListedAt: emptyAt.Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishJobPrefixListing(ctx, elsewhere.RunID, claimed.LeaseToken, state.JobPrefixListingEmpty); err != nil {
		t.Fatal(err)
	}
	if checkpoint, err := st.JobPrefixCheckpoint(ctx, job.ID); err != nil || !checkpoint.Equal(emptyAt) {
		t.Fatalf("checkpoint after another prefix's run = %v, %v; want %v", checkpoint, err, emptyAt)
	}
	if err := st.UpsertJobInputPrefix(ctx, state.JobInputPrefix{JobID: job.ID, AccountID: b.AccountID, Spec: spec, Incremental: true}); err != nil {
		t.Fatal(err)
	}
	if checkpoint, err := st.JobPrefixCheckpoint(ctx, job.ID); err != nil || !checkpoint.Equal(emptyAt) {
		t.Fatalf("checkpoint after re-storing the prefix = %v, %v; want %v", checkpoint, err, emptyAt)
	}
	third := spec
	third.Prefix = "third/"
	if err := st.UpsertJobInputPrefix(ctx, state.JobInputPrefix{JobID: job.ID, AccountID: b.AccountID, Spec: third, Incremental: true}); err != nil {
		t.Fatal(err)
	}
	if checkpoint, err := st.JobPrefixCheckpoint(ctx, job.ID); err != nil || !checkpoint.IsZero() {
		t.Fatalf("checkpoint after a new prefix = %v, %v; want none", checkpoint, err)
	}

	cancelled := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: b.AccountID, TriggerKind: "manual", Spec: spec, RunRequest: []byte(`{}`)}
	if err := st.CreateJobPrefixListing(ctx, cancelled); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.CancelJobPrefixListing(ctx, b.AccountID, cancelled.RunID); err != nil || !ok {
		t.Fatalf("cancel listing = %v %v", ok, err)
	}
	if dispatch, err := st.JobPrefixListingForDispatch(ctx, cancelled.RunID); err != nil || dispatch.Status != state.JobPrefixListingCancelled {
		t.Fatalf("dispatch view of a cancelled listing = %+v, %v", dispatch, err)
	}
	if _, ok, err := st.ClaimJobPrefixListing(ctx, time.Minute); err != nil || ok {
		t.Fatalf("claimed a cancelled listing: %v %v", ok, err)
	}

	retried := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: b.AccountID, TriggerKind: "manual", Spec: spec, RunRequest: []byte(`{}`)}
	if err := st.CreateJobPrefixListing(ctx, retried); err != nil {
		t.Fatal(err)
	}
	claimed, _, _ = st.ClaimJobPrefixListing(ctx, time.Minute)
	if err := st.RetryJobPrefixListing(ctx, retried.RunID, claimed.LeaseToken, time.Now().Add(time.Hour), "provider unavailable"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.ClaimJobPrefixListing(ctx, time.Minute); err != nil || ok {
		t.Fatalf("claimed a listing before its retry time: %v %v", ok, err)
	}
	failed := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: b.AccountID, TriggerKind: "manual", Spec: spec, RunRequest: []byte(`{}`)}
	if err := st.CreateJobPrefixListing(ctx, failed); err != nil {
		t.Fatal(err)
	}
	claimed, _, _ = st.ClaimJobPrefixListing(ctx, time.Minute)
	if err := st.FailJobPrefixListing(ctx, failed.RunID, claimed.LeaseToken, api.CodeJobPrefixTooLarge, "too many"); err != nil {
		t.Fatal(err)
	}
	got, err := st.JobPrefixListing(ctx, b.AccountID, failed.RunID)
	if err != nil || got.Status != state.JobPrefixListingFailed || got.ErrorCode != api.CodeJobPrefixTooLarge || got.FinishedAt == nil {
		t.Fatalf("failed listing = %+v, %v", got, err)
	}
	jobPrefixOccurrenceSuite(t, st, job, b.AccountID, spec)
	jobPrefixReplaySuite(t, st, job, b.AccountID, spec)
	if err := st.DeleteJobInputPrefix(ctx, b.AccountID, job.ID); err != nil {
		t.Fatal(err)
	}
}

// A scheduled listing records its occurrence once, linked to its run
// (ADR-20261211103408 amendment 1).
func jobPrefixOccurrenceSuite(t *testing.T, st jobPrefixTestStore, job state.Job, accountID string, spec state.JobPrefixSpec) {
	ctx := context.Background()
	scheduledFor := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	manual := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: accountID, TriggerKind: "manual", Spec: spec,
		ScheduledFor: &scheduledFor, ScheduleRevision: 1}
	if err := st.CreateJobPrefixListing(ctx, manual); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("a manual listing with an occurrence = %v", err)
	}
	listing := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: accountID, TriggerKind: "scheduled", Spec: spec,
		ScheduledFor: &scheduledFor, ScheduleRevision: 1}
	if err := st.CreateJobPrefixListing(ctx, listing); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := st.ClaimJobPrefixListing(ctx, time.Minute)
	if err != nil || !ok || claimed.RunID != listing.RunID || claimed.ScheduledFor == nil || !claimed.ScheduledFor.Equal(scheduledFor) || claimed.ScheduleRevision != 1 {
		t.Fatalf("claimed scheduled listing = %+v %v %v", claimed, ok, err)
	}
	run, _, err := st.JobRunCreate(ctx, job.ID, accountID, "scheduled", nil, nil, nil, nil, 1, state.JobRunOptions{ID: listing.RunID})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := st.RecordJobPrefixOccurrence(ctx, state.JobPrefixOccurrence{Listing: claimed, Status: "queued"}); err != nil {
			t.Fatalf("record occurrence %d: %v", i, err)
		}
	}
	occurrences, err := st.ScheduleOccurrenceListByJob(ctx, job.ID, 10, "")
	if err != nil || len(occurrences) != 1 || occurrences[0].JobRunID != run.ID || !occurrences[0].ScheduledFor.Equal(scheduledFor) ||
		occurrences[0].Status != "queued" || occurrences[0].ScheduleRevision != 1 {
		t.Fatalf("occurrences = %+v, %v", occurrences, err)
	}
	linked, err := st.JobRunGetByID(ctx, run.ID)
	if err != nil || linked.OccurrenceID != occurrences[0].ID {
		t.Fatalf("run occurrence = %q, want %q (%v)", linked.OccurrenceID, occurrences[0].ID, err)
	}

	later := scheduledFor.Add(time.Minute)
	empty := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: accountID, TriggerKind: "scheduled", Spec: spec,
		ScheduledFor: &later, ScheduleRevision: 1}
	if err := st.RecordJobPrefixOccurrence(ctx, state.JobPrefixOccurrence{Listing: empty, Status: "succeeded", Reason: "no objects to process"}); err != nil {
		t.Fatal(err)
	}
	occurrences, err = st.ScheduleOccurrenceListByJob(ctx, job.ID, 10, "")
	if err != nil || len(occurrences) != 2 || occurrences[0].Status != "succeeded" || occurrences[0].JobRunID != "" || occurrences[0].FinishedAt == nil {
		t.Fatalf("empty occurrence = %+v, %v", occurrences, err)
	}

	// A run cancelled before the lister links its occurrence never changes
	// status again: the occurrence must start cancelled, not queued.
	cancelledFor := later.Add(time.Minute)
	cancelledListing := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: accountID, TriggerKind: "scheduled", Spec: spec,
		ScheduledFor: &cancelledFor, ScheduleRevision: 1}
	cancelledRun, _, err := st.JobRunCreate(ctx, job.ID, accountID, "scheduled", nil, nil, nil, nil, 1, state.JobRunOptions{ID: cancelledListing.RunID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.JobRunCancel(ctx, cancelledRun.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordJobPrefixOccurrence(ctx, state.JobPrefixOccurrence{Listing: cancelledListing, Status: "queued"}); err != nil {
		t.Fatal(err)
	}
	occurrences, err = st.ScheduleOccurrenceListByJob(ctx, job.ID, 10, "")
	if err != nil || len(occurrences) != 3 || occurrences[0].JobRunID != cancelledRun.ID || occurrences[0].Status != "cancelled" || occurrences[0].FinishedAt == nil {
		t.Fatalf("occurrence of a run cancelled before its link = %+v, %v", occurrences, err)
	}
}

// A replay of a prefix run's failed inputs gets the source's listing,
// finished as listed with the source's listing time, and the failed tasks'
// objects under the replay's indexes (ADR-20261211103408 amendment 2).
func jobPrefixReplaySuite(t *testing.T, st jobPrefixTestStore, job state.Job, accountID string, spec state.JobPrefixSpec) {
	ctx := context.Background()
	images, ok := st.(state.JobImageMaterializationStore)
	if !ok {
		t.Fatal("store cannot materialize job images")
	}
	if _, err := images.JobSetImageMaterialization(ctx, job.ID, job.ImageRef, "ready",
		"sha256:"+strings.Repeat("b", 64), "jobs/prefix-replay.ext4", ""); err != nil {
		t.Fatal(err)
	}
	listing := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: accountID, TriggerKind: "manual", Spec: spec, RunRequest: []byte(`{}`)}
	if err := st.CreateJobPrefixListing(ctx, listing); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := st.ClaimJobPrefixListing(ctx, time.Minute)
	if err != nil || !ok || claimed.RunID != listing.RunID {
		t.Fatalf("claim = %+v %v %v", claimed, ok, err)
	}
	objects := []state.JobRunObject{
		{Ordinal: 0, TaskIndex: 0, Key: "in/a.txt", Size: 1},
		{Ordinal: 1, TaskIndex: 1, Key: "in/b.txt", Size: 2, VersionID: "v2"},
		{Ordinal: 2, TaskIndex: 1, Key: "in/c.txt", Size: 3},
		{Ordinal: 3, TaskIndex: 2, Key: "in/d.txt", Size: 4},
	}
	if err := st.InsertJobRunObjects(ctx, listing.RunID, claimed.LeaseToken, objects); err != nil {
		t.Fatal(err)
	}
	listedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	if err := st.RecordJobPrefixListingResult(ctx, listing.RunID, claimed.LeaseToken, state.JobPrefixListingResult{
		Listed: 9, Selected: 4, Tasks: 3, BucketName: "replay-bucket", Endpoint: "https://s3.example.test", Region: "us-east-1", ListedAt: listedAt,
	}); err != nil {
		t.Fatal(err)
	}
	run, _, err := st.JobRunCreate(ctx, job.ID, accountID, "manual", nil, nil, nil, nil, 3, state.JobRunOptions{ID: listing.RunID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishJobPrefixListing(ctx, listing.RunID, claimed.LeaseToken, state.JobPrefixListingListed); err != nil {
		t.Fatal(err)
	}
	for index, status := range []string{"succeeded", "failed", "succeeded"} {
		exit, class, message := 0, "", ""
		if status == "failed" {
			exit, class, message = 1, "failed", "boom"
		}
		if err := st.JobTaskMarkTerminal(ctx, run.ID, index, status, exit, class, message, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.JobRunRecompute(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	replay, fanned, err := st.JobRunReplayFailed(ctx, run.ID, accountID)
	if err != nil || len(fanned) != 1 || fanned[0].SourceTaskIndex == nil || *fanned[0].SourceTaskIndex != 1 {
		t.Fatalf("replay = %+v, tasks %+v, %v", replay, fanned, err)
	}
	got, err := st.JobPrefixListing(ctx, accountID, replay.ID)
	if err != nil || got.Status != state.JobPrefixListingListed || got.TriggerKind != "manual" || got.Tasks != 1 || got.SelectedCount != 2 ||
		got.ListedAt == nil || !got.ListedAt.Equal(listedAt) || got.BucketName != "replay-bucket" || got.Spec.OutputPrefix != spec.OutputPrefix ||
		got.ScheduledFor != nil {
		t.Fatalf("replay listing = %+v, %v", got, err)
	}
	replayed, err := st.JobRunObjectsForTask(ctx, replay.ID, 0)
	if err != nil || len(replayed) != 2 || replayed[0].Key != "in/b.txt" || replayed[0].VersionID != "v2" || replayed[1].Key != "in/c.txt" {
		t.Fatalf("replay objects = %+v, %v", replayed, err)
	}
	if none, err := st.JobRunObjectsForTask(ctx, replay.ID, 1); err != nil || len(none) != 0 {
		t.Fatalf("replay has objects beyond its tasks: %+v, %v", none, err)
	}
}
