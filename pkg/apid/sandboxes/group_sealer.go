package sandboxes

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// GroupSealerConfig is where apid reaches secretd for sandbox credentials
// and the sandbox-credentials leaf it presents (ADR-20261208174206 §4).
type GroupSealerConfig struct {
	Target, CertPath, KeyPath, CAPath string
}

// DialGroupSealer dials secretd with apid's sandbox-credentials leaf.
// Without the leaf it returns nil, and sessions refuse secret group
// credentials.
func DialGroupSealer(ctx context.Context, cfg GroupSealerConfig) (GroupCredentialSealer, error) {
	if strings.TrimSpace(cfg.Target) == "" || strings.TrimSpace(cfg.CertPath) == "" {
		return nil, nil
	}
	if strings.TrimSpace(cfg.KeyPath) == "" || strings.TrimSpace(cfg.CAPath) == "" {
		return nil, fmt.Errorf("sandbox credentials require their TLS key and CA paths")
	}
	tls, err := wire.LoadClientTLSConfigWithPrefix("apid_sandbox_credentials_", cfg.CertPath, cfg.KeyPath, cfg.CAPath)
	if err != nil {
		return nil, err
	}
	if tls == nil {
		return nil, fmt.Errorf("sandbox credentials require mutual TLS")
	}
	tls.ServerName = pki.SecretdServerName
	conn, err := wire.Dial(ctx, cfg.Target, tls)
	if err != nil {
		return nil, err
	}
	return GRPCGroupSealer(secretdpb.NewSecretdClient(conn)), nil
}

// GRPCGroupSealer asks secretd's SealSandboxCredential.
func GRPCGroupSealer(client secretdpb.SecretdClient) GroupCredentialSealer {
	return func(ctx context.Context, acct state.Account, group, key, set, sessionBy string) ([]byte, *api.Problem) {
		resp, err := client.SealSandboxCredential(ctx, &secretdpb.SealSandboxCredentialRequest{AccountId: acct.ID, Group: group,
			Key: key, CredentialSet: set, CreatedBy: sessionBy})
		if err == nil {
			return resp.GetSealed(), nil
		}
		switch status.Code(err) {
		case codes.NotFound:
			return nil, api.NewProblem(http.StatusNotFound, "secret_group_value_not_found", "Secret group value not found",
				fmt.Sprintf("the account has no secret group %q with a value %q", group, key))
		case codes.InvalidArgument:
			return nil, api.ErrValidation(fmt.Sprintf("credential secret %s/%s: %s", group, key, status.Convert(err).Message()))
		case codes.FailedPrecondition:
			return nil, api.ErrValidation(fmt.Sprintf("credential secret %s/%s cannot be used in a sandbox: %s", group, key,
				status.Convert(err).Message()))
		}
		return nil, api.ErrCapacity("secret group credentials are unavailable right now; retry in a few seconds")
	}
}
