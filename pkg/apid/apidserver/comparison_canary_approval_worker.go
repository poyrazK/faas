package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) runComparisonApprovalWorker(ctx context.Context) {
	store, ok := s.store.(state.ComparisonApprovalExecutionStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		for range 16 {
			bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
			found, err := s.runApprovedComparisonAdvance(bounded, store)
			cancel()
			if err != nil && ctx.Err() == nil {
				s.log.Warn("apid: execute approved comparison advance", "err", err)
			}
			if !found || err != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) runApprovedComparisonAdvance(ctx context.Context, store state.ComparisonApprovalExecutionStore) (bool, error) {
	claim, err := store.ClaimApprovedComparisonAdvance(ctx)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	problem := s.applyApprovedComparisonAdvance(ctx, claim)
	if problem == nil {
		return true, nil // traffic and the operation receipt committed together
	}
	if ctx.Err() != nil || problem.Status >= 500 || problem.Status == http.StatusTooManyRequests {
		// A possibly committed attempt or transient failure is reclaimed after
		// its lease. The original approval expiry bounds further attempts.
		return true, fmt.Errorf("approval %s: %s", claim.Approval.ID, problem.Code)
	}
	status := api.ComparisonApprovalBlocked
	if problem.Code == api.CodeReleaseReviewChanged {
		status = api.ComparisonApprovalStale
	}
	return true, store.FinishApprovedComparisonAdvance(ctx, claim, status, problem.Code)
}

// Re-enter the native canary handler with the exact typed request. Only this
// worker can supply a claimed approval; it never forwards or stores a bearer.
func (s *server) applyApprovedComparisonAdvance(ctx context.Context, claim state.ComparisonAdvanceExecutionClaim) *api.Problem {
	a := claim.Approval
	id := a.ComparisonAdvanceDeploymentID()
	if id == "" {
		return api.ComparisonCanaryAdvanceChanged()
	}
	actor, err := s.store.AccountByID(ctx, a.AccountID)
	if err != nil {
		return comparisonApprovalAuthorizationProblem(err)
	}
	key, err := s.store.GetAPIKey(ctx, a.AccountID, a.KeyID)
	if err != nil {
		return comparisonApprovalAuthorizationProblem(err)
	}
	if key.OrgID != a.OrgID || !key.ProjectLimitable() ||
		(key.Status != string(state.APIKeyStatusActive) && key.Status != string(state.APIKeyStatusGrace)) ||
		(key.ExpiresAt != nil && !time.Now().Before(*key.ExpiresAt)) {
		return comparisonApprovalAuthorizationProblem(state.ErrNotFound)
	}
	if limits, ok := s.store.(state.APIKeyProjectLimitReader); ok {
		_, limited, err := limits.APIKeyProjectLimit(ctx, key.ID)
		if err != nil {
			return comparisonApprovalAuthorizationProblem(err)
		}
		if limited { // The native write is an account-wide route for these keys.
			return comparisonApprovalAuthorizationProblem(state.ErrNotFound)
		}
	}
	mayDecide, err := agentconnections.MayDecide(ctx, s.store, a, a.DecidedBy)
	if err != nil {
		return comparisonApprovalAuthorizationProblem(err)
	}
	if !mayDecide {
		return comparisonApprovalAuthorizationProblem(state.ErrNotFound)
	}
	input, err := json.Marshal(api.AdvanceCanaryRequest{ExpectedStep: a.ComparisonAdvance.Step, ComparisonAdvance: a.ComparisonAdvance})
	if err != nil {
		return api.ErrInternal("Gregale could not prepare the approved canary advance.")
	}
	key.Hash = nil
	r, err := http.NewRequestWithContext(authmw.WithPrincipal(ctx, actor, &key, nil), http.MethodPost, a.Path, bytes.NewReader(input))
	if err != nil {
		return api.ComparisonCanaryAdvanceChanged()
	}
	r.Pattern = "POST /v1/deployments/{id}/canary/advance"
	r.SetPathValue("id", id)
	apply := func(w http.ResponseWriter, r *http.Request, owner state.Account) {
		s.advanceCanaryWithLeasePolicy(w, r, owner, false, &claim)
	}
	handler := s.capabilityAllowed(s.unclaimedAllowed(s.requireVerificationNotOverdue(s.authorizeAppResource(s.requireScope(api.ScopesDeployWriteSurface...)(apply)))))
	result := httptest.NewRecorder()
	handler(result, r, actor)
	if result.Code == http.StatusOK {
		return nil
	}
	problem := api.Problem{Status: result.Code, Code: api.CodeInternal}
	if err := json.Unmarshal(result.Body.Bytes(), &problem); err != nil || problem.Code == "" {
		return api.NewProblem(result.Code, api.CodeInternal, "Canary advance stopped", "Gregale could not apply the approved canary advance.")
	}
	return &problem
}

func comparisonApprovalAuthorizationProblem(err error) *api.Problem {
	if errors.Is(err, state.ErrNotFound) {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Approval access changed", "The approval or its connection no longer has access to advance this rollout.")
	}
	return api.ErrCapacity("Gregale could not recheck access for the approved canary advance.")
}
