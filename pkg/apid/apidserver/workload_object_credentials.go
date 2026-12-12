package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// workloadObjectCredentials is POST /v1/workload/object-storage/credentials
// (ADR-20261122191423 slice 2, ADR-20261208152756): a live instance trades
// its gregale:bindings token for a 30-minute S3 credential on a bucket its
// app holds a keyless binding to in its environment or, in production, its
// `uses:` grants. The guest's loopback credential endpoint calls it and hands
// the answer to AWS SDKs unchanged. Grant resolution and issuing live in
// pkg/apid/object; this is the route's wiring.
func (s *server) workloadObjectCredentials() http.Handler {
	return middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			started := time.Now()
			caller, instanceID, acct, scope, problem := s.verifyWorkloadCaller(r)
			if problem != nil {
				s.workloadCredentialMetrics.record("none", workloadCallerResult(r, problem, time.Since(started)))
				api.WriteProblem(w, problem)
				return
			}
			// Keyless bucket bindings (ADR-20261208152756) issue in the
			// binding's own environment; uses: grants stay production-only.
			production := state.ProductionDeploymentScope(scope)
			keyless := s.object.KeylessReleased(acct, caller)
			uses := production && s.platformFlagFor(platformflags.CrossAppBindings, appFlagSubject(acct, caller))
			if !keyless && !production {
				s.workloadCredentialMetrics.record("none", "caller_refused")
				api.WriteProblem(w, stageBindingRefused())
				return
			}
			if (!keyless && !uses) || !s.capabilityAllowedFor(r, acct) {
				s.workloadCredentialMetrics.record("none", "caller_refused")
				writeMissingRoute(w, r)
				return
			}
			if problem := s.takeAPIRequestBudget(acct); problem != nil {
				s.workloadCredentialMetrics.record("none", "limit")
				api.WriteProblem(w, problem)
				return
			}
			s.issueWorkloadObjectCredential(w, r, acct, workloadCaller{app: caller, instanceID: instanceID, scope: scope,
				keyless: keyless, uses: uses, started: started})
		}))
}

// workloadCaller is a verified credential request's caller and which kinds
// of grant may answer it.
type workloadCaller struct {
	app        state.App
	instanceID string
	scope      string
	keyless    bool
	uses       bool
	started    time.Time
}

func (s *server) issueWorkloadObjectCredential(w http.ResponseWriter, r *http.Request, acct state.Account, c workloadCaller) {
	var req api.ObjectWorkloadCredentialRequest
	if !decodeJSONLimit(w, r, &req, 4096) {
		s.workloadCredentialMetrics.record("none", "caller_refused")
		return
	}
	caller := c.app
	if c.keyless {
		done, err := s.issueKeylessWorkloadCredential(w, r, acct, c, req.Bucket)
		if done {
			s.workloadCredentialMetrics.record("keyless", "issued")
			return
		}
		if err != nil {
			s.workloadCredentialMetrics.record("keyless", workloadCredentialResultFor(r, err, time.Since(c.started)))
			api.WriteProblem(w, workloadCredentialProblem(caller, req.Bucket, "", err))
			return
		}
		if !c.uses {
			s.workloadCredentialMetrics.record("keyless", "not_granted")
			api.WriteProblem(w, keylessBindingMissing(caller, c.scope, req.Bucket))
			return
		}
	}
	grant, bucket, err := s.object.ResolveWorkloadGrant(r.Context(), acct, caller, req.Bucket)
	if err == nil {
		var resp api.ObjectWorkloadCredentialResponse
		if resp, err = s.object.IssueWorkloadCredential(r.Context(), acct, caller, c.instanceID, bucket, grant.Access, grant.Prefix, "", time.Now()); err == nil {
			s.workloadCredentialMetrics.record("uses", "issued")
			writeJSON(w, http.StatusOK, resp)
			return
		}
	}
	s.workloadCredentialMetrics.record("uses", workloadCredentialResultFor(r, err, time.Since(c.started)))
	api.WriteProblem(w, workloadCredentialProblem(caller, req.Bucket, grant.App, err))
}

