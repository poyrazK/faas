package registrycreds

import (
	"context"
	"fmt"
	"strings"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/wire"
)

// DialConfig is where apid reaches secretd for the registry image check and
// the registry-check leaf it presents.
type DialConfig struct {
	Target, CertPath, KeyPath, CAPath string
}

// DialChecker dials secretd with apid's registry-check leaf. Without the
// leaf it returns nil and project deploys skip the check.
func DialChecker(ctx context.Context, cfg DialConfig) (Checker, error) {
	if strings.TrimSpace(cfg.Target) == "" || strings.TrimSpace(cfg.CertPath) == "" {
		return nil, nil
	}
	if strings.TrimSpace(cfg.KeyPath) == "" || strings.TrimSpace(cfg.CAPath) == "" {
		return nil, fmt.Errorf("registry image check requires its TLS key and CA paths")
	}
	tls, err := wire.LoadClientTLSConfigWithPrefix("apid_registry_check_", cfg.CertPath, cfg.KeyPath, cfg.CAPath)
	if err != nil {
		return nil, err
	}
	if tls == nil {
		return nil, fmt.Errorf("registry image check requires mutual TLS")
	}
	tls.ServerName = pki.SecretdServerName
	conn, err := wire.Dial(ctx, cfg.Target, tls)
	if err != nil {
		return nil, err
	}
	return GRPCChecker{Client: secretdpb.NewSecretdClient(conn)}, nil
}

// GRPCChecker asks secretd's CheckRegistryImages.
type GRPCChecker struct{ Client secretdpb.SecretdClient }

// CheckImages implements Checker.
func (c GRPCChecker) CheckImages(ctx context.Context, req CheckRequest) ([]CheckResult, error) {
	in := &secretdpb.CheckRegistryImagesRequest{AccountId: req.AccountID, ProjectId: req.ProjectID}
	for _, image := range req.Images {
		in.Images = append(in.Images, &secretdpb.RegistryImageCheck{Service: image.Service, Image: image.Image.Image, AppId: image.AppID})
	}
	for _, cred := range req.Credentials {
		in.Credentials = append(in.Credentials, &secretdpb.RegistryCheckCredential{Registry: cred.Registry, Username: cred.Username, Password: cred.Password})
	}
	resp, err := c.Client.CheckRegistryImages(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("secretd registry check: %w", err)
	}
	out := make([]CheckResult, 0, len(resp.GetResults()))
	for _, result := range resp.GetResults() {
		status := CheckUnknown
		switch result.GetStatus() {
		case secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_PULLABLE:
			status = CheckPullable
		case secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_REFUSED:
			status = CheckRefused
		case secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_NOT_FOUND:
			status = CheckNotFound
		}
		out = append(out, CheckResult{Service: result.GetService(), Status: status})
	}
	return out, nil
}
