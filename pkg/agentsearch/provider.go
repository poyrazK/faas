package agentsearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
	"golang.org/x/net/idna"
)

// Query is the entire model-controlled input surface. The provider,
// destination, filters and credential come only from the version and account.
type Query struct {
	Query string `json:"query"`
	Limit int    `json:"limit,omitempty"`
}

// A query must be valid for every provider that could receive it.
func (p Policy) uses(provider string) bool {
	return p.Provider == provider || (p.Fallback != nil && p.Fallback.Provider == provider)
}

func (p Policy) UsesBrave() bool { return p.uses(Brave) }

// MaxQueryChars is shared by MCP discovery and validation before approval.
func (p Policy) MaxQueryChars() int {
	if p.uses(Tavily) {
		return api.AgentSearchTavilyMaxQueryChars
	}
	return api.AgentSearchMaxQueryChars
}

func (p Policy) Decode(raw []byte) (Query, error) {
	var input struct {
		Query string          `json:"query"`
		Limit json.RawMessage `json:"limit"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !utf8.Valid(raw) || dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF ||
		strings.TrimSpace(input.Query) == "" || strings.IndexFunc(input.Query, unicode.IsControl) >= 0 {
		return Query{}, errors.New("invalid web_search query or limit")
	}
	if maxChars := p.MaxQueryChars(); utf8.RuneCountInString(input.Query) > maxChars {
		return Query{}, fmt.Errorf("web_search accepts at most %d characters", maxChars)
	}
	q := Query{Query: strings.TrimSpace(input.Query), Limit: api.AgentSearchDefaultResults}
	if input.Limit != nil && string(input.Limit) != "null" {
		var limit int
		if json.Unmarshal(input.Limit, &limit) != nil || limit < 1 || limit > api.AgentSearchMaxResults {
			return Query{}, errors.New("invalid web_search limit")
		}
		q.Limit = limit
	}
	if p.UsesBrave() && len(strings.Fields(q.Query)) > api.AgentSearchBraveMaxWords {
		return Query{}, fmt.Errorf("web_search with Brave accepts at most %d words", api.AgentSearchBraveMaxWords)
	}
	q.Limit = min(q.Limit, p.MaxResults)
	return q, nil
}

// Request keeps queries out of URLs. Keys are stored in the existing
// managed Authorization format and converted only for the pinned adapter.
func (b Binding) Request(ctx context.Context, origin, auth string, q Query) (*http.Request, error) {
	endpoint := ""
	if b.Provider == Custom || b.Provider == SearXNG {
		endpoint = origin
	}
	fixed, path, err := Route(b.Provider, endpoint)
	if err != nil || fixed != origin {
		return nil, errors.New("unusable search origin")
	}
	var payload any
	var body []byte
	contentType := "application/json"
	switch b.Provider {
	case Brave:
		payload = map[string]any{"q": q.Query, "count": q.Limit, "result_filter": []string{"web"}, "text_decorations": false}
	case Exa:
		payload = map[string]any{"query": q.Query, "numResults": q.Limit, "contents": map[string]bool{"highlights": true}}
	case Tavily:
		payload = map[string]any{"query": q.Query, "max_results": q.Limit, "search_depth": "basic", "include_answer": false, "include_raw_content": false}
	case SearXNG:
		contentType = "application/x-www-form-urlencoded"
		body = []byte(url.Values{"q": {q.Query}, "format": {"json"}}.Encode())
	case Custom:
		payload = q
	}
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fixed+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	if b.Anonymous && b.Provider == SearXNG {
		return req, nil
	}
	key, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok || key == "" || strings.ContainsAny(key, " \t\r\n") {
		return nil, errors.New("search credential unavailable")
	}
	switch b.Provider {
	case Brave:
		req.Header.Set("X-Subscription-Token", key)
	case Exa:
		req.Header.Set("X-Api-Key", key)
	default:
		req.Header.Set("Authorization", auth)
	}
	return req, nil
}

type Result struct {
	Rank    int    `json:"rank"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

type Response struct {
	Source      string   `json:"source"`
	Provider    string   `json:"provider"`
	Results     []Result `json:"results"`
	ResultCount int      `json:"result_count"`
	Partial     bool     `json:"partial,omitempty"`
	Truncated   bool     `json:"truncated,omitempty"`
	Untrusted   bool     `json:"untrusted"`
}

type hit struct {
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Content     string   `json:"content"`
	Description string   `json:"description"`
	Snippet     string   `json:"snippet"`
	Highlights  []string `json:"highlights"`
}

// URL parsing alone accepts empty DNS labels and out-of-range numeric
// ports. Check syntax before policy filtering, including for truncated hits.
func validResultHost(u *url.URL) bool {
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return false
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return false
	}
	host := u.Hostname()
	if _, err := netip.ParseAddr(host); err == nil {
		return true // IP literals are valid URLs, but excluded by Policy.Allows.
	}
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil || ascii == "" || strings.HasPrefix(u.Host, "[") {
		return false
	}
	return validDNSName(strings.TrimSuffix(ascii, "."))
}

// Normalize selects citation fields only. Drop hits echoing a plaintext key.
// Result text is still untrusted, even when it comes from a fixed origin.
func (p Policy) Normalize(provider string, limit int, data []byte, auth string) (Response, error) {
	var wire struct {
		Results []hit `json:"results"`
		Web     *struct {
			Results []hit `json:"results"`
		} `json:"web"`
		UnresponsiveEngines []json.RawMessage `json:"unresponsive_engines"`
		Type                string            `json:"type"`
		Error               json.RawMessage   `json:"error"`
	}
	invalid := errors.New("unusable search response")
	if len(data) > api.AgentSearchMaxResponseBytes || !utf8.Valid(data) || json.Unmarshal(data, &wire) != nil || (len(wire.Error) != 0 && string(wire.Error) != "null") {
		return Response{}, invalid
	}
	hits := wire.Results
	if provider == Brave {
		if wire.Web != nil {
			hits = wire.Web.Results
		} else if wire.Type == "search" {
			hits = []hit{}
		} else {
			return Response{}, invalid
		}
	}
	if hits == nil {
		return Response{}, invalid
	}
	out := Response{Source: "provider:" + provider, Provider: provider, Results: []Result{}, Untrusted: true}
	// Engine diagnostics may contain provider details. Expose only the signal.
	out.Partial = provider == SearXNG && len(wire.UnresponsiveEngines) != 0
	seen := map[string]bool{}
	key := strings.TrimPrefix(auth, "Bearer ")
	// Skip a malformed hit (real indexes return a few), but a response whose
	// hits are all malformed is a broken wire format, not an empty search.
	malformed := 0
	for _, h := range hits {
		u, err := url.Parse(h.URL)
		if err != nil || !u.IsAbs() {
			malformed++
			continue
		}
		if u.Scheme != "https" && u.Scheme != "http" {
			continue
		}
		if !validResultHost(u) || strings.ContainsAny(h.URL, " \\") {
			malformed++
			continue
		}
		// Real pages carry malformed escapes (?q=50%off). Skip such a hit
		// rather than failing the whole search and the provider's circuit.
		if _, err := url.QueryUnescape(u.RawQuery); err != nil {
			continue
		}
		if out.Truncated || len(h.URL) > api.AgentSearchMaxURLBytes || u.User != nil || u.Port() != "" || !p.Allows(u.Hostname()) {
			continue
		}
		u.Fragment, u.RawFragment = "", ""
		u.Host = strings.ToLower(u.Host)
		link := u.String()
		if seen[link] || len(link) > api.AgentSearchMaxURLBytes {
			continue
		}
		text := h.Snippet
		switch provider {
		case Brave:
			text = h.Description
		case Tavily, SearXNG:
			text = h.Content
		case Exa:
			text = strings.Join(h.Highlights, " ")
		}
		if key != "" && (strings.Contains(link, key) || strings.Contains(h.Title, key) || strings.Contains(text, key)) {
			continue
		}
		if len(out.Results) >= limit {
			out.Truncated = true
			continue
		}
		seen[link] = true
		out.Results = append(out.Results, Result{Rank: len(out.Results) + 1, URL: link, Title: clean(h.Title, api.AgentSearchMaxTitleBytes), Snippet: clean(text, api.AgentSearchMaxSnippetBytes)})
	}
	if len(hits) > 0 && malformed == len(hits) {
		return Response{}, invalid
	}
	out.ResultCount = len(out.Results)
	return out, nil
}

func clean(s string, maxBytes int) string {
	return safetext.Truncate(strings.Join(strings.Fields(safetext.Terminal(s)), " "), maxBytes)
}
