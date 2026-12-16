package apidserver

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/state"
)

// Runtime routes of a prefix run's task (ADR-20261211103408 §5). A task
// authenticates with the capability schedd put in its environment, which
// is bound to the task's current attempt: it stops working when the lease
// ends, the attempt is reclaimed, or the run ends.

// jobPrefixTaskScope is an authenticated task of a listed prefix run.
type jobPrefixTaskScope struct {
	runtime state.JobTaskRuntime
	listing state.JobPrefixListing
	account state.Account
	bucket  state.ObjectBucket
}

func jobPrefixRuntimeRefused(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeJobPrefixRuntimeRefused, "Task not live",
		"the capability does not name a live attempt of this task"))
}

// presentedTaskCapabilities reads the Authorization headers: the raw token
// (as AWS container credential clients send it) or a Bearer token. A client
// that also sends an account token sends two headers; each is tried.
func presentedTaskCapabilities(r *http.Request) []string {
	var out []string
	for _, h := range r.Header.Values("Authorization") {
		h = strings.TrimSpace(h)
		if after, ok := strings.CutPrefix(h, "Bearer "); ok {
			h = strings.TrimSpace(after)
		}
		if h != "" && len(out) < 2 {
			out = append(out, h)
		}
	}
	return out
}

func taskCapabilityMatches(rt state.JobTaskRuntime, presented []string) bool {
	for _, p := range presented {
		if state.JobPrefixTaskCapabilityMatches(rt, p) {
			return true
		}
	}
	return false
}

// jobPrefixTask authenticates a runtime request. On failure it writes the
// problem and returns the apid_job_prefix_task_requests_total result; ""
// means the request may go on. Every refusal looks the same to the caller.
func (s *server) jobPrefixTask(w http.ResponseWriter, r *http.Request) (jobPrefixTaskScope, string) {
	w.Header().Set("Cache-Control", "no-store")
	var scope jobPrefixTaskScope
	st, ok := s.jobPrefixStore()
	index, err := strconv.Atoi(r.PathValue("index"))
	presented := presentedTaskCapabilities(r)
	if !ok || err != nil || index < 0 || len(presented) == 0 {
		jobPrefixRuntimeRefused(w)
		return scope, "refused"
	}
	ctx := r.Context()
	scope.runtime, err = st.JobTaskRuntime(ctx, r.PathValue("run"), index)
	if err != nil || !scope.runtime.Live(time.Now()) || !taskCapabilityMatches(scope.runtime, presented) {
		jobPrefixRuntimeRefused(w)
		if err == nil || errors.Is(err, state.ErrInvalidArgument) {
			return scope, "refused"
		}
		result := jobPrefixFailureResult(r, err, "refused")
		if result == "unavailable" {
			s.log.Error("job task runtime lookup failed", "run", r.PathValue("run"), "err", err)
		}
		return scope, result
	}
	scope.listing, err = st.JobPrefixListingForDispatch(ctx, scope.runtime.RunID)
	if err != nil || scope.listing.Status != state.JobPrefixListingListed {
		jobPrefixRuntimeRefused(w)
		if err == nil {
			return scope, "refused"
		}
		return scope, jobPrefixFailureResult(r, err, "refused")
	}
	scope.account, err = s.store.AccountByID(ctx, scope.runtime.AccountID)
	if errors.Is(err, state.ErrNotFound) {
		// The account was closed while its run's tasks still ran.
		jobPrefixRuntimeRefused(w)
		return scope, "refused"
	} else if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load the task's account"))
		return scope, jobPrefixFailureResult(r, err, "refused")
	}
	if s.capGate != nil && !s.capGate.Enabled(api.JobPrefixCapability, jobPrefixSubject(scope.account)) {
		api.WriteProblem(w, jobPrefixProblem(http.StatusForbidden, api.CodeJobPrefixUnavailable, "Prefix runs unavailable",
			"jobs over a bucket prefix are not enabled for this account"))
		return scope, "not_enabled"
	}
	buckets, ok := s.store.(state.ObjectBucketStore)
	if !ok {
		jobPrefixRuntimeRefused(w)
		return scope, "unavailable"
	}
	scope.bucket, err = buckets.GetObjectBucket(ctx, scope.account.ID, scope.listing.Spec.AppID, scope.listing.Spec.BucketID)
	if err != nil || scope.bucket.State != "ready" {
		object.BucketProblem(w, firstErr(err, state.ErrConflict))
		if err == nil {
			return scope, "bucket_unavailable"
		}
		return scope, jobPrefixFailureResult(r, err, "bucket_unavailable")
	}
	return scope, ""
}

func firstErr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

