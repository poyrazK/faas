package preview

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// IssuesAudience is the workload-identity audience Issues ingest accepts from
// a running Gregale instance (ADR-20261206183000).
const IssuesAudience = "gregale:issues"

// issueWorkloadTokens caches the instance's gregale:issues token from the
// loopback workload identity endpoint and refreshes it before it expires.
type issueWorkloadTokens struct {
	url       string
	client    *http.Client
	mu        sync.Mutex
	value     string
	refreshAt time.Time
}

func newIssueWorkloadTokens(endpoint string, client *http.Client) (*issueWorkloadTokens, error) {
	if endpoint == "" {
		endpoint = os.Getenv("FAAS_WORKLOAD_IDENTITY_ENDPOINT")
	}
	u, err := url.Parse(endpoint)
	if endpoint == "" || err != nil {
		return nil, errors.New("a Gregale issue ingest token is required outside a Gregale VM (set Token or GREGALE_ISSUE_TOKEN)")
	}
	if u.Scheme != "http" || u.User != nil || u.Path == "" {
		return nil, errors.New("faas: workload identity endpoint must be loopback HTTP")
	}
	switch strings.ToLower(strings.Trim(u.Hostname(), "[]")) {
	case "127.0.0.1", "::1", "localhost":
	default:
		return nil, errors.New("faas: workload identity endpoint must be loopback HTTP")
	}
	q := u.Query()
	q.Set("audience", IssuesAudience)
	u.RawQuery, u.Fragment = q.Encode(), ""
	return &issueWorkloadTokens{url: u.String(), client: client}, nil
}

func (s *issueWorkloadTokens) get(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value != "" && time.Now().Before(s.refreshAt) {
		return s.value, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return "", err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("workload identity unavailable")
	}
	var body struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&body); err != nil || body.AccessToken == "" || len(body.AccessToken) > 8192 {
		return "", errors.New("invalid workload identity response")
	}
	lifetime := 5 * time.Minute
	if body.ExpiresIn > 0 {
		lifetime = time.Duration(body.ExpiresIn) * time.Second
	}
	s.value, s.refreshAt = body.AccessToken, time.Now().Add(max(lifetime-time.Minute, lifetime/2))
	return s.value, nil
}

func (s *issueWorkloadTokens) invalidate() {
	s.mu.Lock()
	s.value = ""
	s.mu.Unlock()
}
