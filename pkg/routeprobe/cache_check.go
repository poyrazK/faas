package routeprobe

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	CacheCheckHeader      = "X-Faas-Cache-Check"
	CacheCheckProofHeader = "X-Faas-Cache-Check-Proof"
	// Drain any response small enough to fill the gateway's 1 MiB cache.
	cacheCheckDrainBytes = 1<<20 + 1
)

type CacheCheckResult struct {
	Status     int    `json:"status"`
	Outcome    string `json:"outcome"`
	Reason     string `json:"reason,omitempty"`
	AgeSeconds *int64 `json:"age_seconds,omitempty"`
}

// TakeCacheCheck removes the per-request challenge before routing or forwarding.
func TakeCacheCheck(headers http.Header) (nonce, ruleID string) {
	values := headers.Values(CacheCheckHeader)
	headers.Del(CacheCheckHeader)
	if len(values) == 1 {
		token, rule, found := strings.Cut(values[0], " ")
		if found && len(token) == 64 && len(rule) > 0 && len(rule) <= 64 && !strings.ContainsAny(rule, " ,\t") {
			if _, err := hex.DecodeString(token); err == nil {
				return token, rule
			}
		}
	}
	return "", ""
}

// AppHost returns the configured public host of an app.
func (c Client) AppHost(slug string) string {
	return strings.ToLower(slug + "." + strings.Trim(c.AppsDomain, "."))
}

// CheckCache sends one anonymous request to the configured gateway. The host
// is a routing header only and must be selected from the app's registry.
func (c Client) CheckCache(ctx context.Context, host, ruleID, method string, target *url.URL) (CacheCheckResult, error) {
	origin, err := url.Parse(c.BaseURL)
	if !c.Configured() || c.AuthorizeCacheCheck == nil || err != nil || origin.Host == "" || origin.User != nil ||
		(origin.Scheme != "http" && origin.Scheme != "https") {
		return CacheCheckResult{}, errors.New("cache checks are unavailable")
	}
	if target == nil || target.IsAbs() || target.Host != "" || (method != http.MethodGet && method != http.MethodHead) {
		return CacheCheckResult{}, errors.New("invalid cache check target")
	}
	origin.Path, origin.RawPath = target.Path, target.RawPath
	origin.RawQuery, origin.ForceQuery, origin.Fragment = target.RawQuery, target.ForceQuery, ""
	nonce, err := NewToken()
	if err != nil {
		return CacheCheckResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, method, origin.String(), nil)
	if err != nil {
		return CacheCheckResult{}, err
	}
	req.Host = host
	if err := c.AuthorizeCacheCheck(ctx, nonce, ruleID, req.Host, req.Method, req.URL.RequestURI()); err != nil {
		return CacheCheckResult{}, fmt.Errorf("authorize cache check: %w", err)
	}
	req.Header.Set(CacheCheckHeader, nonce+" "+ruleID)
	req.Header.Set("User-Agent", "gregale-cache-check/1")
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	noRedirect := *client
	noRedirect.Jar = nil
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		return CacheCheckResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, cacheCheckDrainBytes))
	return readCacheCheckProof(resp, nonce), nil
}

func readCacheCheckProof(resp *http.Response, nonce string) CacheCheckResult {
	out := CacheCheckResult{Status: resp.StatusCode, Outcome: "unconfirmed"}
	values := resp.Header.Values(CacheCheckProofHeader)
	if len(values) != 1 {
		return out
	}
	fields := strings.Fields(values[0])
	if len(fields) != 4 || fields[0] != nonce {
		return out
	}
	switch fields[1] {
	case "hit", "stale", "miss", "bypassed", "unconfirmed":
		out.Outcome = fields[1]
	}
	switch fields[2] {
	case "credentials", "request_ineligible", "response_cache_control", "different_rule", "no_cache_decision":
		out.Reason = fields[2]
	}
	if out.Outcome == "hit" || out.Outcome == "stale" {
		if age, err := strconv.ParseInt(fields[3], 10, 64); err == nil && age >= 0 {
			out.AgeSeconds = &age
		}
	}
	return out
}
