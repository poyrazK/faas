// adr: 20261211103408
package apidserver_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/prometheus/client_golang/prometheus"
)

// A run over a bucket prefix lists the bucket after it is accepted, skips
// objects whose output exists, creates one task per object, and gives each
// claimed task its objects and a credential that reads the prefix, writes
// only the output prefix, and dies with the attempt (ADR-20261211103408).
func TestJobPrefixRunListsDispatchesAndIssuesCredential(t *testing.T) {
	t.Cleanup(apidserver.WithTestRecipient(t))
	e := apidserver.Setup(t, api.PlanPro)
	provider := newStorageTestObjectProvider(map[string][]byte{
		"images/a.jpg": []byte("a"), "images/b.jpg": []byte("bb"), "images/sub/c.jpg": []byte("ccc"),
		"images/readme.txt": []byte("r"), "thumbs/a.webp": []byte("done"),
	}, nil)
	(*e.S()).WithObjectStorage(apidserver.ObjectRegistry(t, provider, newStorageTestObjectProvider(nil, nil), "external"))
	apidserver.SetS3Flag(t, e, true)
	metrics := prometheus.NewRegistry()
	(*e.S()).WithJobPrefixMetrics(metrics)
	store, ctx := *e.Store(), t.Context()
	bucket := apidserver.ReserveRecoveryBucket(t, e)
	if _, err := store.ClaimObjectBucket(ctx, bucket.AccountID, bucket.AppID, bucket.ID, "prefix-seed", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishObjectBucket(ctx, bucket.ID, "prefix-seed", "ready"); err != nil {
		t.Fatal(err)
	}
	apidserver.QualifyObjectAccounting(t, e, bucket.ID)
	name := apidserver.SeedJob(t, e, "thumbnails", "registry.example/worker:v1")
	// A replay needs the job's image ready and captured by the source run.
	seeded, err := store.JobGetByName(ctx, bucket.AccountID, name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.JobSetImageMaterialization(ctx, seeded.ID, seeded.ImageRef, "ready",
		"sha256:"+strings.Repeat("a", 64), "jobs/thumbnails.ext4", ""); err != nil {
		t.Fatal(err)
	}
	path := "/v1/jobs/" + name + "/runs"
	uri := fmt.Sprintf("obj://%s/%s/images/", bucket.AppID, bucket.ID)
	request := api.CreateJobRunRequest{InputPrefix: &api.JobPrefixInput{URI: uri, Include: []string{"**/*.jpg"},
		SkipIfExists: "thumbs/{stem}.webp", OutputPrefix: "thumbs/", Presign: true}}

	for _, bad := range []api.CreateJobRunRequest{
		{InputPrefix: request.InputPrefix, Tasks: 2},
		{InputPrefix: &api.JobPrefixInput{URI: uri, SkipIfExists: "thumbs/{nope}"}},
		{InputPrefix: &api.JobPrefixInput{URI: uri, Incremental: true}},
	} {
		if rec := e.Do(t, http.MethodPost, path, bad, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid prefix run %+v = %d: %s", bad.InputPrefix, rec.Code, rec.Body.String())
		}
	}

	run := decodeRun(t, e.Do(t, http.MethodPost, path, request, nil), http.StatusCreated)
	if run.AggregateStatus != "queued" || run.InputListing == nil || run.InputListing.Status != "listing" {
		t.Fatalf("accepted prefix run = %+v", run)
	}
	if got := decodeRun(t, e.Do(t, http.MethodGet, path+"/"+run.ID, nil, nil), http.StatusOK); got.AggregateStatus != "queued" || got.InputListing == nil || got.InputListing.Status != "listing" {
		t.Fatalf("listing run read = %+v", got)
	}
	if !(*e.S()).ListOneJobPrefix(ctx) {
		t.Fatal("lister found no due listing")
	}
	run = decodeRun(t, e.Do(t, http.MethodGet, path+"/"+run.ID, nil, nil), http.StatusOK)
	l := run.InputListing
	if run.Tasks != 2 || l == nil || l.Status != "listed" || l.Selected != 2 || l.SkippedExisting != 1 || l.Tasks != 2 || l.ListedAt == nil {
		t.Fatalf("listed run = %+v listing %+v", run, l)
	}
	rec := e.Do(t, http.MethodGet, path+"/"+run.ID+"/tasks", nil, nil)
	var tasks api.ListJobTasksResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &tasks) != nil || len(tasks.Tasks) != 2 ||
		tasks.Tasks[0].InputID != "0" || !strings.HasSuffix(tasks.Tasks[0].InputRef, "/images/b.jpg") ||
		!strings.HasSuffix(tasks.Tasks[1].InputRef, "/images/sub/c.jpg") {
		t.Fatalf("task inputs = %d %s", rec.Code, rec.Body.String())
	}
	instanceID, lease := uuid.NewString(), uuid.NewString()
	if err := store.JobTaskMarkClaimed(ctx, run.ID, 0, instanceID, lease, time.Now().Add(10*time.Minute), "test-node"); err != nil {
		t.Fatal(err)
	}
	capability := state.JobPrefixTaskCapability(run.ID, 0, instanceID, lease)
	runtime := fmt.Sprintf("/v1/runtime/job-runs/%s/tasks/0/", run.ID)
	for _, token := range []string{"", "wrong", state.JobPrefixTaskCapability(run.ID, 1, instanceID, lease)} {
		if rec := e.Do(t, http.MethodGet, runtime+"objects", nil, map[string]string{"Authorization": token}); rec.Code != http.StatusForbidden {
			t.Fatalf("objects with token %q = %d: %s", token, rec.Code, rec.Body.String())
		}
	}
	rec = e.Do(t, http.MethodGet, runtime+"objects", nil, map[string]string{"Authorization": capability})
	var objects api.JobPrefixTaskObjectsResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &objects) != nil || len(objects.Objects) != 1 ||
		objects.Objects[0].Key != "images/b.jpg" || objects.Objects[0].Size != 2 || objects.OutputPrefix != "thumbs/" ||
		objects.Bucket != bucket.Name || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("task objects = %d %s", rec.Code, rec.Body.String())
	}
	rec = e.Do(t, http.MethodGet, runtime+"object-credentials", nil, map[string]string{"Authorization": "Bearer " + capability})
	var credential api.JobPrefixTaskCredentialResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &credential) != nil ||
		!strings.HasPrefix(credential.AccessKeyID, state.ObjectWorkloadCredentialAccessKeyPrefix) || credential.SecretAccessKey == "" ||
		credential.Token == "" || time.Until(credential.Expiration) > 10*time.Minute {
		t.Fatalf("task credential = %d %s", rec.Code, rec.Body.String())
	}
	// AWS SDKs fetch the credential again on nearly every call: the attempt
	// gets the same live credential back rather than a new one each time.
	rec = e.Do(t, http.MethodGet, runtime+"object-credentials", nil, map[string]string{"Authorization": capability})
	var again api.JobPrefixTaskCredentialResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &again) != nil || again.AccessKeyID != credential.AccessKeyID {
		t.Fatalf("second credential fetch = %d %s, want %s again", rec.Code, rec.Body.String(), credential.AccessKeyID)
	}
	resolved, resolvedBucket, err := store.ResolveObjectS3Credential(ctx, credential.AccessKeyID)
	if err != nil {
		t.Fatal(err)
	}
	if resolvedBucket.ID != bucket.ID || resolved.Permission != state.ObjectBucketPermissionReadWrite || resolved.KeyPrefix != "images/" ||
		resolved.WriteKeyPrefix != "thumbs/" || resolved.ManagedAppID != bucket.AppID {
		t.Fatalf("resolved task credential = %+v", resolved)
	}

	// The attempt ends: its credential and its capability stop working.
	if err := store.JobTaskCompleteClaimedWithLogs(ctx, run.ID, 0, instanceID, lease, "succeeded", 0, "", "", "", false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ResolveObjectS3Credential(ctx, credential.AccessKeyID); err == nil {
		t.Fatal("credential outlived its attempt")
	}
	if rec := e.Do(t, http.MethodGet, runtime+"object-credentials", nil, map[string]string{"Authorization": capability}); rec.Code != http.StatusForbidden {
		t.Fatalf("credential after the attempt = %d: %s", rec.Code, rec.Body.String())
	}
	// ADR-20261215090000: the beta gate's metrics count the listing and every
	// task request, a refusal apart from what was served.
	for _, tc := range []struct {
		name   string
		labels map[string]string
		want   float64
	}{
		{"apid_job_prefix_listings_total", map[string]string{"result": "listed"}, 1},
		{"apid_job_prefix_listings_total", map[string]string{"result": "failed"}, 0},
		{"apid_job_prefix_task_requests_total", map[string]string{"route": "objects", "result": "served"}, 1},
		{"apid_job_prefix_task_requests_total", map[string]string{"route": "credentials", "result": "served"}, 2},
		{"apid_job_prefix_task_requests_total", map[string]string{"route": "credentials", "result": "refused"}, 1},
		{"apid_job_prefix_task_requests_total", map[string]string{"route": "credentials", "result": "unavailable"}, 0},
	} {
		if got := metricValue(t, metrics, tc.name, tc.labels); got != tc.want {
			t.Errorf("%s%v = %v, want %v", tc.name, tc.labels, got, tc.want)
		}
	}
	if n := histogramCount(t, metrics, "apid_job_prefix_listing_duration_seconds"); n != 1 {
		t.Errorf("listing durations observed = %d, want 1", n)
	}

	// Replaying the run's failed inputs (ADR-20261211103408 amendment 2)
	// reruns only the unfinished task, over the same objects, with the
	// source's listing and listing time.
	if _, err := store.JobRunCancel(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	replay := decodeRun(t, e.Do(t, http.MethodPost, path+"/"+run.ID+"/replay-failed", nil, nil), http.StatusCreated)
	replay = decodeRun(t, e.Do(t, http.MethodGet, path+"/"+replay.ID, nil, nil), http.StatusOK)
	rl := replay.InputListing
	if replay.Tasks != 1 || rl == nil || rl.Status != "listed" || rl.Selected != 1 || rl.Tasks != 1 || rl.ListedAt == nil || !rl.ListedAt.Equal(*l.ListedAt) {
		t.Fatalf("replay run = %+v listing %+v (source listed at %v)", replay, rl, l.ListedAt)
	}
	replayInstance, replayLease := uuid.NewString(), uuid.NewString()
	if err := store.JobTaskMarkClaimed(ctx, replay.ID, 0, replayInstance, replayLease, time.Now().Add(10*time.Minute), "test-node"); err != nil {
		t.Fatal(err)
	}
	rec = e.Do(t, http.MethodGet, fmt.Sprintf("/v1/runtime/job-runs/%s/tasks/0/objects", replay.ID), nil,
		map[string]string{"Authorization": state.JobPrefixTaskCapability(replay.ID, 0, replayInstance, replayLease)})
	var replayObjects api.JobPrefixTaskObjectsResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &replayObjects) != nil || len(replayObjects.Objects) != 1 ||
		replayObjects.Objects[0].Key != "images/sub/c.jpg" || replayObjects.OutputPrefix != "thumbs/" {
		t.Fatalf("replay task objects = %d %s", rec.Code, rec.Body.String())
	}

	// A run cancelled while it lists never gets tasks, and has no inputs
	// to replay.
	cancelled := decodeRun(t, e.Do(t, http.MethodPost, path, request, nil), http.StatusCreated)
	if rec := e.Do(t, http.MethodPost, path+"/"+cancelled.ID+"/cancel", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("cancel listing = %d: %s", rec.Code, rec.Body.String())
	}
	if (*e.S()).ListOneJobPrefix(ctx) {
		t.Fatal("lister claimed a cancelled listing")
	}
	if got := decodeRun(t, e.Do(t, http.MethodGet, path+"/"+cancelled.ID, nil, nil), http.StatusOK); got.AggregateStatus != "cancelled" || got.Tasks != 0 {
		t.Fatalf("cancelled listing = %+v", got)
	}
	if rec := e.Do(t, http.MethodPost, path+"/"+cancelled.ID+"/replay-failed", nil, nil); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), api.CodeJobPrefixReplayUnsupported) {
		t.Fatalf("replay of a run whose listing never finished = %d: %s", rec.Code, rec.Body.String())
	}

	// Run lists merge listings in by creation time and keep the page size.
	listRuns := func(query string) api.ListJobRunsResponse {
		t.Helper()
		rec := e.Do(t, http.MethodGet, path+query, nil, nil)
		var page api.ListJobRunsResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil {
			t.Fatalf("list runs %s = %d: %s", query, rec.Code, rec.Body.String())
		}
		return page
	}
	if page := listRuns("?limit=10"); len(page.Runs) != 3 || page.Runs[0].ID != cancelled.ID || page.Runs[1].ID != replay.ID || page.Runs[2].ID != run.ID {
		t.Fatalf("run list = %+v", page.Runs)
	}
	if page := listRuns("?limit=1"); len(page.Runs) != 1 || page.Runs[0].ID != replay.ID {
		t.Fatalf("a one-run page = %+v", page.Runs)
	}

	// A replay doesn't list, so the plan's object cap is checked against the
	// source's selection: a run that selected more than the account's plan
	// now allows is not replayed.
	source, err := store.JobPrefixListing(ctx, bucket.AccountID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	big := state.JobPrefixListing{RunID: uuid.NewString(), JobID: seeded.ID, AccountID: bucket.AccountID, TriggerKind: "manual",
		Spec: source.Spec, RunRequest: []byte(`{}`)}
	if err := store.CreateJobPrefixListing(ctx, big); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := store.ClaimJobPrefixListing(ctx, time.Minute)
	if err != nil || !ok || claimed.RunID != big.RunID {
		t.Fatalf("claim = %+v %v %v", claimed, ok, err)
	}
	if err := store.RecordJobPrefixListingResult(ctx, big.RunID, claimed.LeaseToken, state.JobPrefixListingResult{
		Listed: 5000, Selected: 5000, Tasks: 1, BucketName: bucket.Name, ListedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.JobRunCreate(ctx, seeded.ID, bucket.AccountID, "manual", nil, nil, nil, nil, 1, state.JobRunOptions{ID: big.RunID}); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishJobPrefixListing(ctx, big.RunID, claimed.LeaseToken, state.JobPrefixListingListed); err != nil {
		t.Fatal(err)
	}
	if _, err := store.JobRunCancel(ctx, big.RunID); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateAccountPlan(ctx, bucket.AccountID, api.PlanHobby); err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, http.MethodPost, path+"/"+big.RunID+"/replay-failed", nil, nil); rec.Code != http.StatusForbidden ||
		!strings.Contains(rec.Body.String(), api.CodeJobPrefixTooLarge) {
		t.Fatalf("replay over the plan's object cap = %d: %s", rec.Code, rec.Body.String())
	}
}

// A job stores its prefix; a run without a task selection lists it, and an
// incremental job's next run lists only what changed since the last one.
func TestJobStoredPrefixRunsIncrementally(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	objects := map[string][]byte{"in/one.csv": []byte("1")}
	provider := newStorageTestObjectProvider(objects, nil)
	(*e.S()).WithObjectStorage(apidserver.ObjectRegistry(t, provider, newStorageTestObjectProvider(nil, nil), "external"))
	apidserver.SetS3Flag(t, e, true)
	store, ctx := *e.Store(), t.Context()
	bucket := apidserver.ReserveRecoveryBucket(t, e)
	if _, err := store.ClaimObjectBucket(ctx, bucket.AccountID, bucket.AppID, bucket.ID, "prefix-seed", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishObjectBucket(ctx, bucket.ID, "prefix-seed", "ready"); err != nil {
		t.Fatal(err)
	}
	apidserver.QualifyObjectAccounting(t, e, bucket.ID)
	name := apidserver.SeedJob(t, e, "ingest-csv", "registry.example/worker:v1")
	uri := fmt.Sprintf("obj://%s/%s/in/", bucket.AppID, bucket.ID)
	rec := e.Do(t, http.MethodPatch, "/v1/jobs/"+name, api.UpdateJobRequest{InputPrefix: &api.JobPrefixInput{URI: uri, Incremental: true}}, nil)
	var job api.JobResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &job) != nil || job.InputPrefix == nil || !job.InputPrefix.Incremental || job.InputPrefix.URI != uri {
		t.Fatalf("store prefix = %d %s", rec.Code, rec.Body.String())
	}
	// A job that stores a prefix cannot have its schedule bound to an
	// exclusive operation policy: the policy submits one-task runs.
	if rec := e.Do(t, http.MethodPut, "/v1/account/operation-trigger-bindings/job_schedule/"+job.ID,
		map[string]string{"policy": "exports"}, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodeJobPrefixInvalid) {
		t.Fatalf("bind a prefix job = %d: %s", rec.Code, rec.Body.String())
	}
	path := "/v1/jobs/" + name + "/runs"
	listRun := func() api.JobRunResponse {
		t.Helper()
		run := decodeRun(t, e.Do(t, http.MethodPost, path, api.CreateJobRunRequest{}, nil), http.StatusCreated)
		if !(*e.S()).ListOneJobPrefix(ctx) {
			t.Fatal("lister found no due listing")
		}
		return decodeRun(t, e.Do(t, http.MethodGet, path+"/"+run.ID, nil, nil), http.StatusOK)
	}
	first := listRun()
	if first.Tasks != 1 || first.InputListing == nil || !first.InputListing.Incremental {
		t.Fatalf("first incremental run = %+v", first)
	}
	if _, err := store.JobRunCancel(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	// A run that did not succeed leaves the checkpoint where it was.
	if again := listRun(); again.Tasks != 1 {
		t.Fatalf("run after a cancelled run = %+v", again)
	}
	if rec := e.Do(t, http.MethodPatch, "/v1/jobs/"+name, api.UpdateJobRequest{ClearInputPrefix: true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("clear prefix = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := e.Do(t, http.MethodPost, path, api.CreateJobRunRequest{}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("run without tasks after clearing the prefix = %d: %s", rec.Code, rec.Body.String())
	}
}

func decodeRun(t *testing.T, rec interface {
	Result() *http.Response
}, want int) api.JobRunResponse {
	t.Helper()
	res := rec.Result()
	defer res.Body.Close()
	var run api.JobRunResponse
	if res.StatusCode != want || json.NewDecoder(res.Body).Decode(&run) != nil {
		t.Fatalf("run response = %d, want %d", res.StatusCode, want)
	}
	return run
}

// metricValue reads the counter name{labels} from reg.
func metricValue(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
	metrics:
		for _, m := range f.GetMetric() {
			if len(m.GetLabel()) != len(labels) {
				continue
			}
			for _, l := range m.GetLabel() {
				if l.GetValue() != labels[l.GetName()] {
					continue metrics
				}
			}
			return m.GetCounter().GetValue()
		}
	}
	t.Fatalf("no series %s%v", name, labels)
	return 0
}

func histogramCount(t *testing.T, reg *prometheus.Registry, name string) uint64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() == name && len(f.GetMetric()) == 1 {
			return f.GetMetric()[0].GetHistogram().GetSampleCount()
		}
	}
	return 0
}
