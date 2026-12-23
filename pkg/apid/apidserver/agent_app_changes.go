// adr: 20261216093500
package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) agentAppChanges() *agents.AppChanges {
	// List the state.Store methods used instead of embedding it: the compiler
	// spells an unnamed interface out in full in every wrapper symbol, so a
	// Store-sized one adds gigabytes to this package's archive.
	store, ok := s.store.(interface {
		AppByID(context.Context, string) (state.App, error)
		state.ReleaseReviewStore
		state.DeploymentSubmissionStore
		state.EnvBatchStore
		state.EnvBatchReceiptReader
		state.ConfigRevisionStore
	})
	if !ok {
		return nil
	}
	keys := map[string]bool{}
	for _, key := range strings.Split(os.Getenv("FAAS_AGENT_PUBLIC_ENV_KEYS"), ",") {
		key = strings.TrimSpace(key)
		if key != "" && len(key) <= 64 && api.ValidateEnvKey(key) == nil {
			keys[key] = true
		}
	}
	return &agents.AppChanges{Store: store, PublicKeys: keys, Policy: statePolicyToDTO, Releases: s.agentReleaseTools(),
		CheckScale: func(acct state.Account, app state.App, req *api.UpdateAppRequest) *api.Problem {
			return validateUpdateApp(req, acct, api.MustLimitsFor(acct.Plan), app)
		},
	}
}

func (s *server) agentReleaseTools() *agents.ReleaseTools {
	store, ok := s.store.(interface {
		agents.ReleaseStore
		state.ReviewedTrafficStore
		state.BindingReleasePolicyStore
	})
	if !ok || os.Getenv("FAAS_AGENT_RELEASES") != "1" {
		return nil
	}
	return &agents.ReleaseTools{
		Store: store,
		Preflight: func(ctx context.Context, acct state.Account, app state.App, d state.Deployment) *api.Problem {
			if p := s.approvalTrafficProblem(ctx, app, d); p != nil {
				return p
			}
			live, err := s.store.LiveDeployments(ctx, app.ID)
			if err != nil {
				return api.ErrCapacity("Cannot inspect the active rollout.")
			}
			for _, row := range live {
				if deploymentScope(row.Scope) == api.DefaultEnvScope && row.CanaryTotalSteps > 0 &&
					(row.RolloutState == "pending" || row.RolloutState == "rolling_out") {
					return api.ErrTrafficChangeDuringCanary()
				}
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPatch, "/v1/deployments/"+d.ID+"/traffic", nil)
			if err != nil {
				return api.ErrValidation("Invalid deployment.")
			}
			req.Pattern = "PATCH /v1/deployments/{id}/traffic"
			req.SetPathValue("id", d.ID)
			_, p := s.bindingReleaseTrafficObservations(req, acct, app, d, 100)
			return p
		},
		Probe: func(ctx context.Context, slug, id string, req api.DeploymentResponseCheckRequest) (api.DeploymentResponseCheckResult, *api.Problem) {
			service := responsecheck.Service{Store: s.store, GatewayURL: s.gatewayControlURL(ctx)}
			return service.Probe(ctx, slug, id, req)
		},
	}
}

// Construct a fresh native request from a server-built, strongly typed change.
// Preserve the principal, discard caller headers, paths, queries and overrides.
// The hosted invocation already checked MFA, both routes and the one-use grant.
func (s *server) applyAgentChange(ctx context.Context, acct state.Account, app state.App, id string, body any) *api.Problem {
	var handler httpkit.AccountHandler
	var payload any
	var attempt string
	method, suffix := http.MethodPost, ""
	var promotion string
	switch change := body.(type) {
	case api.CreateDeploymentRequest:
		handler = s.requireVerifiedEmail(s.withDeploymentSubmission(s.idempotentDeploy(s.createDeployment)))
		payload, suffix, attempt = change, "/deployments", strings.ReplaceAll(id, "-", "")
	case api.UpdateAppRequest:
		handler, method = s.updateApp, http.MethodPatch
		payload = map[string]any{"scaling_policy": change.ScalingPolicy, "deploy_settings_condition": change.DeploySettingsCondition}
	case api.EnvBatchRequest:
		change.RequestID = id
		handler, payload, suffix = s.envBatchHandler(), change, "/env/batch"
	case api.UpdateDeploymentTrafficRequest:
		review := change.ExpectedReview
		if review == nil || review.AppID != app.ID || review.Scope != api.DefaultEnvScope ||
			!api.ValidDeploymentResponseCheckID(review.LatestDeploymentID) || change.TrafficPercent != 100 || change.ExpectedServingDeploymentID == nil {
			return api.ErrValidation("A reviewed promotion is required.")
		}
		handler, method, payload, promotion = s.updateDeploymentTraffic, http.MethodPatch, change, review.LatestDeploymentID
	default:
		return api.ErrValidation("Unsupported agent change.")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return api.ErrCapacity("Could not encode reviewed change.")
	}
	path, pattern, param, value := "/v1/apps/"+app.Slug+suffix, method+" /v1/apps/{slug}"+suffix, "slug", app.Slug
	if promotion != "" {
		path, pattern, param, value = "/v1/deployments/"+promotion+"/traffic", "PATCH /v1/deployments/{id}/traffic", "id", promotion
	}
	req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(raw))
	if err != nil {
		return api.ErrCapacity("Could not prepare reviewed change.")
	}
	req.Pattern = pattern
	req.SetPathValue(param, value)
	req.Header.Set("Content-Type", "application/json")
	if promotion != "" {
		req.Header.Set(api.DeploymentPromotionAttemptHeader, strings.ReplaceAll(id, "-", ""))
	}
	if attempt != "" {
		req.Header.Set(api.DeploymentAttemptHeader, attempt)
	}
	return runReviewedChange(handler, req, acct)
}

func runReviewedChange(handler httpkit.AccountHandler, req *http.Request, acct state.Account) *api.Problem {
	rec := httptest.NewRecorder()
	handler(rec, req, acct)
	if rec.Code >= 200 && rec.Code < 300 {
		return nil
	}
	var problem api.Problem
	if rec.Code >= 400 && rec.Code < 500 && json.Unmarshal(rec.Body.Bytes(), &problem) == nil && problem.Code != "" {
		return api.NewProblem(rec.Code, problem.Code, "Reviewed change refused", "The native admission checks refused this change.")
	}
	return api.ErrCapacity("Check the native receipt before considering another request.")
}
