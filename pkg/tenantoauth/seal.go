package tenantoauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// What a sealed value is, authenticated with it, so that one cannot be
// used in another's place.
const (
	sealClientSecret = "tenant-oauth-client-secret"
	sealCode         = "tenant-connection-code"
	sealTokens       = "tenant-connection-tokens"
)

// Code is the provider's answer to a sign-in, for outboundd to exchange.
type Code struct {
	Code        string `json:"code"`
	Verifier    string `json:"verifier"`
	RedirectURI string `json:"redirect_uri"`
}

// Tokens is a grant. ConnectionID binds it to its row.
type Tokens struct {
	ConnectionID string     `json:"connection_id"`
	Access       string     `json:"access"`
	Refresh      string     `json:"refresh,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	// The client the grant was given to, for revoking it.
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
}

// SealClientSecret seals a seller's client secret for outboundd.
func SealClientSecret(to []*agekey.Recipient, secret string) ([]byte, error) {
	return secretbox.SealBytesTo(to, sealClientSecret, []byte(secret), api.TenantOAuthClientSecretMaxBytes)
}

// SealCode seals a sign-in's code for outboundd.
func SealCode(to []*agekey.Recipient, code Code) ([]byte, error) { return seal(to, sealCode, code) }

// SealTokens seals a grant for outboundd itself.
func SealTokens(to []*agekey.Recipient, tokens Tokens) ([]byte, error) {
	return seal(to, sealTokens, tokens)
}

// OpenTokens opens the grant of one connection.
func OpenTokens(with []*agekey.Identity, connectionID string, sealed []byte) (Tokens, error) {
	var out Tokens
	if err := open(with, sealTokens, sealed, &out); err != nil {
		return Tokens{}, err
	}
	if out.ConnectionID != connectionID || out.Access == "" {
		return Tokens{}, errors.New("sealed tokens belong to another connection")
	}
	return out, nil
}

func seal(to []*agekey.Recipient, kind string, v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", kind, err)
	}
	defer clear(raw)
	return secretbox.SealBytesTo(to, kind, raw, api.TenantConnectionSealedMaxBytes)
}

func open(with []*agekey.Identity, kind string, sealed []byte, v any) error {
	raw, err := openBytes(with, kind, sealed)
	if err != nil {
		return err
	}
	defer clear(raw)
	if err := json.Unmarshal(raw, v); err != nil {
		// The decoder's error may quote the value.
		return fmt.Errorf("decode %s", kind)
	}
	return nil
}

func openBytes(with []*agekey.Identity, kind string, sealed []byte) ([]byte, error) {
	got, raw, err := secretbox.OpenBytesMulti(with, sealed)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", kind, err)
	}
	if got != kind {
		clear(raw)
		return nil, fmt.Errorf("sealed value is not a %s", kind)
	}
	return raw, nil
}