func (s *server) issueJobPrefixCredential(r *http.Request, scope jobPrefixTaskScope) (object.JobTaskCredential, error) {
	return s.object.IssueJobTaskCredential(r.Context(), object.JobTaskCredentialRequest{
		Account: scope.account, Bucket: scope.bucket, RunID: scope.runtime.RunID, TaskIndex: scope.runtime.TaskIndex,
		InstanceID: scope.runtime.InstanceID, ReadPrefix: scope.listing.Spec.Prefix, WritePrefix: scope.listing.Spec.OutputPrefix,
		LeaseExpiresAt: *scope.runtime.LeaseExpiresAt,
	}, time.Now())
}

// getJobPrefixTaskCredential handles GET /v1/runtime/job-runs/{run}/tasks/
// {index}/object-credentials: the AWS container credentials document.
func (s *server) getJobPrefixTaskCredential(w http.ResponseWriter, r *http.Request) {
	scope, refused := s.jobPrefixTask(w, r)
	if refused != "" {
		s.jobPrefixMetrics.task("credentials", refused)
		return
	}
	c, err := s.issueJobPrefixCredential(r, scope)
	if err != nil {
		s.log.Error("issue job task credential failed", "run", scope.runtime.RunID, "task", scope.runtime.TaskIndex, "err", err)
		s.jobPrefixMetrics.task("credentials", jobPrefixIssueResult(r, err, jobPrefixCredentialProblem(w, err)))
		return
	}
	s.jobPrefixMetrics.task("credentials", "served")
	writeJSON(w, http.StatusOK, api.JobPrefixTaskCredentialResponse{AccessKeyID: c.AccessKeyID,
		SecretAccessKey: c.SecretAccessKey, Token: c.Token, Expiration: c.ExpiresAt.UTC()})
}

// getJobPrefixTaskObjects handles GET /v1/runtime/job-runs/{run}/tasks/
// {index}/objects: the task's objects, presigned when the run asked.
func (s *server) getJobPrefixTaskObjects(w http.ResponseWriter, r *http.Request) {
	scope, refused := s.jobPrefixTask(w, r)
	if refused != "" {
		s.jobPrefixMetrics.task("objects", refused)
		return
	}
	st, _ := s.jobPrefixStore()
	objects, err := st.JobRunObjectsForTask(r.Context(), scope.runtime.RunID, scope.runtime.TaskIndex)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the task's objects"))
		s.jobPrefixMetrics.task("objects", jobPrefixFailureResult(r, err, "unavailable"))
		return
	}
	resp := api.JobPrefixTaskObjectsResponse{RunID: scope.runtime.RunID, TaskIndex: scope.runtime.TaskIndex,
		Bucket: scope.listing.BucketName, Prefix: scope.listing.Spec.Prefix, OutputPrefix: scope.listing.Spec.OutputPrefix,
		Endpoint: scope.listing.Endpoint, Region: scope.listing.Region, Objects: make([]api.JobPrefixTaskObject, 0, len(objects))}
	var cred object.JobTaskCredential
	if scope.listing.Spec.Presign && len(objects) > 0 {
		if cred, err = s.issueJobPrefixCredential(r, scope); err != nil {
			s.log.Error("issue job task credential failed", "run", scope.runtime.RunID, "task", scope.runtime.TaskIndex, "err", err)
			s.jobPrefixMetrics.task("objects", jobPrefixIssueResult(r, err, jobPrefixCredentialProblem(w, err)))
			return
		}
	}
	now := time.Now()
	for _, o := range objects {
		item := api.JobPrefixTaskObject{Ordinal: o.Ordinal, Key: o.Key, VersionID: o.VersionID, Size: o.Size, ETag: o.ETag, LastModified: o.LastModified}
		if cred.AccessKeyID != "" {
			url, expires, err := object.PresignJobTaskGet(r.Context(), cred, scope.listing.BucketName, o.Key, o.VersionID, now)
			if err != nil {
				s.log.Error("presign job task object failed", "run", scope.runtime.RunID, "err", err)
				api.WriteProblem(w, api.ErrCapacity("could not presign the task's objects"))
				s.jobPrefixMetrics.task("objects", jobPrefixFailureResult(r, err, "unavailable"))
				return
			}
			item.URL, item.URLExpiresAt = url, &expires
		}
		resp.Objects = append(resp.Objects, item)
	}
	s.jobPrefixMetrics.task("objects", "served")
	writeJSON(w, http.StatusOK, resp)
}

// jobPrefixCredentialProblem writes why a task's credential was not issued
// and returns the response's status.
func jobPrefixCredentialProblem(w http.ResponseWriter, err error) int {
	rec := &statusRecorder{ResponseWriter: w}
	if errors.Is(err, object.ErrWorkloadCredentialLimit) {
		api.WriteProblem(rec, api.NewProblem(http.StatusTooManyRequests, "workload_credential_limit", "Too many task credentials",
			fmt.Sprintf("this task attempt already holds %d unexpired credentials for the bucket; reuse one until it nears expiry", api.JobPrefixMaxLiveTaskCredentials)))
	} else {
		object.BucketProblem(rec, err)
	}
	return rec.status
}
