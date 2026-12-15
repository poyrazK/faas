package registrycache

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// maxTokenBytes bounds a token endpoint's answer.
const maxTokenBytes = 64 << 10

// tokenCache keeps anonymous pull tokens per upstream and repository.
type tokenCache struct {
	mu     sync.Mutex
	tokens map[string]token
}

type token struct {
	value   string
	expires time.Time
}

func (t *tokenCache) get(key string, now time.Time) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if tok, ok := t.tokens[key]; ok && now.Before(tok.expires) {
		return tok.value
	}
	return ""
}

func (t *tokenCache) put(key string, tok token) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tokens == nil || len(t.tokens) > maxTags {
		t.tokens = map[string]token{}
	}
	t.tokens[key] = tok
}

// fetch sends one anonymous request to up, answering a Bearer challenge with
// an anonymous pull token for name. Only accept is forwarded: nothing the
// guest sent reaches the upstream.
func (c *Cache) fetch(ctx context.Context, method, up, name, path, accept, byteRange string) (*http.Response, error) {
	key := up + "|" + name
	do := func(tok string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, c.Scheme+"://"+up+path, nil)
		if err != nil {
			return nil, err
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := c.Client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", up, err)
		}
		return resp, nil
	}
	resp, err := do(c.tokens.get(key, c.clock()))
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	challenge := resp.Header.Get("WWW-Authenticate")
	if _, ok := parseBearer(challenge); !ok {
		// Nothing an anonymous token can answer: the caller reads the
		// 401 as an image it may not pull.
		return resp, nil
	}
	_ = resp.Body.Close()
	tok, err := c.anonymousToken(ctx, challenge, name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", up, err)
	}
	c.tokens.put(key, tok)
	return do(tok.value)
}

// anonymousToken asks a Bearer challenge's realm for a pull token for name,
// without credentials.
func (c *Cache) anonymousToken(ctx context.Context, challenge, name string) (token, error) {
	params, ok := parseBearer(challenge)
	if !ok || params["realm"] == "" {
		return token{}, fmt.Errorf("no Bearer challenge")
	}
	realm, err := url.Parse(params["realm"])
	if err != nil || (realm.Scheme != "https" && realm.Scheme != c.Scheme) {
		return token{}, fmt.Errorf("bad token realm %q", params["realm"])
	}
	q := realm.Query()
	if s := params["service"]; s != "" {
		q.Set("service", s)
	}
	q.Set("scope", "repository:"+name+":pull")
	realm.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return token{}, err
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return token{}, fmt.Errorf("token: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return token{}, fmt.Errorf("token: %s", resp.Status)
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxTokenBytes)).Decode(&body); err != nil {
		return token{}, fmt.Errorf("token: %w", err)
	}
	value := body.Token
	if value == "" {
		value = body.AccessToken
	}
	if value == "" {
		return token{}, fmt.Errorf("token: empty")
	}
	life := time.Duration(body.ExpiresIn) * time.Second
	if life <= 0 || life > 5*time.Minute {
		life = 60 * time.Second
	}
	// Renew a little early so a token never expires mid-request.
	return token{value: value, expires: c.clock().Add(life - 10*time.Second)}, nil
}

// parseBearer reads `Bearer k="v",k2="v2"`.
func parseBearer(h string) (map[string]string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(h), "Bearer ")
	if !ok {
		return nil, false
	}
	out := map[string]string{}
	for rest != "" {
		k, after, found := strings.Cut(rest, "=")
		if !found {
			break
		}
		k = strings.ToLower(strings.TrimSpace(strings.TrimLeft(k, ", ")))
		var v string
		if strings.HasPrefix(after, `"`) {
			end := strings.Index(after[1:], `"`)
			if end < 0 {
				return nil, false
			}
			v, rest = after[1:1+end], after[2+end:]
		} else {
			v, rest, _ = strings.Cut(after, ",")
		}
		out[k] = v
		rest = strings.TrimLeft(rest, ", ")
	}
	return out, true
}
