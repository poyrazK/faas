package sandboxes

import (
	"context"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	branchProtectionTimeout     = 2 * time.Second
	branchProtectionConcurrency = 4
)

// withBranchProtection adds the branches of a trigger with allow_secrets that
// GitHub does not protect. The trigger is already set, so a failed lookup only
// says so (ADR-20261223224611 amendment 12).
func (h *Handler) withBranchProtection(ctx context.Context, account string, trigger api.SandboxJobTrigger) api.SandboxJobTriggerResult {
	out := api.SandboxJobTriggerResult{SandboxJobTrigger: trigger}
	if !trigger.AllowSecrets {
		return out
	}
	branches := trigger.Branches()
	if h.BranchProtection == nil {
		out.UncheckedBranches = branches
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, branchProtectionTimeout)
	defer cancel()
	protected, known := make([]bool, len(branches)), make([]bool, len(branches))
	var lookups errgroup.Group
	lookups.SetLimit(branchProtectionConcurrency)
	for i, branch := range branches {
		lookups.Go(func() error {
			is, found, err := h.BranchProtection(ctx, account, trigger.InstallationID, trigger.Repository, branch)
			protected[i], known[i] = is, found && err == nil
			return nil
		})
	}
	_ = lookups.Wait()
	for i, branch := range branches {
		switch {
		case !known[i]:
			out.UncheckedBranches = append(out.UncheckedBranches, branch)
		case !protected[i]:
			out.UnprotectedBranches = append(out.UnprotectedBranches, branch)
		}
	}
	return out
}
