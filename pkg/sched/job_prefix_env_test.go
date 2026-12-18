// adr: 20261211103408
package sched_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// A prefix run's task learns where its objects and its run-scoped
// credential are, through the AWS container credentials variables, with a
// capability bound to this attempt. Other runs get nothing.
func TestJobPrefixDispatchEnv(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "prefix-env@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	job, err := store.JobCreate(ctx, acct.ID, "thumbs", "batch", "registry.example/w:v1", []string{"/bin/true"}, 512, 300, 10, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	spec := state.JobPrefixSpec{AppID: uuid.NewString(), BucketID: uuid.NewString(), Prefix: "in/", PerTask: 1, OutputPrefix: "out/"}
	l := state.JobPrefixListing{RunID: uuid.NewString(), JobID: job.ID, AccountID: acct.ID, TriggerKind: "manual", Spec: spec, RunRequest: []byte(`{}`)}
	if err := store.CreateJobPrefixListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	claimed, _, err := store.ClaimJobPrefixListing(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InsertJobRunObjects(ctx, l.RunID, claimed.LeaseToken, []state.JobRunObject{{Ordinal: 0, TaskIndex: 0, Key: "in/a.jpg", Size: 1, VersionID: "v1"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordJobPrefixListingResult(ctx, l.RunID, claimed.LeaseToken, state.JobPrefixListingResult{Listed: 1, Selected: 1, Tasks: 1,
		BucketName: "assets", Endpoint: "https://s3.example.test", Region: "us-east-1", Versioned: true, ListedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.JobRunCreate(ctx, job.ID, acct.ID, "manual", nil, nil, nil, nil, 1, state.JobRunOptions{ID: l.RunID}); err != nil {
		t.Fatal(err)
	}
	engine, err := sched.NewEngine(ctx, store, sched.NewNodeLedger(), nil, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	instanceID, lease := uuid.NewString(), uuid.NewString()
	// The run exists but its listing is not marked listed yet: its tasks
	// wait, and a task that got through anyway gets no partial context.
	engine.WithPublicAPIURL("https://api.example.test/")
	if !engine.XJobPrefixListingPending(ctx, l.RunID) {
		t.Fatal("dispatch would start a task before its listing finished")
	}
	if env, err := engine.XJobPrefixDispatchEnv(ctx, l.RunID, 0, instanceID, lease); err == nil {
		t.Fatalf("a task of an unfinished listing got an environment: %v", env)
	}
	if err := store.FinishJobPrefixListing(ctx, l.RunID, claimed.LeaseToken, state.JobPrefixListingListed); err != nil {
		t.Fatal(err)
	}
	if engine.XJobPrefixListingPending(ctx, l.RunID) || engine.XJobPrefixListingPending(ctx, uuid.NewString()) {
		t.Fatal("dispatch holds back a listed prefix run or an ordinary run")
	}
	engine.WithPublicAPIURL("")
	if _, err := engine.XJobPrefixDispatchEnv(ctx, l.RunID, 0, instanceID, lease); err == nil {
		t.Fatal("a scheduler without GREGALE_API_URL started a prefix task")
	}
	engine.WithPublicAPIURL("https://api.example.test/")
	env, err := engine.XJobPrefixDispatchEnv(ctx, l.RunID, 0, instanceID, lease)
	if err != nil {
		t.Fatal(err)
	}
	base := "https://api.example.test/v1/runtime/job-runs/" + l.RunID + "/tasks/0"
	for key, want := range map[string]string{
		"AWS_CONTAINER_CREDENTIALS_FULL_URI": api.JobPrefixTaskCredentialsEndpoint,
		api.JobPrefixTaskCredentialsURLEnv:   base + "/object-credentials",
		"AWS_CONTAINER_AUTHORIZATION_TOKEN":  state.JobPrefixTaskCapability(l.RunID, 0, instanceID, lease),
		"AWS_ENDPOINT_URL_S3":                "https://s3.example.test",
		"AWS_REGION":                         "us-east-1",
		"GREGALE_INPUT_BUCKET":               "assets",
		"GREGALE_INPUT_PREFIX":               "in/",
		"GREGALE_OUTPUT_PREFIX":              "out/",
		"GREGALE_INPUT_OBJECTS_URL":          base + "/objects",
		"GREGALE_INPUT_COUNT":                "1",
		"GREGALE_INPUT_KEY":                  "in/a.jpg",
		"GREGALE_INPUT_VERSION_ID":           "v1",
	} {
		if env[key] != want {
			t.Errorf("%s = %q, want %q", key, env[key], want)
		}
	}
	if strings.Contains(env["AWS_CONTAINER_AUTHORIZATION_TOKEN"], lease) {
		t.Fatal("the capability carries the raw lease token")
	}
	if env, err := engine.XJobPrefixDispatchEnv(ctx, uuid.NewString(), 0, instanceID, lease); err != nil || env != nil {
		t.Fatalf("ordinary run env = %v, %v", env, err)
	}
}

// A due occurrence of a job that stores a prefix records one listing for
// apid to list, under an ID derived from the occurrence, and no run.
func TestScheduledPrefixJobRecordsOneListing(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "prefix-cron@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	job, err := store.JobCreateScheduledIfUnderQuota(ctx, state.Job{AccountID: acct.ID, Name: "nightly-ingest", Kind: "recurring",
		ImageRef: "ghcr.io/example/worker:v1", Command: []string{"/app/run"}, RAMMB: 256, TaskTimeoutS: 60, MaxParallelism: 2, RetryMax: 1,
		CronSchedule: "* * * * *", CronTimezone: "UTC", EnvOverrides: json.RawMessage(`{"MODE":"nightly"}`)}, 10)
	if err != nil {
		t.Fatal(err)
	}
	spec := state.JobPrefixSpec{AppID: uuid.NewString(), BucketID: uuid.NewString(), Prefix: "drops/", PerTask: 1}
	if err := store.UpsertJobInputPrefix(ctx, state.JobInputPrefix{JobID: job.ID, AccountID: acct.ID, Spec: spec, Incremental: true}); err != nil {
		t.Fatal(err)
	}
	now := job.CreatedAt.Add(2 * time.Minute).UTC()
	sched.XScheduledJobsTick(ctx, store, now)
	sched.XScheduledJobsTick(ctx, store, now)
	if runs, err := store.JobRunListByJob(ctx, job.ID, 10, 0); err != nil || len(runs) != 0 {
		t.Fatalf("scheduled prefix job created runs: %+v, %v", runs, err)
	}
	listings, err := store.JobPrefixListingsForJob(ctx, acct.ID, job.ID, 10)
	if err != nil || len(listings) != 1 || listings[0].TriggerKind != "scheduled" || !listings[0].Spec.Incremental || listings[0].Spec.Prefix != "drops/" {
		t.Fatalf("scheduled listings = %+v, %v", listings, err)
	}
	// The listing keeps its occurrence and the job's environment for the run
	// it becomes (ADR-20261211103408 amendment 1).
	listing, err := store.JobPrefixListing(ctx, acct.ID, listings[0].RunID)
	if err != nil || listing.ScheduledFor == nil || listing.ScheduleRevision < 1 || listing.ScheduledFor.After(now) {
		t.Fatalf("scheduled listing occurrence = %+v, %v", listing, err)
	}
	var request api.CreateJobRunRequest
	if err := json.Unmarshal(listing.RunRequest, &request); err != nil || request.EnvOverrides["MODE"] != "nightly" {
		t.Fatalf("scheduled run request = %s, %v", listing.RunRequest, err)
	}
}

// Under overlap=skip, an occurrence of a prefix job is skipped while an
// earlier scheduled listing is still listing, and runs once it ended.
func TestScheduledPrefixJobSkipsOverlap(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "prefix-overlap@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	job, err := store.JobCreateScheduledIfUnderQuota(ctx, state.Job{AccountID: acct.ID, Name: "overlap-ingest", Kind: "recurring",
		ImageRef: "ghcr.io/example/worker:v1", Command: []string{"/app/run"}, RAMMB: 256, TaskTimeoutS: 60, MaxParallelism: 2, RetryMax: 1,
		CronSchedule: "* * * * *", CronTimezone: "UTC",
		SchedulePolicy: &workpolicy.SchedulePolicy{Version: workpolicy.Version, Overlap: "skip", MissedRuns: "skip"}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	spec := state.JobPrefixSpec{AppID: uuid.NewString(), BucketID: uuid.NewString(), Prefix: "drops/", PerTask: 1}
	if err := store.UpsertJobInputPrefix(ctx, state.JobInputPrefix{JobID: job.ID, AccountID: acct.ID, Spec: spec}); err != nil {
		t.Fatal(err)
	}
	first := job.CreatedAt.Truncate(time.Minute).Add(2 * time.Minute).UTC()
	listings := func() []state.JobPrefixListing {
		t.Helper()
		out, err := store.JobPrefixListingsForJob(ctx, acct.ID, job.ID, 10)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	sched.XScheduledJobsTick(ctx, store, first)
	sched.XScheduledJobsTick(ctx, store, first) // a retried tick is not its own overlap
	if got := listings(); len(got) != 1 {
		t.Fatalf("first occurrence listings = %+v", got)
	}
	sched.XScheduledJobsTick(ctx, store, first.Add(time.Minute))
	got := listings()
	if len(got) != 1 {
		t.Fatalf("an overlapping occurrence recorded a listing: %+v", got)
	}
	if _, err := store.CancelJobPrefixListing(ctx, acct.ID, got[0].RunID); err != nil {
		t.Fatal(err)
	}
	sched.XScheduledJobsTick(ctx, store, first.Add(2*time.Minute))
	if got := listings(); len(got) != 2 {
		t.Fatalf("the occurrence after the overlap ended = %+v", got)
	}
}
