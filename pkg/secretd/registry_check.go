package secretd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"google.golang.org/grpc/codes"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// rpcCheckRegistryImages is ADR-20261205140000's deploy check.
const rpcCheckRegistryImages = "CheckRegistryImages"

// maxRegistryCheckImages bounds one check; apid sends at most
// api.MaxProjectImagePins.
const maxRegistryCheckImages = api.MaxProjectImagePins

// registryCheckTimeout bounds one image's resolution.
const registryCheckTimeout = 15 * time.Second

// RegistryCheckStore is the optional store surface for the check.
type RegistryCheckStore interface {
	// ProjectRegistryCredential returns the username and sealed password of
	// the project's credential for registry, or
	// ErrUnknownRegistryCredential.
	ProjectRegistryCredential(ctx context.Context, accountID, projectID, registry string) (username string, sealed []byte, err error)
}

// CheckRegistryImages implements secretdpb.SecretdServer. Only apid's
// registry-check leaf may call it. Each image is resolved with the credential
// its pull would use; a credential that does not open, or a registry that
// cannot be reached, reads as unknown so the deploy is never refused for it.
func (s *Server) CheckRegistryImages(ctx context.Context, req *secretdpb.CheckRegistryImagesRequest) (*secretdpb.CheckRegistryImagesResponse, error) {
	refuse := func(code codes.Code, msg string) (*secretdpb.CheckRegistryImagesResponse, error) {
		s.metrics.refuse(rpcCheckRegistryImages, ReasonNotAuthorized)
		return nil, rpcErr(code, msg)
	}
	name, err := s.peerNode(ctx)
	if err != nil || name != pki.ApidRegistryCheckClient {
		return refuse(codes.PermissionDenied, "registry checks require apid's registry-check identity")
	}
	if req.GetAccountId() == "" || len(req.GetImages()) > maxRegistryCheckImages || len(req.GetCredentials()) > api.MaxDeployRegistryCredentials {
		return refuse(codes.InvalidArgument, "secretd needs an account and a bounded list of images and credentials")
	}
	inline := make(map[string]*oci.BasicAuth, len(req.GetCredentials()))
	for _, cred := range req.GetCredentials() {
		inline[cred.GetRegistry()] = &oci.BasicAuth{Username: cred.GetUsername(), Password: cred.GetPassword()}
	}
	resp := &secretdpb.CheckRegistryImagesResponse{}
	for _, image := range req.GetImages() {
		status := s.checkRegistryImage(ctx, req, image, inline)
		resp.Results = append(resp.Results, &secretdpb.RegistryImageResult{Service: image.GetService(), Status: status})
	}
	s.metrics.open(rpcCheckRegistryImages, "registry_check")
	return resp, nil
}

func (s *Server) checkRegistryImage(ctx context.Context, req *secretdpb.CheckRegistryImagesRequest, image *secretdpb.RegistryImageCheck, inline map[string]*oci.BasicAuth) secretdpb.RegistryImageStatus {
	ref, err := oci.ParseReference(image.GetImage())
	if err != nil {
		return secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_UNKNOWN
	}
	host := ref.APIHost()
	auth, ok := inline[host]
	if !ok {
		if auth, err = s.storedRegistryAuth(ctx, req, image.GetAppId(), host); err != nil {
			s.log.Warn("secretd: registry check credential", "registry", logsanitize.Field(host), "err", err)
			return secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_UNKNOWN
		}
	}
	if auth != nil {
		exchanged, err := s.registry.creds.RegistryCredential(ctx, host, auth)
		if err != nil {
			return registryCheckStatus(err)
		}
		auth = exchanged
	}
	resolveCtx, cancel := context.WithTimeout(ctx, registryCheckTimeout)
	defer cancel()
	_, err = s.registry.creds.PullDigestWithAuth(resolveCtx, image.GetImage(), auth)
	return registryCheckStatus(err)
}

// storedRegistryAuth opens the credential a pull of host would use: the
// app's own (which falls back to its project's), else the project's; nil
// for an anonymous pull.
func (s *Server) storedRegistryAuth(ctx context.Context, req *secretdpb.CheckRegistryImagesRequest, appID, host string) (*oci.BasicAuth, error) {
	username, sealed, err := "", []byte(nil), ErrUnknownRegistryCredential
	if appID != "" {
		username, sealed, err = s.store.RegistryCredential(ctx, appID, host)
	}
	if errors.Is(err, ErrUnknownRegistryCredential) && req.GetProjectId() != "" {
		if store, ok := s.store.(RegistryCheckStore); ok {
			username, sealed, err = store.ProjectRegistryCredential(ctx, req.GetAccountId(), req.GetProjectId(), host)
		}
	}
	if errors.Is(err, ErrUnknownRegistryCredential) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(s.buildIdentities) == 0 {
		return nil, errors.New("secretd holds no build identity")
	}
	namespace, password, err := secretbox.OpenBytesMulti(s.buildIdentities, sealed)
	defer clear(password)
	if err == nil && namespace != RegistryCredentialNamespace {
		err = fmt.Errorf("namespace %q, want %s", namespace, RegistryCredentialNamespace)
	}
	if err != nil {
		return nil, err
	}
	return &oci.BasicAuth{Username: username, Password: string(password)}, nil
}

// registryCheckStatus classifies a resolution: only a registry's own 401,
// 403 or 404 is definite.
func registryCheckStatus(err error) secretdpb.RegistryImageStatus {
	switch {
	case err == nil:
		return secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_PULLABLE
	case errors.Is(err, oci.ErrImageNotFound):
		return secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_NOT_FOUND
	}
	switch oci.RegistryStatus(err) {
	case http.StatusUnauthorized, http.StatusForbidden:
		return secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_REFUSED
	case http.StatusNotFound:
		return secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_NOT_FOUND
	}
	return secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_UNKNOWN
}
