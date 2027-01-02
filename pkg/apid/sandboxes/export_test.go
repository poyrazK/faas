package sandboxes

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// JobCredentials exposes jobCredentials to sandboxes_test.
func (h *Handler) JobCredentials(r *http.Request, acct state.Account, req *agentstore.SandboxJobInput, a *agentstore.SandboxAdmission, check bool) *api.Problem {
	return h.jobCredentials(r, acct, req, a, check)
}

// CommandEnv exposes commandEnv to sandboxes_test.
func (s *SandboxJobSecretService) CommandEnv(ctx context.Context, account string, input agentstore.SandboxJobInput) (map[string]string, []api.SandboxJobSecretBinding, *api.Problem) {
	return s.commandEnv(ctx, account, input)
}

// JobCommandEnv exposes jobCommandEnv to sandboxes_test.
var JobCommandEnv = jobCommandEnv

// StageGitHubEvent exposes stageGitHubEvent to sandboxes_test.
var StageGitHubEvent = stageGitHubEvent

// RerunGitHubEvent exposes rerunGitHubEvent to sandboxes_test.
var RerunGitHubEvent = rerunGitHubEvent

// JobCacheDigest exposes jobCacheDigest to sandboxes_test.
var JobCacheDigest = jobCacheDigest

// SandboxJobSecretNamespace exposes sandboxJobSecretNamespace.
var SandboxJobSecretNamespace = sandboxJobSecretNamespace

// CreatorKeyID exposes creatorKeyID to sandboxes_test.
func CreatorKeyID(ctx context.Context) string { return creatorKeyID(ctx) }

// CreateRunProblem exposes createRunProblem to sandboxes_test.
func (h *Handler) CreateRunProblem(acct state.Account, sb agentstore.Sandbox, err error) *api.Problem {
	limit, maxActive := runsActiveMax(acct, sb)
	return h.createRunProblem(acct, limit, maxActive, err)
}

// ToolCallOverdue exposes toolCallOverdue to sandboxes_test.
var ToolCallOverdue = toolCallOverdue

// AppendRunOutput exposes appendRunOutput to sandboxes_test.
var AppendRunOutput = appendRunOutput

// ToolRunDelay exposes toolRunDelay to sandboxes_test.
func (h *Handler) ToolRunDelay(run *agentstore.SandboxToolRun, slow time.Duration) time.Duration {
	return h.toolRunDelay(run, slow)
}

// VolumeReadsHeld is how many of apid's volume reads are held.
func (h *Handler) VolumeReadsHeld() int { return len(h.volumeReads.slots) }

const (
	ToolSecretNoTools = toolSecretNoTools
	ToolSecretScript  = toolSecretScript
)

// SweepNetworkPolicies makes one pass of the network policy sweep.
func (h *Handler) SweepNetworkPolicies(ctx context.Context) {
	h.sweepNetworkPolicies(ctx, h.Store.(NetworkPolicyStore))
}

// EffectiveEgress computes a session's rules on a named policy.
func EffectiveEgress(account agentstore.SandboxEgressPolicy, p agentstore.NetworkPolicy, own agentstore.SandboxOwnEgress,
	creds []api.SandboxCredentialView, proxied bool) (allow, deny, reportAllow, reportDeny []string) {
	e := effectiveEgress(account, p, own, creds, proxied)
	return e.allow, e.deny, e.reportAllow, e.reportDeny
}

// UseUpCreatePace takes what is left of the account's pace for new sessions.
func (h *Handler) UseUpCreatePace(acct state.Account) {
	perMinute := api.SandboxCreatesPerMinute[acct.Plan.PlanIndex()]
	for {
		if _, ok := h.creates.take(acct.ID, perMinute, 1, h.now()); !ok {
			return
		}
	}
}
