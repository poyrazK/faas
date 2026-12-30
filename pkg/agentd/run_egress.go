package agentd

import (
	"context"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	// outcomeSecretsUnavailable: the run's secrets are missing, not linked to
	// its app, or this deployment seals none.
	outcomeSecretsUnavailable = "secrets_unavailable"
	// runSecretsTimeout bounds one seal.
	runSecretsTimeout = 10 * time.Second
)

// RunSecrets seals a run's secrets for vmmd; secretdpb.SecretdClient
// implements it.
type RunSecrets interface {
	SealAgentRunCredentials(ctx context.Context, in *secretdpb.SealAgentRunCredentialsRequest, opts ...grpc.CallOption) (*secretdpb.SealAgentRunCredentialsResponse, error)
}

// WithRunSecrets lets the replica start runs whose version names secrets
// (ADR-20261226200000 §6). Without it such a run fails with
// secrets_unavailable.
func (a *Agentd) WithRunSecrets(s RunSecrets) *Agentd {
	a.runSecrets = s
	return a
}

// runEgress is what the claimed run may reach, or nil. The replica names only
// the run: secretd decides which values it gets, and vmmd alone can open
// them. missing tells the run's log which variables got no value. ok is false
// when the run was finished or queued again here.
func (a *Agentd) runEgress(ctx context.Context, claim agentstore.Claim) (egress *scheddpb.AgentRunEgress, missing string, ok bool) {
	if claim.Egress == nil {
		return nil, "", true
	}
	egress = &scheddpb.AgentRunEgress{Allow: claim.Egress.AllowRules()}
	if len(claim.Egress.Secrets) == 0 {
		return egress, "", true
	}
	fail := func(msg string) (*scheddpb.AgentRunEgress, string, bool) {
		a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: outcomeSecretsUnavailable, OutcomeMessage: msg})
		return nil, "", false
	}
	if a.runSecrets == nil {
		return fail("agents cannot use secrets on this deployment")
	}
	sealCtx, cancel := context.WithTimeout(ctx, runSecretsTimeout)
	defer cancel()
	sealed, err := a.runSecrets.SealAgentRunCredentials(sealCtx, &secretdpb.SealAgentRunCredentialsRequest{RunId: claim.RunID, LeaseToken: claim.LeaseToken})
	switch status.Code(err) {
	case codes.OK:
	case codes.FailedPrecondition, codes.NotFound:
		return fail(status.Convert(err).Message())
	default:
		a.requeue(ctx, claim, err)
		return nil, "", false
	}
	egress.CredentialsSealed, egress.CredentialSet = sealed.GetSealed(), sealed.GetCredentialSet()
	if len(sealed.GetMissing()) > 0 {
		missing = "gregale: no value for " + strings.Join(sealed.GetMissing(), ", ") +
			": this run does not serve customers, and the agent names no testFrom\n"
	}
	return egress, missing, true
}
