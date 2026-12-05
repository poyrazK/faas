package api

import (
	"fmt"
	"slices"
	"time"
)

// NewAPIKeyExpiry is the expiry stamped on a newly minted API key. Every
// key, full-access (admin) ones included, expires DefaultAPIKeyLifetimeDays
// after it is minted, so a leaked key stops working within a year even if
// nobody rotates it. Agent keys run unattended and expire sooner
// (AgentKeyLifetime, ADR-20261029085359). Keys minted before this rule keep
// whatever expiry they had (ADR-20261114120000).
func NewAPIKeyExpiry(scopes []string, now time.Time) *time.Time {
	t := now.UTC().Add(time.Duration(DefaultAPIKeyLifetimeDays) * 24 * time.Hour)
	if slices.Contains(scopes, ScopeAgent) {
		t = now.UTC().Add(AgentKeyLifetime)
	}
	return &t
}

// MinAPIKeyRequestedLifetime is the shortest lifetime a key create may ask for.
const MinAPIKeyRequestedLifetime = time.Minute

// RequestedAPIKeyExpiry applies a create request's ExpiresInS to the default
// expiry: a request may only shorten it. It returns an error for a lifetime
// under MinAPIKeyRequestedLifetime or past the default.
func RequestedAPIKeyExpiry(scopes []string, expiresInS int64, now time.Time) (*time.Time, error) {
	def := NewAPIKeyExpiry(scopes, now)
	if expiresInS == 0 {
		return def, nil
	}
	// Compare in seconds: multiplying a huge value into a Duration wraps.
	if expiresInS < int64(MinAPIKeyRequestedLifetime/time.Second) {
		return nil, fmt.Errorf("a key must live at least %s (asked for %ds)", MinAPIKeyRequestedLifetime, expiresInS)
	}
	if longest := def.Sub(now.UTC()); expiresInS > int64(longest/time.Second) {
		return nil, fmt.Errorf("a key can live at most %d days, its default (asked for %ds)", int(longest.Hours()/24), expiresInS)
	}
	t := now.UTC().Add(time.Duration(expiresInS) * time.Second)
	return &t, nil
}
