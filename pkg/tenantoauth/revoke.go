package tenantoauth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// alreadyOver are the answers of a provider that no longer knows a token.
var alreadyOver = []string{"invalid_token", "invalid_grant", "token_revoked", "token_expired", "invalid_auth", "account_inactive"}

// revoke tells the provider that a grant is over.
func revoke(ctx context.Context, client *http.Client, p Provider, tokens Tokens) error {
	ctx, cancel := context.WithTimeout(ctx, api.TenantConnectionExchangeTimeoutSec*time.Second)
	defer cancel()
	build := p.revoke
	if build == nil {
		build = revokeForm
	}
	req, err := build(ctx, p, tokens)
	if err != nil {
		return fmt.Errorf("%w: build request", errNotTaken)
	}
	status, body, err := send(client, req)
	if err != nil {
		return err
	}
	code := errorCode(body)
	// Slack answers an error with 200.
	if status >= 200 && status < 300 && code == "" || slices.Contains(alreadyOver, code) {
		return nil
	}
	if status == http.StatusNotFound && req.Method == http.MethodDelete {
		return nil
	}
	return fmt.Errorf("%w: HTTP %d", errRejected, status)
}

// revokeForm is RFC 7009. Ending the refresh token ends what came from it
// (§2.1).
func revokeForm(ctx context.Context, p Provider, tokens Tokens) (*http.Request, error) {
	return formRequest(ctx, p.RevokeURL, revocation(tokens))
}

// revokeWithClientForm is RFC 7009 for a provider that asks who revokes.
func revokeWithClientForm(ctx context.Context, p Provider, tokens Tokens) (*http.Request, error) {
	form := revocation(tokens)
	form.Set("client_id", tokens.ClientID)
	if tokens.ClientSecret != "" {
		form.Set("client_secret", tokens.ClientSecret)
	}
	return formRequest(ctx, p.RevokeURL, form)
}

func revocation(tokens Tokens) url.Values {
	if tokens.Refresh != "" {
		return url.Values{"token": {tokens.Refresh}, "token_type_hint": {"refresh_token"}}
	}
	return url.Values{"token": {tokens.Access}, "token_type_hint": {"access_token"}}
}

func formRequest(ctx context.Context, endpoint string, form url.Values) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req, nil
}

func revokeGitHub(ctx context.Context, p Provider, tokens Tokens) (*http.Request, error) {
	body, err := json.Marshal(map[string]string{"access_token": tokens.Access})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, strings.ReplaceAll(p.RevokeURL, "{client_id}", url.PathEscape(tokens.ClientID)), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(tokens.ClientID, tokens.ClientSecret)
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

func revokeSlack(ctx context.Context, p Provider, tokens Tokens) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.RevokeURL, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tokens.Access)
	return req, nil
}
