package secretd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// rpcSealAgentRunCredentials is ADR-20261226200000 §6.
const rpcSealAgentRunCredentials = "SealAgentRunCredentials"

// ErrNoAgentRunEgress is a run that the caller does not hold, that ended, or
// whose version names no secrets.
var ErrNoAgentRunEgress = errors.New("secretd: no such agent run with secrets")

// AgentRunEgress is what secretd reads of a run.
type AgentRunEgress struct {
	AccountID string
	Egress    api.AgentEgress
	// Live is whether the run serves customers.
	Live bool
}

// AgentRunCredentialStore is the optional store surface for the secrets of
// agent runs.
type AgentRunCredentialStore interface {
	SandboxCredentialStore
	// AgentRunEgress returns the run while leaseToken holds it, or
	// ErrNoAgentRunEgress.
	AgentRunEgress(ctx context.Context, runID, leaseToken string) (AgentRunEgress, error)
	// LinkedSecretGroupValueSealed is SecretGroupValueSealed for a group that
	// is linked to the app or to an environment of its project.
	LinkedSecretGroupValueSealed(ctx context.Context, accountID, appID, group, key string) (groupID string, ciphertext []byte, err error)
}

// SealAgentRunCredentials implements secretdpb.SecretdServer. Only agentd's
// leaf may call it. The caller names a run it holds; which secrets it gets,
// live or test, is read here.
func (s *Server) SealAgentRunCredentials(ctx context.Context, req *secretdpb.SealAgentRunCredentialsRequest) (*secretdpb.SealAgentRunCredentialsResponse, error) {
	refuse := func(reason string, code codes.Code, msg string) (*secretdpb.SealAgentRunCredentialsResponse, error) {
		s.metrics.refuse(rpcSealAgentRunCredentials, reason)
		return nil, rpcErr(code, msg)
	}
	name, err := s.peerNode(ctx)
	if err != nil || name != pki.AgentdSecretdClient {
		return refuse(ReasonNotAuthorized, codes.PermissionDenied, "agent run secrets require agentd's secretd identity")
	}
	store, ok := s.store.(AgentRunCredentialStore)
	if !ok || len(s.identities) == 0 || s.sandboxRecipient == nil {
		return refuse(ReasonNotAuthorized, codes.FailedPrecondition, "secretd cannot seal agent run secrets")
	}
	if _, err := uuid.Parse(req.GetRunId()); err != nil || req.GetLeaseToken() == "" {
		return refuse(ReasonNotAuthorized, codes.InvalidArgument, "secretd needs a run and its lease")
	}
	run, err := store.AgentRunEgress(ctx, req.GetRunId(), req.GetLeaseToken())
	if errors.Is(err, ErrNoAgentRunEgress) || err == nil && len(run.Egress.Secrets) == 0 {
		return refuse(ReasonNotAuthorized, codes.NotFound, "no such agent run with secrets")
	}
	if err != nil {
		s.log.Error("secretd: agent run lookup", "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not read the agent run")
	}
	resp, reason, err := s.sealAgentRun(ctx, store, req.GetRunId(), run)
	if reason != "" {
		s.log.Warn("secretd: refused agent run secrets", "run", logsanitize.Field(req.GetRunId()), "err", err)
		return refuse(reason, codes.FailedPrecondition, err.Error())
	}
	if err != nil {
		s.log.Error("secretd: seal agent run secrets", "run", logsanitize.Field(req.GetRunId()), "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not seal the agent run's secrets")
	}
	s.metrics.open(rpcSealAgentRunCredentials, "agent_run")
	return resp, nil
}

