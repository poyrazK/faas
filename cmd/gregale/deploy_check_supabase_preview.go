package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	supabasePreviewHost = regexp.MustCompile(`^pr-[0-9]+-[a-z0-9][a-z0-9-]*\.gregale\.app$`)
	supabaseProjectRef  = regexp.MustCompile(`^[a-z0-9]{20}$`)
	supabaseTestUserID  = regexp.MustCompile(`(?i)^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$`)
)

type supabasePreviewInput struct {
	origin, stagingRef, tokenA, tokenB string
}

type supabasePreviewEvidence struct {
	SchemaVersion int    `json:"schema_version"`
	Verification  string `json:"verification"`
	PreviewHost   string `json:"preview_host"`
	CheckedAt     string `json:"checked_at"`
	Anonymous     string `json:"anonymous"`
	UserA         string `json:"user_a"`
	UserB         string `json:"user_b"`
}

// Preview verification exercises only the /my-notes fixture contract. Do
// not add arbitrary destinations or accept any platform/admin credential.
func checkSupabasePreview(ctx context.Context, client *http.Client, input supabasePreviewInput) (supabasePreviewEvidence, error) {
	origin, err := url.Parse(input.origin)
	if err != nil || origin.Scheme != "https" || origin.User != nil ||
		origin.Host != origin.Hostname() || !supabasePreviewHost.MatchString(origin.Hostname()) ||
		(origin.Path != "" && origin.Path != "/") || origin.RawPath != "" ||
		origin.ForceQuery || origin.RawQuery != "" || origin.Fragment != "" {
		return supabasePreviewEvidence{}, errors.New("use the exact https://pr-N-app.gregale.app origin from the PR check")
	}
	if !supabaseProjectRef.MatchString(input.stagingRef) {
		return supabasePreviewEvidence{}, errors.New("set --staging-ref to the disposable Supabase project or branch reference")
	}
	issuer := "https://" + input.stagingRef + ".supabase.co/auth/v1"
	a := supabaseFixtureSubject(input.tokenA, issuer)
	b := supabaseFixtureSubject(input.tokenB, issuer)
	if a == "" || b == "" || a == b {
		return supabasePreviewEvidence{}, errors.New("use two distinct, current test-user access tokens issued by the supplied staging project")
	}
	origin.Path = "/my-notes"
	// A redirect must never carry a user token off the checked preview.
	// Ignore environment proxies for this credential-bearing check.
	checked := *client
	checked.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	probe := func(token, want string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin.String(), nil)
		if err != nil {
			return err
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Cache-Control", "no-cache")
		resp, err := checked.Do(req)
		if err != nil {
			return errors.New("preview request did not complete")
		}
		defer func() { _ = resp.Body.Close() }()
		if token == "" {
			if resp.StatusCode != http.StatusUnauthorized {
				return fmt.Errorf("expected anonymous request to return 401, got %d", resp.StatusCode)
			}
			return nil
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("expected 200 from the signed-in fixture, got %d", resp.StatusCode)
		}
		if !strings.Contains(strings.ToLower(resp.Header.Get("Cache-Control")), "no-store") {
			return errors.New("authenticated response must not be cacheable")
		}
		const maxBody = 32 << 10
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
		var result struct {
			Notes []struct{ Title string } `json:"notes"`
		}
		if err != nil || len(body) > maxBody || json.Unmarshal(body, &result) != nil ||
			len(result.Notes) != 1 || result.Notes[0].Title != want {
			return errors.New("expected only this user's seeded fixture row; check RLS and verify exactly two fixture rows were seeded")
		}
		return nil
	}
	if err := probe("", ""); err != nil {
		return supabasePreviewEvidence{}, fmt.Errorf("anonymous: %w", err)
	}
	if err := probe(input.tokenA, "Gregale fixture A"); err != nil {
		return supabasePreviewEvidence{}, fmt.Errorf("user A: %w", err)
	}
	if err := probe(input.tokenB, "Gregale fixture B"); err != nil {
		return supabasePreviewEvidence{}, fmt.Errorf("user B: %w", err)
	}
	return supabasePreviewEvidence{
		SchemaVersion: 1,
		Verification:  "fixture_observed",
		PreviewHost:   origin.Host,
		CheckedAt:     time.Now().UTC().Format(time.RFC3339),
		Anonymous:     "denied",
		UserA:         "own_row_only",
		UserB:         "own_row_only",
	}, nil
}

// Decode only to reject mismatched configuration before a network request.
// The preview, not this function, verifies the token's cryptographic validity.
func supabaseFixtureSubject(token, issuer string) string {
	if len(token) > 8192 || strings.ContainsAny(token, " \t\r\n") {
		return ""
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] == "" || parts[2] == "" {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Issuer  string `json:"iss"`
		Subject string `json:"sub"`
		Role    string `json:"role"`
		Expiry  int64  `json:"exp"`
	}
	if json.Unmarshal(raw, &claims) != nil || claims.Issuer != issuer ||
		claims.Role != "authenticated" || claims.Expiry <= time.Now().Unix() ||
		!supabaseTestUserID.MatchString(claims.Subject) {
		return ""
	}
	return strings.ToLower(claims.Subject)
}
