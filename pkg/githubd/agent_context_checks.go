package githubd

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// Checks of pull requests that change a context package (ADR-20261218233807
// amendment 11). apid decides what a check says; githubd delivers it.

// AgentContextCheckStore holds the checks and their delivery state.
type AgentContextCheckStore interface {
	ClaimCheckDelivery(ctx context.Context) (agentcontexts.CheckDelivery, error)
	SaveCheckDelivery(ctx context.Context, d agentcontexts.CheckDelivery) error
	DelayCheckDelivery(ctx context.Context, d agentcontexts.CheckDelivery, delay time.Duration) error
}

var _ AgentContextCheckStore = (*agentcontexts.Store)(nil)

const agentContextCheckPollEvery = 3 * time.Second

// RunAgentContextCheckWorker delivers checks until ctx ends.
func RunAgentContextCheckWorker(ctx context.Context, store AgentContextCheckStore, checks *ChecksAPI, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	ticker := time.NewTicker(agentContextCheckPollEvery)
	defer ticker.Stop()
	for {
		for ctx.Err() == nil {
			// The lease outlives the step, so two writers never overlap.
			step, stop := context.WithTimeout(ctx, (api.AgentContextCheckDeliveryLeaseSeconds-10)*time.Second)
			err := DeliverAgentContextCheck(step, store, checks, log)
			stop()
			if err != nil {
				if !errors.Is(err, agentcontexts.ErrNotFound) && ctx.Err() == nil {
					log.Error("githubd: deliver agent context check", "err", err)
				}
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

// DeliverAgentContextCheck sends one check's newest state to GitHub. It
// returns the store's ErrNotFound when none is due. A GitHub failure is not an
// error: the state is sent again later, a bounded number of times.
func DeliverAgentContextCheck(ctx context.Context, store AgentContextCheckStore, checks *ChecksAPI, log *slog.Logger) error {
	d, err := store.ClaimCheckDelivery(ctx)
	if err != nil {
		return err
	}
	id, err := checks.writeCheckRun(ctx, checkRunTarget{InstallationID: d.InstallationID, Repository: d.Check.Repository,
		HeadSHA: d.Check.Commit, ID: d.CheckRunID}, agentContextCheckPayload(d.Check))
	if err == nil {
		d.CheckRunID = id
		return store.SaveCheckDelivery(ctx, d)
	}
	if ctx.Err() != nil {
		return ctx.Err() // The lease expires and the next claim tries again.
	}
	limit := api.SandboxJobCheckRefusalsMax
	if errors.Is(err, ci.ErrGitHubUnavailable) {
		limit = api.AgentContextCheckDeliveryAttemptsMax
	}
	giveUp := d.Attempts >= limit
	log.Warn("githubd: agent context check not delivered", "check_id", d.Check.ID, "attempt", d.Attempts, "gave_up", giveUp, "err", err)
	if giveUp {
		return store.SaveCheckDelivery(ctx, d)
	}
	return store.DelayCheckDelivery(ctx, d, min(5*time.Second<<min(d.Attempts, 8), 15*time.Minute))
}

func agentContextCheckPayload(c api.AgentContextCheck) checkRunRequest {
	out := checkRunRequest{Name: "Gregale / context " + c.Package, Status: checkInProgress, ExternalID: "agent-context-check:" + c.ID,
		Output: &checkRunOutput{Title: c.Title, Summary: c.Summary}}
	if c.State == api.AgentContextCheckDone {
		out.Status, out.Conclusion = checkCompleted, c.Conclusion
	}
	return out
}
