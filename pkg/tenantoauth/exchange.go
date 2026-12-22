package tenantoauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
)

var (
	// errRejected means the provider answered and gave no grant.
	errRejected = errors.New("the provider rejected the sign-in")
	// errScopes means the grant lacks a scope the connection asked for.
	errScopes = errors.New("the provider granted fewer scopes")
	// errUncertain means the code may be spent: nothing repeats it.
	errUncertain = errors.New("the exchange's outcome is unknown")
)

// exchange sends a code to the provider once.
func exchange(ctx context.Context, client *http.Client, p Provider, clientID, secret string, code Code, scopes []string) (Tokens, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {code.Code}, "code_verifier": {code.Verifier},
		"redirect_uri": {code.RedirectURI}}
	if secret != "" {
		form.Set("client_secret", secret)
	}
	ctx, cancel := context.WithTimeout(ctx, api.TenantConnectionExchangeTimeoutSec*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, fmt.Errorf("%w: build request", errUncertain)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		// url.Error names the endpoint only; the form is not in it.
		return Tokens{}, fmt.Errorf("%w: %w", errUncertain, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, api.TenantConnectionSealedMaxBytes+1))
	if err != nil || len(body) > api.TenantConnectionSealedMaxBytes {
		return Tokens{}, fmt.Errorf("%w: unreadable answer, HTTP %d", errUncertain, resp.StatusCode)
	}
	return grant(resp.StatusCode, body, scopes)
}

// grant reads a token endpoint's answer.
func grant(status int, body []byte, scopes []string) (Tokens, error) {
	if status >= 400 && status < 500 && status != http.StatusRequestTimeout {
		return Tokens{}, fmt.Errorf("%w: HTTP %d", errRejected, status)
	}
	var in struct {
		Access    string          `json:"access_token"`
		Refresh   string          `json:"refresh_token"`
		Type      string          `json:"token_type"`
		ExpiresIn json.Number     `json:"expires_in"`
		Scope     json.RawMessage `json:"scope"`
		Error     string          `json:"error"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &in) != nil {
		return Tokens{}, fmt.Errorf("%w: HTTP %d", errUncertain, status)
	}
	// Some providers answer an error with 200.
	if in.Error != "" {
		return Tokens{}, errRejected
	}
	if !token(in.Access) || in.Refresh != "" && !token(in.Refresh) || in.Type != "" && !strings.EqualFold(in.Type, "bearer") {
		return Tokens{}, fmt.Errorf("%w: unusable token", errUncertain)
	}
	out := Tokens{Access: in.Access, Refresh: in.Refresh}
	if s, err := in.ExpiresIn.Int64(); err == nil && s > 0 && s < 10*365*24*3600 {
		at := time.Now().Add(time.Duration(s) * time.Second)
		out.ExpiresAt = &at
	}
	// RFC 6749 §5.1: a grant without scope has the scopes asked for.
	granted := scopeList(in.Scope)
	for _, want := range scopes {
		if len(granted) > 0 && !slices.Contains(granted, want) {
			return out, errScopes
		}
	}
	return out, nil
}

// scopeList reads a scope that is a string, as the RFC has it, or a list.
func scopeList(raw json.RawMessage) []string {
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil
	}
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
}

// token reports whether s can go in an Authorization header.
func token(s string) bool {
	return s != "" && len(s) <= api.TenantConnectionTokenMaxBytes && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x21 || r > 0x7e })
}
