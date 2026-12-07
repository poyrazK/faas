package apidserver_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDurableVerificationRunsApprovedRestoredObjectRead(t *testing.T) {
	e, app, _, candidate := apidserver.PromotionFixture(t)
	apidserver.ReadyObjectStorageVerificationBinding(t, e, app, "default", "read")
	spec := objectreadprobe.Spec{Prefix: "ASSETS", Endpoint: "https://s3.gregale.dev", Region: "us-east-1",
		Bucket: "assets", Key: "restored/private-report.json", SHA256: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	expires := time.Now().Add(2 * time.Minute).Truncate(time.Second)
	policy := api.SetBindingReleasePolicyRequest{Mode: "enforce", ExpectedRevision: new(int64),
		ObjectStorageRequirements: map[string]string{spec.Prefix: api.RestoredObjectPolicy(spec, expires)}}
	base := "/v1/apps/" + app.Slug + "/bindings"
	if response := e.Do(t, http.MethodPut, base+"/release-policy-with-object-storage", policy, nil); response.Code != http.StatusOK {
		t.Fatalf("policy: %d %s", response.Code, response.Body.String())
	}
	apidserver.CompletePromotionProbe(t, e, app, candidate, apidserver.PassedPostgresVerification)
	probe := api.RestoredObjectProbe{Endpoint: spec.Endpoint, Region: spec.Region, Bucket: spec.Bucket, Key: spec.Key, SHA256: spec.SHA256, ExpiresAt: expires}
	path := base + "/verification-runs"
	readReview := func(probes map[string]api.RestoredObjectProbe) api.BindingVerificationReview {
		t.Helper()
		result := e.Do(t, http.MethodPost, path+"/review", api.ReviewBindingVerificationRequest{DeploymentID: candidate.ID, ObjectStorageProbes: probes}, nil)
		var review api.BindingVerificationReview
		if result.Code != http.StatusOK || json.Unmarshal(result.Body.Bytes(), &review) != nil ||
			strings.Contains(result.Body.String(), spec.Key) {
			t.Fatalf("review: %d %s", result.Code, result.Body.String())
		}
		return review
	}
	if missing := readReview(nil); missing.Ready {
		t.Fatal("review planned a read without approved inputs")
	}
	wrong := probe
	wrong.Key = "restored/another.json"
	response := e.Do(t, http.MethodPost, path+"/review", api.ReviewBindingVerificationRequest{DeploymentID: candidate.ID,
		ObjectStorageProbes: map[string]api.RestoredObjectProbe{spec.Prefix: wrong}}, nil)
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "restored_object_probe_mismatch") {
		t.Fatalf("mismatched probe admitted: %d %s", response.Code, response.Body.String())
	}
	approved := map[string]api.RestoredObjectProbe{spec.Prefix: probe}
	review := readReview(approved)
	index := slices.IndexFunc(review.Plan, func(step api.BindingVerificationPlanStep) bool {
		return step.ProbeMode == api.ObjectStorageRestoredMode && step.Action == "probe"
	})
	if !review.Ready || review.ObjectStorageWriteRequired || index < 0 {
		t.Fatalf("read review: %+v", review)
	}
	create := api.CreateBindingVerificationRunRequest{ID: uuid.NewString(), DeploymentID: candidate.ID, ReviewDigest: review.ReviewDigest, TTLSeconds: 600}
	if response = e.Do(t, http.MethodPost, path, create, nil); response.Code != http.StatusConflict {
		t.Fatalf("create discarded the reviewed inputs: %d %s", response.Code, response.Body.String())
	}
	create.ObjectStorageProbes = approved
	response = e.Do(t, http.MethodPost, path, create, nil)
	var run api.BindingVerificationRun
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &run) != nil || !run.ExpiresAt.Equal(expires) ||
		strings.Contains(response.Body.String(), spec.Key) {
		t.Fatalf("run: %d %s", response.Code, response.Body.String())
	}
	tasks, err := (*e.Store()).ListAppTasks(t.Context(), app.AccountID, app.ID, 10, 0)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("review and receipt creation must not admit the read: %d %v", len(tasks), err)
	}
	runPath := path + "/" + run.ID
	if response = e.Do(t, http.MethodPost, runPath+"/resume", nil, nil); response.Code != http.StatusOK {
		t.Fatalf("resume by ID: %d %s", response.Code, response.Body.String())
	}
	peer := create
	peer.ID = uuid.NewString()
	if response = e.Do(t, http.MethodPost, path, peer, nil); response.Code != http.StatusCreated {
		t.Fatalf("create second reviewed run: %d %s", response.Code, response.Body.String())
	}
	stepPath := runPath + "/steps/" + strconv.Itoa(index) + "/admit"
	admit := func() api.BindingVerificationRunStep {
		t.Helper()
		var step api.BindingVerificationRunStep
		result := e.Do(t, http.MethodPost, stepPath, nil, nil)
		if result.Code != http.StatusOK || json.Unmarshal(result.Body.Bytes(), &step) != nil || !step.Owned || step.ResourceKind != "task" || step.ResourceID == "" {
			t.Fatalf("admit: %d %s", result.Code, result.Body.String())
		}
		return step
	}
	first := admit()
	if response = e.Do(t, http.MethodPost, path+"/"+peer.ID+"/steps/"+strconv.Itoa(index)+"/admit", nil, nil); response.Code != http.StatusConflict {
		t.Fatalf("second run admitted another matching read: %d %s", response.Code, response.Body.String())
	}
	waiting := readReview(approved)
	if !waiting.Ready || waiting.Plan[index].Action != "wait" {
		t.Fatalf("review did not wait for the matching read: %+v", waiting)
	}
	waiter := create
	waiter.ID, waiter.ReviewDigest = uuid.NewString(), waiting.ReviewDigest
	response = e.Do(t, http.MethodPost, path, waiter, nil)
	var waitingRun api.BindingVerificationRun
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &waitingRun) != nil ||
		len(waitingRun.Steps) <= index || waitingRun.Steps[index].ResourceID != first.ResourceID || waitingRun.Steps[index].Owned {
		t.Fatalf("wait run did not attach to existing task: %d %s", response.Code, response.Body.String())
	}
	if repeat := admit(); repeat.ResourceID != first.ResourceID {
		t.Fatalf("retry created another task: %s, %s", first.ResourceID, repeat.ResourceID)
	}
	task, err := (*e.Store()).AppTaskByID(t.Context(), app.AccountID, app.ID, first.ResourceID)
	if err != nil || !slices.Equal(task.Command, spec.Args()) || task.DeploymentID != candidate.ID ||
		task.StartDeadlineAt == nil || !task.StartDeadlineAt.Equal(expires) {
		t.Fatalf("frozen read changed: %+v %v", task, err)
	}
	if response = e.Do(t, http.MethodPost, runPath+"/complete", nil, nil); response.Code != http.StatusConflict {
		t.Fatalf("queued read qualified: %d %s", response.Code, response.Body.String())
	}
	body, _ := json.Marshal(api.ObjectStorageReadProbeReport{Prefix: spec.Prefix, Code: "verified", Passed: true, SHA256: spec.SHA256})
	completeStorageReleaseProbe(t, e, first.ResourceID, string(body))
	response = e.Do(t, http.MethodPost, runPath+"/complete", nil, nil)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &run) != nil || run.Status != "passed" {
		t.Fatalf("completed read could not qualify: %d %s", response.Code, response.Body.String())
	}
	response = e.Do(t, http.MethodPost, path+"/"+waiter.ID+"/complete", nil, nil)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &waitingRun) != nil || waitingRun.Status != "passed" {
		t.Fatalf("shared read could not qualify the waiting run: %d %s", response.Code, response.Body.String())
	}
	reused := readReview(nil)
	if !reused.Ready || reused.Plan[index].Action != "reuse" {
		t.Fatalf("fresh exact read was not reused: %+v", reused)
	}
	revision := run.Policy.Revision
	policy.ExpectedRevision, policy.MaxVerificationAge = &revision, "5m"
	if response = e.Do(t, http.MethodPut, base+"/release-policy-with-object-storage", policy, nil); response.Code != http.StatusOK {
		t.Fatalf("policy update: %d %s", response.Code, response.Body.String())
	}
	response = e.Do(t, http.MethodGet, runPath, nil, nil)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &run) != nil || run.Status != "blocked" {
		t.Fatalf("changed policy still qualified the run: %d %s", response.Code, response.Body.String())
	}
}

