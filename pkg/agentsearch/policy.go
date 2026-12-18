// Package agentsearch defines the web_search contract shared by the CLI,
// version admission and the agent capability gateway. No keys in a policy.
package agentsearch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/net/idna"
)

const (
	Brave   = "brave"
	Tavily  = "tavily"
	Exa     = "exa"
	SearXNG = "searxng"
	Custom  = "custom"
)

// Route pins an adapter to a service origin and one POST route. Self-hosted
// adapters are bound to the integration's origin, never to a tool argument.
func Route(provider, endpoint string) (origin, path string, err error) {
	path = "/search"
	switch provider {
	case Brave:
		origin, path = "https://api.search.brave.com", "/res/v1/web/search"
	case Tavily:
		origin = "https://api.tavily.com"
	case Exa:
		origin = "https://api.exa.ai"
	case SearXNG, Custom:
		u, e := url.Parse(endpoint)
		if e != nil || u.Scheme != "https" || !validDomain(u.Hostname()) || u.Host != u.Hostname() || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") || strings.Contains(endpoint, "#") {
			return "", "", errors.New("a public HTTPS origin without credentials, port, path, query or fragment is required")
		}
		return "https://" + u.Hostname(), path, nil
	default:
		return "", "", errors.New("provider must be brave, tavily, exa, searxng or custom")
	}
	if endpoint != "" {
		return "", "", errors.New("hosted search providers have a fixed origin")
	}
	return origin, path, nil
}

type Binding struct {
	Provider      string `json:"provider"`
	IntegrationID string `json:"integration_id"`
	Anonymous     bool   `json:"anonymous,omitempty"`
}

type Policy struct {
	Binding
	Fallback     *Binding `json:"fallback,omitempty"`
	MaxResults   int      `json:"max_results,omitempty"`
	AllowDomains []string `json:"allow_domains,omitempty"`
	DenyDomains  []string `json:"deny_domains,omitempty"`
}

type Web struct {
	Search *Policy `json:"search"`
}

func (p Policy) Bindings() []Binding {
	if p.Fallback != nil {
		return []Binding{p.Binding, *p.Fallback}
	}
	return []Binding{p.Binding}
}

// Match requires a dedicated integration even if a broader integration
// happens to allow the same route. It cannot be an AI or operator credential.
func (b Binding) Match(name, origin string, methods, paths []string) bool {
	endpoint := ""
	if b.Provider == SearXNG || b.Provider == Custom {
		endpoint = origin
	}
	fixed, path, err := Route(b.Provider, endpoint)
	prefix := "search-" + b.Provider
	return err == nil && (name == prefix || strings.HasPrefix(name, prefix+"-")) && origin == fixed &&
		slices.Equal(methods, []string{"POST"}) && slices.Equal(paths, []string{path})
}

// Parse is strict at both version creation and dispatch, including on
// malformed persisted policies and mixed-version rollouts.
func Parse(raw json.RawMessage) (*Policy, error) {
	var cfg Web
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&cfg) != nil || dec.Decode(new(any)) != io.EOF || cfg.Search == nil {
		return nil, errors.New("web must contain only a search policy")
	}
	p := cfg.Search
	for _, b := range p.Bindings() {
		id, err := uuid.Parse(b.IntegrationID)
		if err != nil || id == uuid.Nil || id.String() != b.IntegrationID {
			return nil, errors.New("search requires a canonical integration_id UUID")
		}
		switch b.Provider {
		case Brave, Tavily, Exa, SearXNG, Custom:
		default:
			return nil, errors.New("unknown web search provider")
		}
		if b.Anonymous && b.Provider != SearXNG {
			return nil, errors.New("only searxng may be anonymous")
		}
	}
	if p.Fallback != nil && p.Fallback.IntegrationID == p.IntegrationID {
		return nil, errors.New("search fallback must use a different integration")
	}
	if p.MaxResults < 0 || p.MaxResults > api.AgentSearchMaxResults {
		return nil, fmt.Errorf("search max_results exceeds %d", api.AgentSearchMaxResults)
	}
	if p.MaxResults == 0 {
		p.MaxResults = api.AgentSearchMaxResults
	}
	if len(p.AllowDomains)+len(p.DenyDomains) > api.AgentSearchMaxDomains {
		return nil, errors.New("too many search domains")
	}
	for _, list := range [][]string{p.AllowDomains, p.DenyDomains} {
		for i, d := range list {
			list[i] = strings.ToLower(d)
			if !validDomain(list[i]) {
				return nil, errors.New("search domains must be DNS names without schemes, wildcards or ports")
			}
		}
	}
	return p, nil
}

func validDomain(d string) bool {
	return strings.Contains(d, ".") && net.ParseIP(d) == nil && validDNSName(d)
}

func validDNSName(d string) bool {
	if len(d) > 253 {
		return false
	}
	for _, label := range strings.Split(d, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return true
}

// Allows filters returned URLs only. Reading a page separately requires
// permission for a fetch tool and that tool's own destination checks.
// Hosts are compared in their ASCII (punycode) form without a trailing dot,
// so internationalized and fully qualified result hosts match like any other.
func (p Policy) Allows(host string) bool {
	ascii, err := idna.Lookup.ToASCII(strings.TrimSuffix(host, "."))
	if err != nil {
		return false
	}
	host = strings.ToLower(ascii)
	matches := func(d string) bool { return host == d || strings.HasSuffix(host, "."+d) }
	return validDomain(host) && !slices.ContainsFunc(p.DenyDomains, matches) &&
		(len(p.AllowDomains) == 0 || slices.ContainsFunc(p.AllowDomains, matches))
}
