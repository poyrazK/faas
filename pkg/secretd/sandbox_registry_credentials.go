package secretd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// rpcSealSandboxRegistryCredential is ADR-20261207161113 §12.
const rpcSealSandboxRegistryCredential = "SealSandboxRegistryCredential"

// maxRegistryHostBytes bounds a registry host (the audit column's CHECK).
const maxRegistryHostBytes = 255

// SandboxRegistryCredentialStore is the optional store surface for Docker
// sessions' registry credentials. The read side is RegistryCheckStore.
type SandboxRegistryCredentialStore interface {
	RegistryCheckStore
	// RecordSandboxRegistryCredentialSeal appends the audit row.
	RecordSandboxRegistryCredentialSeal(ctx context.Context, accountID, projectID, registry, credentialSet, createdBy string) error
}

// SealSandboxRegistryCredential implements secretdpb.SecretdServer. Only
// apid's sandbox-credentials leaf may call it; secretd reads the project's
// own credential, opens it with the build domain, records the seal and
// answers with the password sealed to the fleet and the username.
func (s *Server) SealSandboxRegistryCredential(ctx context.Context, req *secretdpb.SealSandboxRegistryCredentialRequest) (*secretdpb.SealSandboxRegistryCredentialResponse, error) {
	refuse := func(reason string, code codes.Code, msg string) (*secretdpb.SealSandboxRegistryCredentialResponse, error) {
		s.metrics.refuse(rpcSealSandboxRegistryCredential, reason)
		return nil, rpcErr(code, msg)
	}
	name, err := s.peerNode(ctx)
	if err != nil || name != pki.ApidSandboxCredentialsClient {
		return refuse(ReasonNotAuthorized, codes.PermissionDenied, "sandbox credential seals require apid's sandbox-credentials identity")
	}
	store, ok := s.store.(SandboxRegistryCredentialStore)
	if !ok || len(s.buildIdentities) == 0 || s.sandboxRecipient == nil {
		// Unimplemented, not FailedPrecondition: this secretd has no build
		// domain or fleet recipient, which is the installation's state and
		// not the caller's request. apid answers sandbox_unsupported.
		return refuse(ReasonNotAuthorized, codes.Unimplemented, "secretd cannot seal sandbox registry credentials")
	}
	if prob := validSandboxRegistrySeal(req); prob != "" {
		return refuse(ReasonNotAuthorized, codes.InvalidArgument, prob)
	}
	accountID, projectID, registry, set := req.GetAccountId(), req.GetProjectId(), req.GetRegistry(), req.GetCredentialSet()
	// Docker Hub's credential may be stored under any of its names.
	var username string
	var ciphertext []byte
	for _, host := range api.RegistryCredentialLookupHosts(registry) {
		username, ciphertext, err = store.ProjectRegistryCredential(ctx, accountID, projectID, host)
		if !errors.Is(err, ErrUnknownRegistryCredential) {
			break
		}
	}
	if errors.Is(err, ErrUnknownRegistryCredential) {
		return refuse(ReasonNotAuthorized, codes.NotFound, "the project has no credential for that registry")
	}
	if err != nil {
		s.log.Error("secretd: sandbox registry credential lookup", "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not read the registry credential")
	}
	namespace, password, err := secretbox.OpenBytesMulti(s.buildIdentities, ciphertext)
	defer clear(password)
	if err == nil && namespace != RegistryCredentialNamespace {
		err = fmt.Errorf("namespace %q, want %s", namespace, RegistryCredentialNamespace)
	}
	if err != nil {
		s.log.Warn("secretd: refused sandbox registry credential envelope", "registry", logsanitize.Field(registry), "err", err)
		return refuse(envelopeReason(err), codes.FailedPrecondition, "secretd refused the credential's envelope")
	}
	if !api.ValidSandboxCredentialValue(string(password)) {
		// The proxy could not put it in a request: refuse it before the
		// session is admitted, not at its boot.
		return refuse(ReasonNotAuthorized, codes.FailedPrecondition, fmt.Sprintf(
			"a brokered registry password is %d to %d bytes of printable ASCII, without line breaks",
			api.SandboxCredentialValueMinBytes, api.SandboxCredentialValueMaxBytes))
	}
	if !api.ValidBrokeredRegistryUsername(username) {
		// guest-init would refuse it at the session's boot.
		return refuse(ReasonNotAuthorized, codes.FailedPrecondition, fmt.Sprintf(
			"a brokered registry username is 1 to %d bytes without a colon or line break", api.MaxRegistryUsernameLen))
	}
	sealed, err := secretbox.SealBytes(s.sandboxRecipient, api.SandboxCredentialsNamespace(set), password, api.SandboxCredentialValueMaxBytes)
	if err != nil {
		s.log.Error("secretd: seal sandbox registry credential", "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not seal the credential")
	}
	// The record precedes the sealed value: a seal that cannot be recorded
	// does not leave.
	if err := store.RecordSandboxRegistryCredentialSeal(ctx, accountID, projectID, registry, set, req.GetCreatedBy()); err != nil {
		s.log.Error("secretd: record sandbox registry credential seal", "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not record the seal")
	}
	s.metrics.open(rpcSealSandboxRegistryCredential, "sandbox")
	return &secretdpb.SealSandboxRegistryCredentialResponse{Sealed: sealed, Username: username}, nil
}

// validSandboxRegistrySeal names what a request lacks, or "".
func validSandboxRegistrySeal(req *secretdpb.SealSandboxRegistryCredentialRequest) string {
	if _, err := uuid.Parse(req.GetAccountId()); err != nil {
		return "secretd needs an account id"
	}
	if _, err := uuid.Parse(req.GetProjectId()); err != nil {
		return "secretd needs a project id"
	}
	if _, err := uuid.Parse(req.GetCredentialSet()); err != nil {
		return "secretd needs the session's credential set"
	}
	registry := req.GetRegistry()
	if registry == "" || len(registry) > maxRegistryHostBytes || registry != strings.ToLower(registry) || strings.ContainsAny(registry, "/?# ") {
		return "secretd needs a registry host"
	}
	if !sandboxCredentialCreatedBy.MatchString(req.GetCreatedBy()) {
		return "secretd needs who asked"
	}
	return ""
}