// sealAgentRun makes the run's bundle, or none when the run gets no value. A reason comes with an error that the
// customer can act on; it names no value.
func (s *Server) sealAgentRun(ctx context.Context, store AgentRunCredentialStore, runID string, run AgentRunEgress) (*secretdpb.SealAgentRunCredentialsResponse, string, error) {
	resp := &secretdpb.SealAgentRunCredentialsResponse{CredentialSet: uuid.NewString()}
	bundle := api.SandboxCredentialsSealed{}
	var hosts []string
	for _, secret := range run.Egress.Secrets {
		ref := &secret.From
		if !run.Live {
			ref = secret.TestFrom
		}
		value := api.AgentSecretMissingValue
		if ref == nil {
			resp.Missing = append(resp.Missing, secret.Env)
		} else {
			var reason string
			var err error
			if value, reason, err = s.agentSecretValue(ctx, store, runID, resp.CredentialSet, run, *ref, secret.Exposed); err != nil {
				return nil, reason, err
			}
		}
		if secret.Exposed {
			// Without a value the variable stays unset, which code can check.
			if ref != nil {
				bundle.Exposed = append(bundle.Exposed, api.SandboxExposedValue{Env: secret.Env, Value: value})
			}
			continue
		}
		placeholder, err := api.NewSandboxCredentialPlaceholder()
		if err != nil {
			return nil, "", err
		}
		bundle.Credentials = append(bundle.Credentials, api.SandboxSealedCredential{Env: secret.Env, Placeholder: placeholder,
			Value: value, Hosts: secret.Hosts, Headers: secret.Headers, Query: secret.Query})
		hosts = append(hosts, secret.Hosts...)
	}
	if len(bundle.Credentials)+len(bundle.Exposed) == 0 {
		resp.CredentialSet = ""
		return resp, "", nil
	}
	var err error
	if len(hosts) > 0 {
		if bundle.CACertPEM, bundle.CAKeyPEM, err = agentproxy.NewSessionCA(resp.CredentialSet, hosts, time.Now(),
			time.Duration(api.SandboxCredentialCAValidityDays)*24*time.Hour); err != nil {
			return nil, "", err
		}
	}
	plain, err := json.Marshal(bundle)
	if err != nil {
		return nil, "", fmt.Errorf("encode the bundle: %w", err)
	}
	defer clear(plain)
	if len(plain) > api.SandboxCredentialsSealedPlainMaxBytes {
		return nil, ReasonNotAuthorized, fmt.Errorf("the agent's secrets are larger than %d KiB together", api.SandboxCredentialsSealedPlainMaxBytes>>10)
	}
	if resp.Sealed, err = secretbox.SealBytes(s.sandboxRecipient, api.SandboxCredentialsNamespace(resp.CredentialSet), plain, api.SandboxCredentialsSealedPlainMaxBytes); err != nil {
		return nil, "", fmt.Errorf("seal the bundle: %w", err)
	}
	return resp, "", nil
}

// agentSecretValue opens one value and records that it goes to the run. The
// record comes first: a value that cannot be recorded does not leave.
func (s *Server) agentSecretValue(ctx context.Context, store AgentRunCredentialStore, runID, set string, run AgentRunEgress, ref api.SandboxCredentialSecret, exposed bool) (value, reason string, err error) {
	groupID, ciphertext, err := store.LinkedSecretGroupValueSealed(ctx, run.AccountID, run.Egress.AppID, ref.Group, ref.Key)
	if errors.Is(err, ErrUnknownGroupValue) {
		return "", ReasonNotAuthorized, fmt.Errorf("secret %s/%s is missing, or its group is not linked to the agent's app", ref.Group, ref.Key)
	}
	if err != nil {
		return "", "", err
	}
	if !exposed {
		value, reason, err = s.brokeredValue(ciphertext, run.AccountID, ref.Key)
	} else if value, reason, err = s.groupValue(ciphertext, run.AccountID, ref.Key); err == nil && !api.ValidAgentExposedValue(value) {
		reason, err = ReasonNotAuthorized, fmt.Errorf("an exposed value is %d to %d bytes of text", api.SandboxCredentialValueMinBytes, api.SandboxCredentialValueMaxBytes)
	}
	if err != nil {
		return "", reason, fmt.Errorf("secret %s/%s: %w", ref.Group, ref.Key, err)
	}
	if err := store.RecordSandboxCredentialSeal(ctx, run.AccountID, groupID, ref.Key, set, "run:"+runID); err != nil {
		return "", "", err
	}
	return value, "", nil
}
