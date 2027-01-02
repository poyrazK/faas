package workloadidentity

import (
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// FlagsAudience prevents a federation or service token being replayed to Flags.
const FlagsAudience = "gregale:flags"

// OperationsAudience fences runtime reporting from cloud federation and Flags.
const OperationsAudience = "gregale:operations"

// QueuesAudience fences pull-queue leasing (ADR-1140) from other token uses.
const QueuesAudience = "gregale:queues"

// IssuesAudience authenticates exception reports from a running instance
// (ADR-20261206183000): the instance names its own deployment, so reports
// can never be filed under a stale release.
const IssuesAudience = "gregale:issues"

// EventsAudience fences deferred event acknowledgments (ADR-20261031100001)
// from other token uses.
const EventsAudience = "gregale:events"

// DataAPIConnectionsAudience isolates runtime pool reports from other services.
const DataAPIConnectionsAudience = "gregale:data-api:connections"

// DataAPIUsageAudience isolates runtime usage reports (ADR-20261019102108).
const DataAPIUsageAudience = "gregale:data-api:usage"

// DataAPIBudgetAudience fences shared request admission from usage reporting.
const DataAPIBudgetAudience = "gregale:data-api:budget"

// EmailAudience authenticates customer email sends from an app holding a
// keyless email binding (ADR-20261209094951 §6).
const EmailAudience = "gregale:email"

// WebAgentsAudience authenticates a web agent that reads its live settings
// (ADR-20261223163000 decision 15).
const WebAgentsAudience = "gregale:web-agents"

// AgentsAudience fences a stateless agent's callback URL issuance
// (ADR-20261030125501) from other token uses.
const AgentsAudience = "gregale:agents"

// DataAPIEventsAudience isolates change hook publications (ADR-20261022121642).
const DataAPIEventsAudience = "gregale:data-api:events"

// BindingsAudience authorizes producer calls (queue send, realtime publish,
// delayed tasks) on the caller or a sibling app under the caller's
// gregale.yaml `uses:` grants (ADR-20261122191423).
const BindingsAudience = "gregale:bindings"

type Verifier struct {
	keys   jose.JSONWebKeySet
	issuer string
}

func NewVerifier(keys jose.JSONWebKeySet, issuer string) (*Verifier, error) {
	if issuer == "" || len(keys.Keys) == 0 {
		return nil, errors.New("workload identity: issuer and public keys required")
	}
	seen := map[string]bool{}
	for _, key := range keys.Keys {
		rsaKey, ok := key.Key.(*rsa.PublicKey)
		if !ok || rsaKey == nil || rsaKey.N == nil || rsaKey.N.BitLen() < 2048 || rsaKey.E < 3 || rsaKey.E%2 == 0 || key.KeyID == "" || seen[key.KeyID] || key.Use != "sig" || key.Algorithm != "RS256" {
			return nil, errors.New("workload identity: expected unique RS256 public signing keys")
		}
		seen[key.KeyID] = true
	}
	return &Verifier{keys: keys, issuer: issuer}, nil
}
func LoadVerifier(path, issuer string) (*Verifier, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read workload public keys: %w", err)
	}
	var keys jose.JSONWebKeySet
	if err = json.Unmarshal(raw, &keys); err != nil {
		return nil, fmt.Errorf("decode workload public keys: %w", err)
	}
	return NewVerifier(keys, issuer)
}
func (v *Verifier) Verify(token, audience string, now time.Time) (Claims, error) {
	var c Claims
	if err := v.signedClaims(token, &c); err != nil {
		return c, err
	}
	if err := c.ValidateWithLeeway(jwt.Expected{Issuer: v.issuer, AnyAudience: jwt.Audience{audience}, Time: now}, 5*time.Second); err != nil {
		return c, errors.New("workload identity: invalid claims")
	}
	if c.AccountID == "" || c.AppID == "" || c.InstanceID == "" || !c.SubjectMatches() || c.ID == "" || c.Expiry == nil || c.IssuedAt == nil || c.Expiry.Time().Sub(c.IssuedAt.Time()) > DefaultTokenTTL || !c.Expiry.Time().After(c.IssuedAt.Time()) {
		return c, errors.New("workload identity: missing or unbounded workload claims")
	}
	return c, nil
}

// signedClaims reads the claims of a token one of the trusted keys signed.
// The caller checks the claims.
func (v *Verifier) signedClaims(token string, claims any) error {
	if v == nil || len(token) > 8192 {
		return errors.New("workload identity: unavailable or oversized token")
	}
	parsed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil || len(parsed.Headers) != 1 {
		return errors.New("workload identity: invalid signed token")
	}
	keys := v.keys.Key(parsed.Headers[0].KeyID)
	if len(keys) != 1 {
		return errors.New("workload identity: untrusted key")
	}
	if err = parsed.Claims(keys[0].Key, claims); err != nil {
		return errors.New("workload identity: invalid signature")
	}
	return nil
}