func TestDurableVerificationReplacesExpiredQueuedRestoredProbe(t *testing.T) {
	e, app, _, candidate := apidserver.PromotionFixture(t)
	apidserver.ReadyObjectStorageVerificationBinding(t, e, app, "default", "read")
	spec := objectreadprobe.Spec{Prefix: "ASSETS", Endpoint: "https://s3.gregale.dev", Region: "us-east-1",
		Bucket: "assets", Key: "restored/report.json", SHA256: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	expires := time.Now().Add(time.Minute).Truncate(time.Second)
	base := "/v1/apps/" + app.Slug + "/bindings"
	policy := api.SetBindingReleasePolicyRequest{Mode: "enforce", ExpectedRevision: new(int64),
		ObjectStorageRequirements: map[string]string{spec.Prefix: api.RestoredObjectPolicy(spec, expires)}}
	if response := e.Do(t, http.MethodPut, base+"/release-policy-with-object-storage", policy, nil); response.Code != http.StatusOK {
		t.Fatalf("policy: %d %s", response.Code, response.Body.String())
	}
	apidserver.CompletePromotionProbe(t, e, app, candidate, apidserver.PassedPostgresVerification)
	probes := map[string]api.RestoredObjectProbe{spec.Prefix: {
		Endpoint: spec.Endpoint, Region: spec.Region, Bucket: spec.Bucket, Key: spec.Key, SHA256: spec.SHA256, ExpiresAt: expires,
	}}
	path := base + "/verification-runs"
	admit := func(ttl int) (api.BindingVerificationRun, api.BindingVerificationRunStep) {
		t.Helper()
		response := e.Do(t, http.MethodPost, path+"/review", api.ReviewBindingVerificationRequest{DeploymentID: candidate.ID, ObjectStorageProbes: probes}, nil)
		var review api.BindingVerificationReview
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &review) != nil || !review.Ready {
			t.Fatalf("review: %d %s", response.Code, response.Body.String())
		}
		index := slices.IndexFunc(review.Plan, func(step api.BindingVerificationPlanStep) bool {
			return step.ProbeMode == api.ObjectStorageRestoredMode && step.Action == "probe"
		})
		if index < 0 {
			t.Fatalf("expected a fresh restored-object probe: %+v", review.Plan)
		}
		request := api.CreateBindingVerificationRunRequest{ID: uuid.NewString(), DeploymentID: candidate.ID,
			ReviewDigest: review.ReviewDigest, TTLSeconds: ttl, ObjectStorageProbes: probes}
		response = e.Do(t, http.MethodPost, path, request, nil)
		var run api.BindingVerificationRun
		if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &run) != nil {
			t.Fatalf("create: %d %s", response.Code, response.Body.String())
		}
		response = e.Do(t, http.MethodPost, path+"/"+run.ID+"/steps/"+strconv.Itoa(index)+"/admit", nil, nil)
		var step api.BindingVerificationRunStep
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &step) != nil || !step.Owned || step.ResourceID == "" {
			t.Fatalf("admit: %d %s", response.Code, response.Body.String())
		}
		return run, step
	}
	first, expired := admit(2)
	select {
	case <-time.After(time.Until(first.ExpiresAt.Add(time.Millisecond))):
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	// Leave the original task queued. The planner and admission guard must
	// exclude it before any scheduler has marked it cancelled.
	_, replacement := admit(30)
	if replacement.ResourceID == expired.ResourceID {
		t.Fatal("the new run attached to the expired probe")
	}
}

