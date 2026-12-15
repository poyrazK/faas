package state

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// TestMemEnvironmentGitOpsJobInputPrefix covers ADR-20261211103408
// amendment 1: a GitOps schedule's input_prefix resolves to a stored job
// prefix, gates readiness, and lets the listed prefix run through.
func TestMemEnvironmentGitOpsJobInputPrefix(t *testing.T) {
	store := NewMemStore()
	if store.objectBuckets == nil {
		store.objectBuckets = map[string]ObjectBucket{}
	}
	account, jobApp, webApp, bucketID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	store.objectBuckets[bucketID] = ObjectBucket{ID: bucketID, AccountID: account, AppID: webApp, Name: "uploads", Scope: api.DefaultEnvScope, State: "ready"}
	resources := []gitOpsIntentResource{{Resource: "workload/web", AppID: webApp}, {Resource: "workload/thumbs", AppID: jobApp}}
	snapshot := gitOpsIntentSnapshot{Plan: api.PlanHobby, Resources: resources}
	image := "registry.example/thumbs@sha256:" + strings.Repeat("c", 64)
	prefix := &api.EnvironmentJobInputPrefix{Bucket: "uploads", Workload: "web", Prefix: "in/", OutputPrefix: "thumbs/", Incremental: true}
	schedule := &api.EnvironmentJobSchedule{Cron: "0 * * * *", Timezone: "UTC", InputPrefix: prefix}
	workload := api.EnvironmentWorkload{Source: &api.EnvironmentWorkloadSource{Kind: "image", Image: image},
		Runtime: json.RawMessage(`{"execution_mode":"job"}`), Schedule: schedule}
	app := gitOpsIntentApp{ID: jobApp, WorkloadClass: WorkloadClassJob}
	row := EnvironmentWorkloadIntent{AccountID: account, AppID: jobApp, EnvironmentID: uuid.NewString(), Source: workload.Source,
		Runtime: map[string]json.RawMessage{"execution_mode": json.RawMessage(`"job"`)}, Schedule: schedule}

	// A bucket that doesn't exist yet (a later deploy creates it) leaves the
	// Job without a stored prefix: it is not ready until activation binds it.
	pending := row
	pending.Schedule = &api.EnvironmentJobSchedule{Cron: "0 * * * *", Timezone: "UTC",
		InputPrefix: &api.EnvironmentJobInputPrefix{Bucket: "later", Workload: "web"}}
	pendingLinked, err := store.syncEnvironmentGitOpsJobLocked(EnvironmentGitSource{ID: "source-1"}, pending, app, workload, snapshot, true)
	if err != nil {
		t.Fatalf("an unresolved bucket must not block the apply: %v", err)
	}
	if _, err := store.JobInputPrefix(t.Context(), account, pendingLinked.JobID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unresolved bucket stored a prefix: %v", err)
	}
	pendingGraph := EnvironmentWorkloadGraph{ResourceIDs: map[string]string{"workload/web": webApp}}
	pendingMember := EnvironmentWorkloadGraphMember{AppID: jobApp, JobID: pendingLinked.JobID}
	if store.environmentGitOpsJobPrefixReadyLocked(pendingGraph, pendingMember, pendingLinked) {
		t.Fatal("a Job without its prefix must not be ready")
	}
	laterID := uuid.NewString()
	store.objectBuckets[laterID] = ObjectBucket{ID: laterID, AccountID: account, AppID: webApp, Name: "later", Scope: api.DefaultEnvScope, State: "ready"}
	store.bindEnvironmentGitOpsJobPrefixLocked(pendingGraph, pendingMember, pendingLinked)
	if !store.environmentGitOpsJobPrefixReadyLocked(pendingGraph, pendingMember, pendingLinked) {
		t.Fatal("activation did not bind the prefix once its bucket existed")
	}
	delete(store.jobs, pendingLinked.JobID)
	delete(store.jobPrefixLocked().prefixes, pendingLinked.JobID)

	linked, err := store.syncEnvironmentGitOpsJobLocked(EnvironmentGitSource{ID: "source-1"}, row, app, workload, snapshot, true)
	if err != nil {
		t.Fatalf("create GitOps prefix Job: %v", err)
	}
	stored, err := store.JobInputPrefix(t.Context(), account, linked.JobID)
	if err != nil {
		t.Fatalf("stored prefix: %v", err)
	}
	want := JobPrefixSpec{AppID: webApp, BucketID: bucketID, Prefix: "in/", PerTask: 1, OutputPrefix: "thumbs/", Incremental: true}
	if !stored.Incremental || stored.Spec.AppID != want.AppID || stored.Spec.BucketID != want.BucketID || stored.Spec.Prefix != want.Prefix ||
		stored.Spec.PerTask != 1 || stored.Spec.OutputPrefix != want.OutputPrefix || !stored.Spec.Incremental {
		t.Fatalf("stored prefix = %+v, want %+v", stored, want)
	}

	graph := EnvironmentWorkloadGraph{ResourceIDs: map[string]string{"workload/web": webApp, "workload/thumbs": jobApp}}
	member := EnvironmentWorkloadGraphMember{AppID: jobApp, JobID: linked.JobID}
	if !store.environmentGitOpsJobPrefixReadyLocked(graph, member, linked) {
		t.Fatal("the stored prefix should match its intent")
	}
	changed := linked
	changed.Schedule = &api.EnvironmentJobSchedule{Cron: "0 * * * *", Timezone: "UTC",
		InputPrefix: &api.EnvironmentJobInputPrefix{Bucket: "uploads", Workload: "web", Prefix: "other/", Incremental: true}}
	if store.environmentGitOpsJobPrefixReadyLocked(graph, member, changed) {
		t.Fatal("a stored prefix for another spec must not be ready")
	}
	unprefixed := linked
	unprefixed.Schedule = &api.EnvironmentJobSchedule{Cron: "0 * * * *", Timezone: "UTC"}
	if store.environmentGitOpsJobPrefixReadyLocked(graph, member, unprefixed) {
		t.Fatal("a stored prefix the intent doesn't name must not be ready")
	}

	job := store.jobs[linked.JobID]
	runID := uuid.NewString()
	scheduledFor := time.Now().UTC().Truncate(time.Hour)
	listing := JobPrefixListing{RunID: runID, JobID: job.ID, AccountID: account, TriggerKind: "scheduled", Spec: stored.Spec,
		ScheduledFor: &scheduledFor, ScheduleRevision: 1}
	if err := store.CreateJobPrefixListing(t.Context(), listing); err != nil {
		t.Fatalf("create listing: %v", err)
	}
	run := JobRun{ID: runID, JobID: job.ID, AccountID: account, Tasks: 3, InputDigest: "digest", InputManifestVersion: 1}
	if store.environmentGitOpsPrefixRunLocked(linked, job, run) {
		t.Fatal("a run whose listing is still listing must not pass")
	}
	st := store.jobPrefixLocked()
	l := st.listings[runID]
	l.Status = JobPrefixListingListed
	st.listings[runID] = l
	if !store.environmentGitOpsPrefixRunLocked(linked, job, run) {
		t.Fatal("the listed run of the stored prefix should pass")
	}
	if store.environmentGitOpsPrefixRunLocked(unprefixed, job, run) {
		t.Fatal("a schedule without input_prefix never accepts a prefix run")
	}
	manifest := run
	manifest.InputManifestURI = "obj://x/y/z"
	if store.environmentGitOpsPrefixRunLocked(linked, job, manifest) {
		t.Fatal("an input manifest run must not pass as a prefix run")
	}

	for i := 0; i < 2; i++ {
		if err := store.RecordJobPrefixOccurrence(t.Context(), JobPrefixOccurrence{Listing: listing, Status: "succeeded", Reason: "no objects to process"}); err != nil {
			t.Fatalf("record occurrence: %v", err)
		}
	}
	occurrences := 0
	for _, o := range store.scheduleOccurrences {
		if o.JobID == job.ID {
			occurrences++
			if o.Status != "succeeded" || !o.ScheduledFor.Equal(scheduledFor) || o.ScheduleRevision != 1 || o.FinishedAt == nil {
				t.Fatalf("occurrence = %+v", o)
			}
		}
	}
	if occurrences != 1 {
		t.Fatalf("occurrences = %d, want 1 (recording is idempotent)", occurrences)
	}
	if err := store.RecordJobPrefixOccurrence(t.Context(), JobPrefixOccurrence{Listing: JobPrefixListing{RunID: runID}, Status: "queued"}); err != nil {
		t.Fatalf("a listing without an occurrence records nothing: %v", err)
	}

	linked.Schedule = &api.EnvironmentJobSchedule{Cron: "0 * * * *", Timezone: "UTC"}
	workload.Schedule = linked.Schedule
	if _, err := store.syncEnvironmentGitOpsJobLocked(EnvironmentGitSource{ID: "source-1"}, linked, app, workload, snapshot, true); err != nil {
		t.Fatalf("drop input_prefix: %v", err)
	}
	if _, err := store.JobInputPrefix(t.Context(), account, linked.JobID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dropping input_prefix left the stored prefix: %v", err)
	}
}
