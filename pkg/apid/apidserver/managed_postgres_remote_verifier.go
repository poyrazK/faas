package apidserver

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func configurePostgresCutoverVerifier(ctx context.Context, s *appSecretCredentialSink, getenv func(string) string) error {
	target := getenv("FAAS_APID_SECRETD_TARGET")
	if target == "" {
		return nil
	} // fleet-key verification remains compatible
	parsed, err := wire.ParseTarget(target)
	if err != nil || (parsed.Scheme != wire.SchemeTCP && parsed.Scheme != wire.SchemeDNS) {
		return fmt.Errorf("PostgreSQL verifier requires a TLS TCP or DNS target")
	}
	cert, key, ca := getenv("FAAS_APID_SECRETD_TLS_CERT_PATH"), getenv("FAAS_APID_SECRETD_TLS_KEY_PATH"), getenv("FAAS_APID_SECRETD_TLS_CA_PATH")
	if strings.TrimSpace(cert) == "" || strings.TrimSpace(key) == "" || strings.TrimSpace(ca) == "" {
		return fmt.Errorf("PostgreSQL verifier requires its TLS certificate, key and CA paths")
	}
	tls, err := wire.LoadClientTLSConfigWithPrefix("apid_secretd_", cert, key, ca)
	if err != nil {
		return err
	}
	if tls == nil {
		return fmt.Errorf("PostgreSQL verifier requires mutual TLS")
	}
	tls.ServerName = pki.SecretdServerName
	conn, err := wire.Dial(ctx, target, tls)
	if err != nil {
		return err
	}
	// grpc.NewClient is lazy. Keep the connection for the service lifetime;
	// the sink owns the verifier and the daemon process owns the sink.
	s.cutoverProbe = postgresRemoteVerifier(secretdpb.NewSecretdClient(conn))
	return nil
}

func postgresRemoteVerifier(client secretdpb.SecretdClient) func(context.Context, managedpostgres.Cutover, managedpostgres.CutoverCredential, managedpostgres.Database) error {
	return func(ctx context.Context, c managedpostgres.Cutover, m managedpostgres.CutoverCredential, target managedpostgres.Database) error {
		if c.Target.ID != target.ID || c.AccountID != target.AccountID || c.LeaseToken == "" {
			return managedpostgres.ErrConflict
		}
		sum := sha256.Sum256(m.Sealed.Ciphertext)
		_, err := client.VerifyPostgresCutover(ctx, &secretdpb.VerifyPostgresCutoverRequest{AccountId: c.AccountID, CutoverId: c.ID, CredentialId: m.ID,
			LeaseToken: c.LeaseToken, CiphertextSha256: sum[:], Kid: m.Sealed.Kid, ValueHash: m.Sealed.ValueHash, CredentialRef: m.Sealed.Ref})
		return remoteVerificationError(err)
	}
}

// remoteVerificationError keeps secretd's refusal reason: its messages for
// these codes are fixed strings it wrote, never credential material. Before
// 2026-12-20 every failure read "managed postgres unavailable", which hid an
// hour of SQL-probe refusals. Transport errors stay opaque. Only
// FailedPrecondition and InvalidArgument are refusals of the credential:
// secretd answers PermissionDenied for apid's own client certificate,
// Aborted for a lease that moved on and Unavailable or DeadlineExceeded for a
// copy it could not reach, and a later attempt can pass all of those.
func remoteVerificationError(err error) error {
	if err == nil {
		return nil
	}
	st, ok := status.FromError(err)
	if !ok {
		return fmt.Errorf("staged credential verification service: %w", managedpostgres.ErrUnavailable)
	}
	switch st.Code() {
	case codes.FailedPrecondition, codes.InvalidArgument:
		return fmt.Errorf("staged credential verification service refused (%s: %s): %w", st.Code(), st.Message(), managedpostgres.ErrCredentialRefused)
	default:
		return fmt.Errorf("staged credential verification service (%s): %w", st.Code(), managedpostgres.ErrUnavailable)
	}
}
