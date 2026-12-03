package apidgrpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

const (
	// sandboxKeysRefresh is how often a gateway refetches apid's sandbox
	// token keys once it has them; sandboxKeysRetry until it does.
	sandboxKeysRefresh = 5 * time.Minute
	sandboxKeysRetry   = 5 * time.Second
	sandboxKeysTimeout = 5 * time.Second
)

// SandboxTokenKeys fetches the public keys that verify sandbox session
// tokens (ADR-20261027090013 §3). They mint nothing, so a gateway may hold
// them (ADR-20261102191500).
func (c *AuthClientImpl) SandboxTokenKeys(ctx context.Context) ([]sandboxtoken.PublicKey, error) {
	if c == nil || c.cli == nil {
		return nil, errors.New("apidgrpc: no apid auth client for sandbox keys")
	}
	resp, err := c.cli.SandboxTokenKeys(ctx, &apidpb.SandboxTokenKeysRequest{})
	if err != nil {
		return nil, fmt.Errorf("apidgrpc: SandboxTokenKeys: %w", err)
	}
	keys := make([]sandboxtoken.PublicKey, 0, len(resp.GetKeys()))
	for _, k := range resp.GetKeys() {
		keys = append(keys, sandboxtoken.PublicKey{ID: k.GetId(), Key: k.GetPublicKey()})
	}
	return keys, nil
}

// RefreshSandboxKeys keeps v's keys current until ctx ends: it retries until
// apid answers, then refetches every few minutes. A failed refetch keeps the
// keys v has.
func RefreshSandboxKeys(ctx context.Context, c *AuthClientImpl, v *sandboxtoken.Verifier, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	for {
		callCtx, cancel := context.WithTimeout(ctx, sandboxKeysTimeout)
		keys, err := c.SandboxTokenKeys(callCtx)
		cancel()
		wait := sandboxKeysRefresh
		if err == nil {
			v.SetKeys(keys)
		}
		if !v.Ready() {
			wait = sandboxKeysRetry
		}
		if err != nil && ctx.Err() == nil {
			log.Warn("apidgrpc: sandbox token keys unavailable", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// sandboxResumeTimeout bounds one ResumeSandboxForCall; a waiting call asks
// again.
const sandboxResumeTimeout = 5 * time.Second

// ResumeSandboxForCall asks apid to resume the session a data-plane call's
// token names (ADR-20261122132055 §1). It answers the session's state and,
// once it runs on a VM, a fresh token. Errors keep apid's gRPC status.
func (c *AuthClientImpl) ResumeSandboxForCall(ctx context.Context, token string) (state, fresh string, err error) {
	if c == nil || c.cli == nil {
		return "", "", errors.New("apidgrpc: no apid auth client for sandbox resumes")
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxResumeTimeout)
	defer cancel()
	resp, err := c.cli.ResumeSandboxForCall(ctx, &apidpb.ResumeSandboxForCallRequest{Token: token})
	if err != nil {
		return "", "", fmt.Errorf("apidgrpc: ResumeSandboxForCall: %w", err)
	}
	return resp.GetState(), resp.GetToken(), nil
}

// ResumeSandboxForPreview asks apid to resume the session a private preview
// request's token names. It answers the session's state and, once it runs,
// its placement. Errors keep apid's gRPC status.
func (c *AuthClientImpl) ResumeSandboxForPreview(ctx context.Context, previewToken string) (state, nodeID, instanceID string, err error) {
	if c == nil || c.cli == nil {
		return "", "", "", errors.New("apidgrpc: no apid auth client for sandbox resumes")
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxResumeTimeout)
	defer cancel()
	resp, err := c.cli.ResumeSandboxForPreview(ctx, &apidpb.ResumeSandboxForPreviewRequest{PreviewToken: previewToken})
	if err != nil {
		return "", "", "", fmt.Errorf("apidgrpc: ResumeSandboxForPreview: %w", err)
	}
	return resp.GetState(), resp.GetNodeId(), resp.GetInstanceId(), nil
}

// ResumeSandboxForFileLink asks apid where a file link's session runs,
// resuming a paused one. Errors keep apid's gRPC status.
func (c *AuthClientImpl) ResumeSandboxForFileLink(ctx context.Context, fileToken string) (state, nodeID, instanceID string, err error) {
	if c == nil || c.cli == nil {
		return "", "", "", errors.New("apidgrpc: no apid auth client for sandbox resumes")
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxResumeTimeout)
	defer cancel()
	resp, err := c.cli.ResumeSandboxForFileLink(ctx, &apidpb.ResumeSandboxForFileLinkRequest{FileToken: fileToken})
	if err != nil {
		return "", "", "", fmt.Errorf("apidgrpc: ResumeSandboxForFileLink: %w", err)
	}
	return resp.GetState(), resp.GetNodeId(), resp.GetInstanceId(), nil
}
