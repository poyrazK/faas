package agents

import (
	"context"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/wire"
)

// A2ACredentialOpener opens the secret group value an organization sends to
// an outside A2A agent (ADR-20261218143724 amendment 14). The value is held
// for one call and never stored or logged. A value secretd will not give is
// an *A2ACredentialRefused.
type A2ACredentialOpener func(ctx context.Context, accountID, group, key, remoteID string) ([]byte, error)

// A2ACredentialRefused is secretd refusing the value itself: missing, not
// the organization's, or not something a header can carry.
type A2ACredentialRefused struct{ Reason string }

func (e *A2ACredentialRefused) Error() string { return e.Reason }

// A2ACredentialsConfig is where apid reaches secretd and the a2a-credentials
// leaf it presents.
type A2ACredentialsConfig struct {
	Target, CertPath, KeyPath, CAPath string
}

// DialA2ACredentials dials secretd with apid's a2a-credentials leaf.
// Without the leaf it returns nil, and remotes naming a secret group value
// refuse their tasks.
func DialA2ACredentials(ctx context.Context, cfg A2ACredentialsConfig) (A2ACredentialOpener, error) {
	if strings.TrimSpace(cfg.Target) == "" || strings.TrimSpace(cfg.CertPath) == "" {
		return nil, nil
	}
	if strings.TrimSpace(cfg.KeyPath) == "" || strings.TrimSpace(cfg.CAPath) == "" {
		return nil, fmt.Errorf("A2A credentials require their TLS key and CA paths")
	}
	tls, err := wire.LoadClientTLSConfigWithPrefix("apid_a2a_credentials_", cfg.CertPath, cfg.KeyPath, cfg.CAPath)
	if err != nil {
		return nil, err
	}
	if tls == nil {
		return nil, fmt.Errorf("A2A credentials require mutual TLS")
	}
	tls.ServerName = pki.SecretdServerName
	conn, err := wire.Dial(ctx, cfg.Target, tls)
	if err != nil {
		return nil, err
	}
	return GRPCA2ACredentials(secretdpb.NewSecretdClient(conn)), nil
}

// GRPCA2ACredentials asks secretd's OpenA2ACredential.
func GRPCA2ACredentials(client secretdpb.SecretdClient) A2ACredentialOpener {
	return func(ctx context.Context, accountID, group, key, remoteID string) ([]byte, error) {
		resp, err := client.OpenA2ACredential(ctx, &secretdpb.OpenA2ACredentialRequest{AccountId: accountID, Group: group, Key: key, RemoteId: remoteID})
		if err == nil {
			return resp.GetValue(), nil
		}
		switch status.Code(err) {
		case codes.NotFound, codes.InvalidArgument, codes.FailedPrecondition:
			return nil, &A2ACredentialRefused{Reason: status.Convert(err).Message()}
		}
		return nil, fmt.Errorf("secretd: %w", err)
	}
}
