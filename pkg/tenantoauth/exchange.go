package tenantoauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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
	errRejected = errors.New("the provider refused")
	// errGrantOver is the refusal that says the code or token itself is
	// spent, revoked or expired (RFC 6749 invalid_grant).
	errGrantOver = fmt.Errorf("%w: the grant is over", errRejected)
	// errScopes means the grant lacks a scope the connection asked for.
	errScopes = errors.New("the provider granted fewer scopes")
	// errNotTaken means the provider did not process the request.
	errNotTaken = errors.New("the provider did not take the request")
	// errUncertain means the code or token may be spent: nothing repeats it.
	errUncertain = errors.New("the request's outcome is unknown")
)

// exchange sends a code to the provider once.
func exchange(ctx context.Context, client *http.Client, p Provider, clientID, secret string, code Code, scopes []string) (Tokens, error) {
	return requestGrant(ctx, client, p, clientID, secret, url.Values{"grant_type": {"authorization_code"}, "code": {code.Code},
		"code_verifier": {code.Verifier}, "redirect_uri": {code.RedirectURI}}, scopes)
}

// refresh trades a refresh token once. A provider that rotates them spends
// the old one, and one that does not leaves it out of its answer.
func refresh(ctx context.Context, client *http.Client, p Provider, clientID, secret string, old Tokens, scopes []string) (Tokens, error) {
	got, err := requestGrant(ctx, client, p, clientID, secret, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {old.Refresh}}, scopes)
	if got.Refresh == "" {
		got.Refresh = old.Refresh
	}
	return got, err
}

func requestGrant(ctx context.Context, client *http.Client, p Provider, clientID, secret string, form url.Values, scopes []string) (Tokens, error) {
	form.Set("client_id", clientID)
	if secret != "" {
		form.Set("client_secret", secret)
	}
	if p.resource != "" {
		form.Set("resource", p.resource)
	}
	status, body, err := post(ctx, client, p.TokenURL, form)
	if err != nil {
		return Tokens{}, err
	}
	got, err := p.read(status, body, scopes)
	if got.Access != "" {
		got.ClientID = clientID
		if p.revokeWithClient {
			got.ClientSecret = secret
		}
	}
	return got, err
}

// post sends one form. Its errors never hold the form.
func post(ctx context.Context, client *http.Client, endpoint string, form url.Values) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, api.TenantConnectionExchangeTimeoutSec*time.Second)
	defer cancel()
	req, err := formRequest(ctx, endpoint, form)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: build request", errNotTaken)
	}
	return send(client, req)
}

// send makes a request once and reads its answer.
func send(client *http.Client, req *http.Request) (int, []byte, error) {
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		var dial *net.OpError
		if errors.As(err, &dial) && dial.Op == "dial" {
			return 0, nil, fmt.Errorf("%w: %w", errNotTaken, err)
		}
		return 0, nil, fmt.Errorf("%w: %w", errUncertain, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusTooManyRequests {
		return 0, nil, fmt.Errorf("%w: HTTP 429", errNotTaken)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, api.TenantConnectionSealedMaxBytes+1))
	if err != nil || len(body) > api.TenantConnectionSealedMaxBytes {
		return 0, nil, fmt.Errorf("%w: unreadable answer, HTTP %d", errUncertain, resp.StatusCode)
	}
	return resp.StatusCode, body, nil
}

func errorCode(body []byte) string {
	var in struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &in)
	return in.Error
}

// read reads the token endpoint's answer.
func (p Provider) read(status int, body []byte, scopes []string) (Tokens, error) {
	// Some providers answer an error with 200.
	code := errorCode(body)
	switch {
	case (code == "invalid_grant" || slices.Contains(p.spent, code)) && status < 500:
		return Tokens{}, errGrantOver
	case status >= 400 && status < 500 && status != http.StatusRequestTimeout, status == http.StatusOK && code != "":
		return Tokens{}, fmt.Errorf("%w: HTTP %d", errRejected, status)
	}
	var in struct {
		Access    string          `json:"access_token"`
		Refresh   string          `json:"refresh_token"`
		Type      string          `json:"token_type"`
		ExpiresIn json.Number     `json:"expires_in"`
		Scope     json.RawMessage `json:"scope"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &in) != nil {
		return Tokens{}, fmt.Errorf("%w: HTTP %d", errUncertain, status)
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
	for _, want := range p.asked(scopes) {
		if (len(granted) > 0 || p.namesScopes) && !slices.Contains(granted, want) {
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