// issueKeylessWorkloadCredential answers from a keyless binding the caller
// holds in its environment. done is true once it wrote the response. With
// no bucket named it answers only for an app without uses: grants to choose
// between, so adding a binding never makes an unnamed request ambiguous.
func (s *server) issueKeylessWorkloadCredential(w http.ResponseWriter, r *http.Request, acct state.Account, c workloadCaller, bucketName string) (bool, error) {
	unnamed := !c.uses || len(grantedBucketNames(c.app)) == 0
	binding, bucket, found, err := s.object.ResolveKeylessBinding(r.Context(), acct, c.app, c.scope, bucketName, unnamed)
	if err != nil || !found {
		return false, err
	}
	resp, err := s.object.IssueWorkloadCredential(r.Context(), acct, c.app, c.instanceID, bucket, binding.Permission, binding.KeyPrefix, binding.ID, time.Now())
	if err != nil {
		return false, err
	}
	writeJSON(w, http.StatusOK, resp)
	return true, nil
}

// keylessBindingMissing answers a credential request from an app with no
// keyless binding for the bucket in its environment.
func keylessBindingMissing(caller state.App, scope, bucket string) *api.Problem {
	detail := fmt.Sprintf("app %q holds no keyless binding in environment %q", caller.Slug, scope)
	if bucket != "" {
		detail = fmt.Sprintf("app %q holds no keyless binding for bucket %q in environment %q", caller.Slug, bucket, scope)
	}
	return api.NewProblem(http.StatusForbidden, CodeBindingNotGranted, "Binding not granted", detail).
		WithHint("Bind the bucket keyless in this environment: gregale add bucket BUCKET --app APP --env ENV --keyless.")
}

// reconcileWorkloadCredentials, after a project apply, rescopes or revokes
// the workload S3 credentials of changed apps to match their new `uses:`
// (ADR-20261122191423). Removed apps need nothing: a deleted caller's
// credentials stop resolving. A failure is logged; the credentials then
// lapse within 30 minutes at the latest.
func (s *server) reconcileWorkloadCredentials(ctx context.Context, changed []state.App) {
	for _, app := range changed {
		// Grants resolve against the app's resource account, as when the
		// credential was issued.
		acct, err := state.AppResourceAccount(ctx, s.store, app)
		if err == nil {
			err = s.object.ReconcileWorkloadCredentials(ctx, acct, app)
		}
		if err != nil {
			s.log.Warn("revoke ungranted workload credentials", "app_id", app.ID, "err", err)
		}
	}
}

// grantedBucketNames lists the buckets caller's uses: grants, as a request
// may name them.
func grantedBucketNames(caller state.App) []string {
	var names []string
	if caller.Manifest.Uses != nil {
		for _, grant := range caller.Manifest.Uses.Normalized().Buckets {
			names = append(names, grant.Bucket)
		}
	}
	return names
}

func workloadCredentialProblem(caller state.App, bucket, owner string, err error) *api.Problem {
	service := caller.WorkloadName
	if service == "" {
		service = caller.Slug
	}
	switch {
	case errors.Is(err, object.ErrWorkloadBucketAmbiguous):
		return api.NewProblem(http.StatusBadRequest, api.CodeWorkloadBucketRequired, "Bucket required",
			fmt.Sprintf("app %q holds several bucket grants; name one with ?bucket= on the credential endpoint: %s", caller.Slug, strings.Join(grantedBucketNames(caller), ", ")))
	case errors.Is(err, object.ErrWorkloadBucketNotGranted):
		return api.NewProblem(http.StatusForbidden, CodeBindingNotGranted, "Binding not granted",
			fmt.Sprintf("app %q does not declare bucket %q; add it to project.services.%s.uses.buckets (with the app that owns it) in gregale.yaml and run `%s`", caller.Slug, bucket, service, bindingApplyCommand))
	case errors.Is(err, object.ErrWorkloadBucketNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeWorkloadBucketNotFound, "Granted bucket not found",
			fmt.Sprintf("app %q grants a bucket of %q that does not exist or is not ready in production", caller.Slug, owner))
	case errors.Is(err, object.ErrWorkloadCredentialLimit):
		return api.NewProblem(http.StatusTooManyRequests, "workload_credential_limit", "Too many workload credentials",
			fmt.Sprintf("this instance already holds %d unexpired credentials for the bucket; reuse one until it nears expiry", object.MaxLiveWorkloadCredentials))
	default:
		return api.NewProblem(http.StatusServiceUnavailable, "object_storage_unavailable", "Object storage unavailable",
			"could not issue a workload credential; retry shortly")
	}
}
