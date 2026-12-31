package secretd

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// rpcSealSandboxCredential is ADR-20261208174206 §4.
const rpcSealSandboxCredential = "SealSandboxCredential"

// ErrUnknownGroupValue is a secret group value the account does not hold.
var ErrUnknownGroupValue = errors.New("secretd: the account has no such secret group value")

// sandboxCredentialCreatedBy is the audit row's form of who asked.
var sandboxCredentialCreatedBy = regexp.MustCompile(`^(key|account):[0-9A-Za-z_-]{1,64}$`)

// secretGroupNameShape is secret_groups_name_shape.
var secretGroupNameShape = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`)

// SandboxCredentialStore is the optional store surface for sandbox
// credentials.
type SandboxCredentialStore interface {
	// SecretGroupValueSealed returns the account's own group's id and the
	// value's ciphertext, or ErrUnknownGroupValue.
	SecretGroupValueSealed(ctx context.Context, accountID, group, key string) (groupID string, ciphertext []byte, err error)
	// RecordSandboxCredentialSeal appends the audit row.
	RecordSandboxCredentialSeal(ctx context.Context, accountID, groupID, key, credentialSet, createdBy string) error
}

// WithSandboxCredentialRecipient lets secretd seal secret group values for
// sandbox sessions to the fleet recipient vmmd opens (ADR-20261208174206
// §4). Without it SealSandboxCredential refuses.
func (s *Server) WithSandboxCredentialRecipient(r *agekey.Recipient) *Server {
	s.sandboxRecipient = r
	return s
}

// SealSandboxCredential implements secretdpb.SecretdServer. Only apid's
// sandbox-credentials leaf may call it; secretd reads the account's own group
// value itself, records the seal and answers with it sealed to the fleet.
func (s *Server) SealSandboxCredential(ctx context.Context, req *secretdpb.SealSandboxCredentialRequest) (*secretdpb.SealSandboxCredentialResponse, error) {
	refuse := func(reason string, code codes.Code, msg string) (*secretdpb.SealSandboxCredentialResponse, error) {
		s.metrics.refuse(rpcSealSandboxCredential, reason)
		return nil, rpcErr(code, msg)
	}
	name, err := s.peerNode(ctx)
	if err != nil || name != pki.ApidSandboxCredentialsClient {
		return refuse(ReasonNotAuthorized, codes.PermissionDenied, "sandbox credential seals require apid's sandbox-credentials identity")
	}
	store, ok := s.store.(SandboxCredentialStore)
	if !ok || len(s.identities) == 0 || s.sandboxRecipient == nil {
		return refuse(ReasonNotAuthorized, codes.FailedPrecondition, "secretd cannot seal sandbox credentials")
	}
	accountID, group, key, set, by := req.GetAccountId(), req.GetGroup(), req.GetKey(), req.GetCredentialSet(), req.GetCreatedBy()
	if _, err := uuid.Parse(accountID); err != nil {
		return refuse(ReasonNotAuthorized, codes.InvalidArgument, "secretd needs an account id")
	}
	if _, err := uuid.Parse(set); err != nil {
		return refuse(ReasonNotAuthorized, codes.InvalidArgument, "secretd needs the session's credential set")
	}
	if !secretGroupNameShape.MatchString(group) || api.ValidateEnvKey(key) != nil || !sandboxCredentialCreatedBy.MatchString(by) {
		return refuse(ReasonNotAuthorized, codes.InvalidArgument, "secretd needs a group, a key and who asked")
	}
	groupID, ciphertext, err := store.SecretGroupValueSealed(ctx, accountID, group, key)
	if errors.Is(err, ErrUnknownGroupValue) {
		return refuse(ReasonNotAuthorized, codes.NotFound, "the account has no such secret group value")
	}
	if err != nil {
		s.log.Error("secretd: sandbox credential lookup", "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not read the secret group value")
	}
	value, reason, err := s.brokeredValue(ciphertext, accountID, key)
	if err != nil {
		s.log.Warn("secretd: refused sandbox credential", "group", logsanitize.Field(group), "err", err)
		return refuse(reason, codes.FailedPrecondition, err.Error())
	}
	plain := []byte(value)
	defer clear(plain)
	sealed, err := secretbox.SealBytes(s.sandboxRecipient, api.SandboxCredentialsNamespace(set), plain, api.SandboxCredentialValueMaxBytes)
	if err != nil {
		s.log.Error("secretd: seal sandbox credential", "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not seal the value")
	}
	// The record precedes the sealed value: a seal that cannot be recorded
	// does not leave.
	if err := store.RecordSandboxCredentialSeal(ctx, accountID, groupID, key, set, by); err != nil {
		s.log.Error("secretd: record sandbox credential seal", "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not record the seal")
	}
	s.metrics.open(rpcSealSandboxCredential, "sandbox")
	return &secretdpb.SealSandboxCredentialResponse{Sealed: sealed}, nil
}

// brokeredValue opens a secret group value that a proxy will put into
// requests. The refusal it returns names no value.
func (s *Server) brokeredValue(ciphertext []byte, accountID, key string) (value, reason string, err error) {
	if value, reason, err = s.groupValue(ciphertext, accountID, key); err != nil {
		return "", reason, err
	}
	if !api.ValidSandboxCredentialValue(value) {
		// The proxy could not put it in a request: refuse it now, not at boot.
		return "", ReasonNotAuthorized, fmt.Errorf("a sandbox credential's value is %d to %d bytes of printable ASCII, without line breaks",
			api.SandboxCredentialValueMinBytes, api.SandboxCredentialValueMaxBytes)
	}
	return value, "", nil
}

// groupValue opens a secret group value that is bound to the account.
func (s *Server) groupValue(ciphertext []byte, accountID, key string) (value, reason string, err error) {
	inner, binding, err := secretbox.OpenMultiBound(s.identities, ciphertext)
	if err != nil {
		return "", envelopeReason(err), errors.New("secretd refused the value's envelope")
	}
	defer clear(inner)
	if binding.Require(accountID) != nil {
		return "", ReasonWrongAccount, errors.New("the value is not bound to the account")
	}
	value, ok := inner[key]
	if !ok || len(inner) != 1 {
		return "", ReasonNotAuthorized, errors.New("the envelope does not hold exactly the key")
	}
	return value, "", nil
}
