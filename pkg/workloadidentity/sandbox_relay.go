package workloadidentity

import (
	"errors"
	"fmt"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
)

// SandboxRelaySubjectPrefix starts the sub claim of a session's relay
// assertion. SandboxSubject starts with "account:", so neither passes for
// the other.
const SandboxRelaySubjectPrefix = "sandbox_relay:"

// SandboxRelayClaims identify the sandbox session behind one relay
// connection to outboundd (ADR-20261231093237). Like an agent run's, the
// assertion goes from host to host and never into the guest.
type SandboxRelayClaims struct {
	jwt.Claims
	AccountID  string `json:"account_id"`
	SandboxID  string `json:"sandbox_id"`
	InstanceID string `json:"instance_id"`
}

// MintSandboxRelay creates a session's short-lived relay assertion.
func (s *Signer) MintSandboxRelay(now time.Time, accountID, sandboxID, instanceID string) (ExecutionToken, error) {
	if s == nil || s.signer == nil {
		return ExecutionToken{}, errors.New("workload identity: signer is not configured")
	}
	if _, err := uuid.Parse(accountID); err != nil {
		return ExecutionToken{}, errors.New("workload identity: account_id is invalid")
	}
	if _, err := uuid.Parse(sandboxID); err != nil {
		return ExecutionToken{}, errors.New("workload identity: sandbox_id is invalid")
	}
	if instanceID == "" {
		return ExecutionToken{}, errors.New("workload identity: instance_id is required")
	}
	base, err := s.hostClaims(now, SandboxRelaySubjectPrefix+sandboxID, OutboundRelayAudience)
	if err != nil {
		return ExecutionToken{}, err
	}
	raw, err := jwt.Signed(s.signer).Claims(SandboxRelayClaims{Claims: base, AccountID: accountID, SandboxID: sandboxID, InstanceID: instanceID}).Serialize()
	if err != nil {
		return ExecutionToken{}, fmt.Errorf("workload identity: serialize sandbox relay token: %w", err)
	}
	return ExecutionToken{jwt: raw}, nil
}

// VerifySandboxRelay accepts only the assertion MintSandboxRelay makes, and
// returns the session it names.
func (v *Verifier) VerifySandboxRelay(token string, now time.Time) (SandboxRelayClaims, error) {
	var c SandboxRelayClaims
	if err := v.signedClaims(token, &c); err != nil {
		return SandboxRelayClaims{}, err
	}
	if err := c.ValidateWithLeeway(jwt.Expected{Issuer: v.issuer, AnyAudience: jwt.Audience{OutboundRelayAudience}, Time: now}, 5*time.Second); err != nil {
		return SandboxRelayClaims{}, errors.New("workload identity: invalid claims")
	}
	_, accountErr := uuid.Parse(c.AccountID)
	_, sandboxErr := uuid.Parse(c.SandboxID)
	if accountErr != nil || sandboxErr != nil || len(c.Audience) != 1 || c.InstanceID == "" || c.ID == "" ||
		c.Subject != SandboxRelaySubjectPrefix+c.SandboxID || c.IssuedAt == nil || c.NotBefore == nil || c.Expiry == nil ||
		c.Expiry.Time().Sub(c.IssuedAt.Time()) > DefaultTokenTTL {
		return SandboxRelayClaims{}, errors.New("workload identity: missing or unbounded sandbox claims")
	}
	return c, nil
}