// Promotion uses the real clock; the inventory fixture's future timestamps
// must not qualify fresh evidence at the traffic boundary.
func completeStorageReleaseProbe(t *testing.T, e apidserver.TestEnv, taskID, output string) {
	t.Helper()
	task, err := (*e.Store()).ClaimNextAppTask(t.Context(), "storage-release-test", time.Now().UTC(), time.Minute)
	if err != nil || task.ID != taskID {
		t.Fatalf("claim: %+v %v", task, err)
	}
	task, err = (*e.Store()).MarkAppTaskRunning(t.Context(), task.ID, *task.LeaseToken, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	exit := 0
	_, err = (*e.Store()).CompleteAppTask(t.Context(), state.CompleteAppTaskParams{ID: task.ID, LeaseToken: *task.LeaseToken, Status: state.AppTaskSucceeded, StdoutTail: output, ExitCode: &exit, FinishedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRestoredObjectReleaseGateRequiresExactCandidateRead(t *testing.T) {
	e, app, serving, candidate := apidserver.PromotionFixture(t)
	apidserver.ReadyObjectStorageVerificationBinding(t, e, app, "default", "read_write")
	spec := objectreadprobe.Spec{Prefix: "ASSETS", Endpoint: "https://s3.gregale.dev", Region: "us-east-1",
		Bucket: "assets", Key: "restored/report.json", SHA256: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	zero := int64(0)
	policy := api.SetBindingReleasePolicyRequest{Mode: "enforce", ExpectedRevision: &zero,
		ObjectStorageRequirements: map[string]string{"ASSETS": api.RestoredObjectPolicy(spec, time.Now().Add(time.Hour))}}
	if response := e.Do(t, http.MethodPut, "/v1/apps/"+app.Slug+"/bindings/release-policy-with-object-storage", policy, nil); response.Code != http.StatusOK {
		t.Fatalf("set policy: %d %s", response.Code, response.Body.String())
	}
	apidserver.CompletePromotionProbe(t, e, app, candidate, apidserver.PassedPostgresVerification)
	list := apidserver.CreateAppTaskForTest(t, e, app.Slug, api.CreateAppTaskRequest{
		VerificationDeploymentID: candidate.ID, Command: []string{api.AppTaskObjectStorageBindingProbeCommand, "ASSETS"},
	})
	completeStorageReleaseProbe(t, e, list.ID, apidserver.PassedObjectStorageVerification)
	promote := "/v1/deployments/" + candidate.ID + "/promote"
	assertBlocked := func(code string) {
		t.Helper()
		response := e.Do(t, http.MethodPost, promote, api.BindingPromotionRequest{}, nil)
		var problem api.Problem
		if response.Code != http.StatusConflict || json.Unmarshal(response.Body.Bytes(), &problem) != nil ||
			problem.BindingsCheck == nil || !slices.ContainsFunc(problem.BindingsCheck.Blockers, func(f api.BindingCheckFinding) bool { return f.Code == code }) {
			t.Fatalf("expected %s blocker: %d %s", code, response.Code, response.Body.String())
		}
		apidserver.AssertPromotionWeights(t, e, serving, candidate, 0)
	}
	assertBlocked("restored_object_evidence_missing")
	if response := e.Do(t, http.MethodPatch, "/v1/deployments/"+candidate.ID+"/traffic", api.UpdateDeploymentTrafficRequest{TrafficPercent: 25}, nil); response.Code != http.StatusConflict {
		t.Fatalf("ordinary traffic bypass: %d %s", response.Code, response.Body.String())
	}
	recordRead := func(deployment string, args []string, checksum string) {
		t.Helper()
		task := apidserver.CreateAppTaskForTest(t, e, app.Slug, api.CreateAppTaskRequest{SmokeDeploymentID: deployment, Command: args})
		body, err := json.Marshal(api.ObjectStorageReadProbeReport{Prefix: "ASSETS", Code: "verified", Passed: true, SHA256: checksum})
		if err != nil {
			t.Fatal(err)
		}
		completeStorageReleaseProbe(t, e, task.ID, string(body))
	}
	recordRead(serving.ID, spec.Args(), spec.SHA256)
	assertBlocked("restored_object_evidence_missing")
	wrong := spec
	wrong.Key = "restored/different.json"
	recordRead(candidate.ID, wrong.Args(), spec.SHA256)
	assertBlocked("restored_object_evidence_missing")
	recordRead(candidate.ID, spec.Args(), "bad checksum")
	assertBlocked("verification_failed")
	recordRead(candidate.ID, spec.Args(), spec.SHA256)
	// A later listing must not displace the independently recorded exact read.
	list = apidserver.CreateAppTaskForTest(t, e, app.Slug, api.CreateAppTaskRequest{
		VerificationDeploymentID: candidate.ID, Command: []string{api.AppTaskObjectStorageBindingProbeCommand, "ASSETS"},
	})
	completeStorageReleaseProbe(t, e, list.ID, apidserver.PassedObjectStorageVerification)
	response := e.Do(t, http.MethodPost, promote, api.BindingPromotionRequest{ExpectedServingDeploymentID: &serving.ID}, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("matching read rejected: %d %s", response.Code, response.Body.String())
	}
	apidserver.AssertPromotionWeights(t, e, serving, candidate, 100)
}

func TestObjectStorageReleaseGateRequiresTransferBeforeTraffic(t *testing.T) {
	for _, mode := range []string{"write", "read_write"} {
		t.Run(mode, func(t *testing.T) {
			e, app, serving, candidate := apidserver.PromotionFixture(t)
			apidserver.ReadyObjectStorageVerificationBinding(t, e, app, "default", mode)
			zero := int64(0)
			policyPath := "/v1/apps/" + app.Slug + "/bindings/release-policy-with-object-storage"
			response := e.Do(t, http.MethodPut, policyPath, api.SetBindingReleasePolicyRequest{Mode: "enforce", ExpectedRevision: &zero, ObjectStorageRequirements: map[string]string{"ASSETS": mode}}, nil)
			if response.Code != 200 {
				t.Fatalf("set policy: %d %s", response.Code, response.Body.String())
			}
			apidserver.CompletePromotionProbe(t, e, app, candidate, apidserver.PassedPostgresVerification)
			// A valid listing alone never qualifies the upload contract.
			if mode == "read_write" {
				task := apidserver.CreateAppTaskForTest(t, e, app.Slug, api.CreateAppTaskRequest{Command: []string{api.AppTaskObjectStorageBindingProbeCommand, "ASSETS"}, VerificationDeploymentID: candidate.ID, MaxOutputBytes: 4096})
				completeStorageReleaseProbe(t, e, task.ID, apidserver.PassedObjectStorageVerification)
			}
			promotePath := "/v1/deployments/" + candidate.ID + "/promote"
			response = e.Do(t, http.MethodPost, promotePath, api.BindingPromotionRequest{AllowUnsupported: true, MaxVerificationAge: "24h"}, nil)
			var problem api.Problem
			if response.Code != 409 || json.Unmarshal(response.Body.Bytes(), &problem) != nil || problem.BindingsCheck == nil {
				t.Fatalf("missing operations admitted: %d %s", response.Code, response.Body.String())
			}
			codes := []string{}
			for _, blocker := range problem.BindingsCheck.Blockers {
				codes = append(codes, blocker.Code)
			}
			if !slices.Contains(codes, "object_storage_operations_missing") {
				t.Fatalf("operation blocker missing: %s", response.Body.String())
			}
			apidserver.AssertPromotionWeights(t, e, serving, candidate, 0)
			// Ordinary traffic PATCH uses the same stored operation requirements.
			response = e.Do(t, http.MethodPatch, "/v1/deployments/"+candidate.ID+"/traffic", api.UpdateDeploymentTrafficRequest{TrafficPercent: 25}, nil)
			if response.Code != 409 {
				t.Fatalf("ordinary traffic bypass: %d %s", response.Code, response.Body.String())
			}
			pass := api.ObjectStorageBindingProbeCheck{Status: "passed"}
			report := api.ObjectStorageBindingProbeReport{Prefix: "ASSETS", Mode: mode, Environment: pass, Configuration: pass, Connection: pass, Authorization: pass, BucketAccess: pass, Upload: &pass, Cleanup: &pass, Download: &api.ObjectStorageBindingProbeCheck{Status: "not_checked"}}
			if mode == "read_write" {
				report.Download = &pass
			}
			for _, cleanupFails := range []bool{true, false} {
				report.Cleanup = &pass
				if cleanupFails {
					report.Cleanup = &api.ObjectStorageBindingProbeCheck{Status: "failed"}
				}
				task := apidserver.CreateAppTaskForTest(t, e, app.Slug, api.CreateAppTaskRequest{Command: []string{api.AppTaskObjectStorageWriteProbeCommand, "ASSETS", mode}, VerificationDeploymentID: candidate.ID, MaxOutputBytes: 4096})
				body, _ := json.Marshal(report)
				completeStorageReleaseProbe(t, e, task.ID, string(body))
				response = e.Do(t, http.MethodPost, promotePath, api.BindingPromotionRequest{ExpectedServingDeploymentID: &serving.ID}, nil)
				if cleanupFails {
					if response.Code != 409 {
						t.Fatalf("failed cleanup passed: %d %s", response.Code, response.Body.String())
					}
					apidserver.AssertPromotionWeights(t, e, serving, candidate, 0)
				} else {
					var receipt api.BindingPromotionResponse
					if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &receipt) != nil || receipt.BindingsCheck == nil || !receipt.BindingsCheck.Passed || receipt.BindingsCheck.ObjectStorageRequirements["ASSETS"] != mode {
						t.Fatalf("matching transfer rejected: %d %s", response.Code, response.Body.String())
					}
					apidserver.AssertPromotionWeights(t, e, serving, candidate, 100)
				}
			}
		})
	}
}

func TestObjectStorageReleasePolicyUpdatesRequireExplicitRoute(t *testing.T) {
	e, app, _, candidate := apidserver.PromotionFixture(t)
	legacy := "/v1/apps/" + app.Slug + "/bindings/release-policy"
	path := legacy + "-with-object-storage"
	zero := int64(0)
	req := api.SetBindingReleasePolicyRequest{Mode: "enforce", ExpectedRevision: &zero, ObjectStorageRequirements: map[string]string{"ASSETS": "write"}}
	if response := e.Do(t, http.MethodPut, legacy, req, nil); response.Code != 400 {
		t.Fatalf("legacy route accepted requirements: %d %s", response.Code, response.Body.String())
	}
	if response := e.Do(t, http.MethodPut, path, req, nil); response.Code != 200 {
		t.Fatalf("new route: %d %s", response.Code, response.Body.String())
	}
	one := int64(1)
	req.ExpectedRevision = &one
	req.ObjectStorageRequirements = nil
	for _, route := range []string{legacy, path} {
		if response := e.Do(t, http.MethodPut, route, req, nil); response.Code != 400 {
			t.Fatalf("implicit clearing accepted: %d %s", response.Code, response.Body.String())
		}
	}
	clear := map[string]any{"mode": "enforce", "expected_revision": 1, "object_storage_requirements": map[string]string{}}
	if response := e.Do(t, http.MethodPut, path, clear, nil); response.Code != 200 {
		t.Fatalf("explicit clear rejected: %d %s", response.Code, response.Body.String())
	}
	p, err := (*e.Store()).GetBindingReleasePolicy(context.Background(), (*e.Acct()).ID, app.ID, "default")
	if err != nil || p.Revision != 2 || len(p.ObjectStorageRequirements) != 0 {
		t.Fatalf("clear not saved: %+v %v", p, err)
	}
	// A missing required prefix remains blocking even when there are no storage bindings.
	revision := p.Revision
	_, err = (*e.Store()).SetBindingReleasePolicy(t.Context(), (*e.Acct()).ID, app.ID, "default", api.SetBindingReleasePolicyRequest{Mode: "enforce", ExpectedRevision: &revision, ObjectStorageRequirements: map[string]string{"MISSING": "read"}})
	if err != nil {
		t.Fatal(err)
	}
	apidserver.CompletePromotionProbe(t, e, app, candidate, apidserver.PassedPostgresVerification)
	response := e.Do(t, http.MethodPost, "/v1/deployments/"+candidate.ID+"/promote", api.BindingPromotionRequest{}, nil)
	var problem api.Problem
	if response.Code != 409 || json.Unmarshal(response.Body.Bytes(), &problem) != nil || problem.BindingsCheck == nil {
		t.Fatalf("missing prefix admitted: %d %s", response.Code, response.Body.String())
	}
	found := false
	for _, finding := range problem.BindingsCheck.Blockers {
		found = found || finding.Code == "object_storage_binding_missing"
	}
	if !found {
		t.Fatalf("missing prefix blocker absent: %s", response.Body.String())
	}
}
