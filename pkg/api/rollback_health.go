package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// A code rollback can finish routing before its production checks finish.
// Verification uses the same bounded observations and policy as a database switch.
type RollbackHealthRecheckRequest struct {
	ExpectedRunID string `json:"expected_run_id"`
}

func (c *Client) RecheckRollbackHealth(ctx context.Context, slug, id, run string) (RollbackOperation, error) {
	var out RollbackOperation
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/rollbacks/"+url.PathEscape(id)+"/recheck", RollbackHealthRecheckRequest{ExpectedRunID: run}, &out)
	return out, err
}

// VerifiedProduction requires evidence for every pinned GET on the exact
// deployment. A successful routing receipt alone is insufficient.
func (r RollbackOperation) VerifiedProduction() bool {
	if !r.VerifiedRollbackProbes() || r.Progressive && !r.PassedRollbackStages() {
		return false
	}
	g := r.LiveTraffic
	run := r.Verification.Current
	return g == nil || g.Status == "passed" && g.HasSettledWindows() && g.passedLatency() &&
		!g.ObserveAfter.Before(run.StartedAt) &&
		(!r.Progressive || r.Routing == nil || !g.ObserveAfter.After(*run.StableSince))
}

// VerifiedRollbackProbes checks the GET evidence independently of traffic.
func (r RollbackOperation) VerifiedRollbackProbes() bool {
	v := r.Verification
	if r.Status != "complete" || r.CompletedAt == nil || r.AuditID == "" || v == nil || v.Current == nil || v.Policy.Validate() != nil || r.PreCutoverHealth != nil && !r.PassedPreCutover() {
		return false
	}
	run := v.Current
	if r.Routing != nil && (!r.Routing.Confirmed() || run.StartedAt.Before(*r.Routing.AppliedAt)) {
		return false
	}
	if run.ID == "" || run.Status != "passed" || run.StartedAt.Before(*r.CompletedAt) || run.FinishedAt == nil || run.StableSince == nil || run.StableSince.Before(run.StartedAt) ||
		!run.FinishedAt.Before(run.StartedAt.Add(time.Duration(v.Policy.TimeoutSeconds)*time.Second)) ||
		run.FinishedAt.Sub(*run.StableSince) < time.Duration(v.Policy.StabilizeSeconds)*time.Second ||
		run.Successes < v.Policy.ConsecutiveSuccesses || run.Rounds < run.Successes {
		return false
	}
	return r.verifiedRollbackPaths(run.Probes, run.StartedAt, *run.FinishedAt)
}
