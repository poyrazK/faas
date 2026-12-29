package workloadidentity

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
)

// SandboxClaims is a sandbox session's identity (ADR-20261223213000). It
// names no app, so no Gregale verifier of app identities accepts it.
type SandboxClaims struct {
	jwt.Claims
	AccountID string `json:"account_id"`
	SandboxID string `json:"sandbox_id"`
	// Identity is the name chosen when the session was created.
	Identity string `json:"sandbox_identity"`
}

var sandboxIdentityName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$`)

// ValidSandboxIdentity reports whether name can be a session's identity: 3-40
// lowercase letters, digits and inner hyphens, so it never holds the ':' that
// separates a subject's parts. sandbox_sessions checks the same.
func ValidSandboxIdentity(name string) bool { return sandboxIdentityName.MatchString(name) }

// SandboxSubject is the sub claim of the account's sandboxes named identity:
// the same for every session, so a cloud trust policy can match it.
func SandboxSubject(accountID, identity string) string {
	return "account:" + accountID + ":sandbox:" + identity
}

// MintSandbox creates a short-lived assertion for one running session. Every
// audience Gregale's own services take starts with "gregale:"; a sandbox gets
// none of them.
func (s *Signer) MintSandbox(now time.Time, accountID, sandboxID, identity, audience string) (Token, error) {
	if s == nil || s.signer == nil {
		return Token{}, errors.New("workload identity: signer is not configured")
	}
	if _, err := uuid.Parse(accountID); err != nil {
		return Token{}, errors.New("workload identity: account_id is invalid")
	}
	if _, err := uuid.Parse(sandboxID); err != nil {
		return Token{}, errors.New("workload identity: sandbox_id is invalid")
	}
	if !ValidSandboxIdentity(identity) {
		return Token{}, errors.New("workload identity: sandbox identity is invalid")
	}
	if strings.HasPrefix(strings.ToLower(audience), "gregale:") {
		return Token{}, errors.New("workload identity: audience is reserved for Gregale services")
	}
	base, err := s.hostClaims(now, SandboxSubject(accountID, identity), audience)
	if err != nil {
		return Token{}, err
	}
	raw, err := jwt.Signed(s.signer).Claims(SandboxClaims{Claims: base, AccountID: accountID, SandboxID: sandboxID, Identity: identity}).Serialize()
	if err != nil {
		return Token{}, fmt.Errorf("workload identity: serialize sandbox token: %w", err)
	}
	return Token{AccessToken: raw, TokenType: "Bearer", ExpiresIn: int64(min(s.ttl, DefaultTokenTTL) / time.Second)}, nil
}
