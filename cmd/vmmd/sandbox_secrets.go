package main

import (
	"context"
	"fmt"
	"log/slog"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

// sandboxSecretOpenerFromEnv (ADR-20261129120000 §1): FAAS_VMMD_SANDBOX_SECRETS
// unset or "off" fails every session created with secrets; "secretd" opens
// them through the control plane's secretd as this node. apid takes secrets
// only with FAAS_SANDBOX_SECRETS=1, which must not be turned on before every
// agent node's vmmd runs with "secretd".
func sandboxSecretOpenerFromEnv(ctx context.Context, getenv func(string) string, log *slog.Logger) (vmmdgrpc.SandboxSecretsOpener, func(), error) {
	switch mode := getenv("FAAS_VMMD_SANDBOX_SECRETS"); mode {
	case "", "off":
		return nil, func() {}, nil
	case "secretd":
	default:
		return nil, nil, fmt.Errorf("vmmd: FAAS_VMMD_SANDBOX_SECRETS=%q: want off or secretd", mode)
	}
	rpc, closeConn, err := dialSecretd(ctx, getenv, "FAAS_VMMD_SANDBOX_SECRETS", log)
	if err != nil {
		return nil, nil, err
	}
	log.Info("vmmd: sandbox session secrets opened by secretd")
	return sandboxSecretOpener{rpc: rpc}, closeConn, nil
}

// sandboxSecretOpener is vmmdgrpc.SandboxSecretsOpener over secretd.
type sandboxSecretOpener struct {
	rpc secretdpb.SecretdClient
}

func (o sandboxSecretOpener) OpenSandboxSecrets(ctx context.Context, sandboxID string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, secretdOpenTimeout)
	defer cancel()
	resp, err := o.rpc.OpenSandboxSecrets(ctx, &secretdpb.OpenSandboxSecretsRequest{SandboxId: sandboxID})
	if err != nil {
		return nil, fmt.Errorf("secretd: %w", err)
	}
	return resp.GetValues(), nil
}
