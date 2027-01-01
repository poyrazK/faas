package agentproxy

// adr: 20261224200000 §3, §4, §6 — what a brokered host's request may do:
// which credentials go with it, whether it is forwarded to the customer's
// own service, and the 403 a request no rule allows gets.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/packagefirewall"
)

// CodeRequestNotAllowed is the problem code of a refused request.
const CodeRequestNotAllowed = "sandbox_request_not_allowed"

// OutcomeBrokerPlainHTTP refuses port 80 to a host with rules or forwards:
// the proxy checks requests only where it terminates TLS.
const OutcomeBrokerPlainHTTP = "broker_plain_http"

// overrideHeaders let a request mean another method or path than it shows.
var overrideHeaders = []string{"X-Http-Method-Override", "X-Http-Method", "X-Method-Override", "X-Original-Url", "X-Rewrite-Url",
	"X-Original-Uri"}

// brokerDecision is what the proxy does with one request.
type brokerDecision struct {
	// forward, when set, takes the request instead of its host; nothing is
	// swapped in it.
	forward *BrokerCredential
	// credentials are those that may go with it.
	credentials []BrokerCredential
	// refused says why the request goes nowhere.
	refused string
}

// Guards reports whether requests to host are checked, by rules or for
// forwarding or by package rules, so it must not be reached over plain HTTP.
func (b *Broker) Guards(host string) bool {
	return b != nil && (slices.ContainsFunc(b.credentialsFor(host), BrokerCredential.guards) ||
		b.packages.Blocks() && packagefirewall.Guards(host))
}

func (c BrokerCredential) guards() bool {
	return len(c.Allow) > 0 || c.Use == api.SandboxCredentialUseForward
}

// decide picks what happens to req. A host no credential of which has rules
// or is a forward takes every request, as it did before rules.
func (b *Broker) decide(req *http.Request, host string) brokerDecision {
	creds := b.credentialsFor(host)
	if !slices.ContainsFunc(creds, BrokerCredential.guards) {
		return brokerDecision{credentials: creds}
	}
	segs, encodedSlash, ok := requestSegments(req.URL)
	if !ok {
		return brokerDecision{refused: "its path has empty, dot or doubly encoded segments, which a rule cannot match"}
	}
	for h := range req.Header {
		if slices.ContainsFunc(overrideHeaders, func(o string) bool { return headerNamed(h, o) }) {
			return brokerDecision{refused: "it carries " + h + ", which can change its method or path after the rules are checked"}
		}
	}
	sent := sentHeaders(req.Header)
	d := brokerDecision{}
	// allowed: a rule, of the host or of a credential, allows the request.
	// open: a credential without rules leaves the host open, unless the host
	// has rules of its own.
	allowed, open, hostRules := false, false, []BrokerCredential{}
	limited := []BrokerCredential{}
	pathForward := false
	for i := range creds {
		c := creds[i]
		switch {
		case c.Use == api.SandboxCredentialUseForward:
			if len(c.Allow) == 0 || forwardMatches(c.Allow, req.Method, segs) {
				return brokerDecision{forward: &c}
			}
			pathForward = true
		case c.Use == api.SandboxCredentialUseRules:
			hostRules = append(hostRules, c)
			allowed = allowed || anyRule(c.Allow, req, sent, segs)
		case c.Use == api.SandboxCredentialUseNPM:
			// npm narrows itself to package reads.
			open = true
			d.credentials = append(d.credentials, c)
		case len(c.Allow) == 0:
			open = true
			d.credentials = append(d.credentials, c)
		case anyRule(c.Allow, req, sent, segs):
			allowed = true
			d.credentials = append(d.credentials, c)
		default:
			limited = append(limited, c)
		}
	}
	if pathForward && encodedSlash {
		// Its server may read the encoded slash as one, and the request as
		// one a forward names.
		return brokerDecision{refused: "its path has an encoded slash, and requests to this host are forwarded by path"}
	}
	if carried := carrying(req, limited); len(carried) > 0 {
		return brokerDecision{refused: missingRule(carried)}
	}
	if len(limited)+len(hostRules) > 0 && !allowed && (!open || len(hostRules) > 0) {
		return brokerDecision{refused: missingRule(append(hostRules, limited...))}
	}
	return d
}

// carrying are the limited credentials the request tries to use.
func carrying(req *http.Request, limited []BrokerCredential) []BrokerCredential {
	var out []BrokerCredential
	for _, c := range limited {
		if carriesPlaceholder(req, c.Placeholder) {
			out = append(out, c)
		}
	}
	return out
}

func missingRule(ruled []BrokerCredential) string {
	var parts []string
	for _, c := range ruled {
		who := "credential " + c.Name + " allows "
		if c.Use == api.SandboxCredentialUseRules {
			who = "the host's rules allow "
		}
		parts = append(parts, who+describeRules(c.Allow))
	}
	return "no rule allows it; " + strings.Join(parts, "; ")
}

func describeRules(rules []api.SandboxCredentialRule) string {
	var out []string
	for i, r := range rules {
		if i == 4 {
			out = append(out, fmt.Sprintf("and %d more", len(rules)-i))
			break
		}
		methods, paths := "any method", "any path"
		if len(r.Methods) > 0 {
			methods = strings.Join(r.Methods, "|")
		}
		if len(r.Paths) > 0 {
			paths = strings.Join(r.Paths, "|")
		}
		s := methods + " " + paths
		if len(r.Query) > 0 {
			s += " with set query parameters"
		}
		if len(r.Headers) > 0 {
			s += " with set headers"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// writeNotAllowed answers a refused request with a 403 problem that names
// what was asked and what the rules allow, never a value or a query.
func writeNotAllowed(w http.ResponseWriter, r *http.Request, host, why string) {
	path := r.URL.EscapedPath()
	if len(path) > api.SandboxCredentialRulePathMaxBytes {
		path = path[:api.SandboxCredentialRulePathMaxBytes] + "..."
	}
	body, _ := json.Marshal(map[string]any{
		"type": "about:blank", "title": "Request not allowed by the sandbox's request rules", "status": http.StatusForbidden,
		"code":     CodeRequestNotAllowed,
		"detail":   fmt.Sprintf("Gregale did not send %s https://%s%s: %s", r.Method, host, path, why),
		"docs_url": api.SandboxCredentialsDocsURL,
	})
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write(append(body, '\n'))
}

// requestSegments are the decoded segments of u's path. ok is false for a
// path a server could read as another one: empty or dot segments,
// backslashes, control characters, or an escape left after decoding.
func requestSegments(u *url.URL) (segs []string, encodedSlash, ok bool) {
	p := u.EscapedPath()
	if !strings.HasPrefix(p, "/") {
		return nil, false, false
	}
	parts := strings.Split(p[1:], "/")
	for i, raw := range parts {
		s, err := url.PathUnescape(raw)
		if err != nil || s == "" && i != len(parts)-1 {
			return nil, false, false
		}
		for _, piece := range strings.Split(s, "/") {
			// Tomcat and others drop ;parameters before resolving dots.
			name, _, _ := strings.Cut(piece, ";")
			if name == "." || name == ".." {
				return nil, false, false
			}
		}
		if strings.Contains(s, "/") {
			encodedSlash = true
		}
		for j := range len(s) {
			if s[j] < 0x20 || s[j] == 0x7f || s[j] == '\\' || s[j] == '%' && j+2 < len(s) && isHex(s[j+1]) && isHex(s[j+2]) {
				return nil, false, false
			}
		}
		segs = append(segs, s)
	}
	return segs, encodedSlash, true
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func anyRule(rules []api.SandboxCredentialRule, req *http.Request, sent http.Header, segs []string) bool {
	return slices.ContainsFunc(rules, func(r api.SandboxCredentialRule) bool {
		if len(r.Methods) > 0 && !slices.Contains(r.Methods, req.Method) {
			return false
		}
		if len(r.Paths) > 0 && !slices.ContainsFunc(r.Paths, func(p string) bool { return pathMatches(p, segs, false) }) {
			return false
		}
		return queryMatches(r.Query, req.URL.RawQuery) && headersMatch(r.Headers, sent)
	})
}

// forwardMatches errs toward the customer's service: a method in another
// case, or a path that differs from the rule's only in case, a trailing slash
// or ;parameters, is the same request to many servers, so it is forwarded.
// Forward rules hold methods and paths only.
func forwardMatches(rules []api.SandboxCredentialRule, method string, segs []string) bool {
	loose := looseSegments(segs)
	return slices.ContainsFunc(rules, func(r api.SandboxCredentialRule) bool {
		if len(r.Methods) > 0 && !slices.ContainsFunc(r.Methods, func(m string) bool { return strings.EqualFold(m, method) }) {
			return false
		}
		return len(r.Paths) == 0 || slices.ContainsFunc(r.Paths, func(p string) bool {
			return pathMatches(p, segs, true) || loosePathMatches(p, loose)
		})
	})
}

// looseSegments drops each segment's ;parameters and the segments left empty.
func looseSegments(segs []string) []string {
	var out []string
	for _, s := range segs {
		if s, _, _ = strings.Cut(s, ";"); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// loosePathMatches is pathMatches for segs from looseSegments, in any case.
func loosePathMatches(pattern string, segs []string) bool {
	var want []string
	for _, w := range strings.Split(pattern, "/") {
		lit, err := url.PathUnescape(w)
		if err != nil {
			return false
		}
		want = append(want, lit)
	}
	want = looseSegments(want)
	for i, w := range want {
		if w == "**" {
			return true
		}
		if i >= len(segs) || w != "*" && !strings.EqualFold(w, segs[i]) {
			return false
		}
	}
	return len(segs) == len(want)
}

// pathMatches: * is one non-empty segment and a final ** the rest, none
// included. A wildcard matches a segment holding an encoded slash only for a
// forward, which errs toward the customer's service.
func pathMatches(pattern string, segs []string, forward bool) bool {
	wild := func(s string) bool { return forward || !strings.Contains(s, "/") }
	want := strings.Split(strings.TrimPrefix(pattern, "/"), "/")
	for i, w := range want {
		if w == "**" {
			return i <= len(segs) && !slices.ContainsFunc(segs[i:], func(s string) bool { return !wild(s) })
		}
		if i >= len(segs) {
			return false
		}
		if w == "*" {
			if segs[i] == "" || !wild(segs[i]) {
				return false
			}
			continue
		}
		if lit, err := url.PathUnescape(w); err != nil || lit != segs[i] {
			return false
		}
	}
	return len(segs) == len(want)
}

// queryMatches: every named parameter is sent, and each time with its value.
func queryMatches(want map[string]string, raw string) bool {
	if len(want) == 0 {
		return true
	}
	q, err := url.ParseQuery(raw)
	if err != nil {
		return false
	}
	for k, v := range want {
		got := q[k]
		if len(got) == 0 || slices.ContainsFunc(got, func(g string) bool { return g != v }) {
			return false
		}
	}
	return true
}

// headersMatch: every named header is sent, and each time with its value,
// under a name some servers read as the same one too.
func headersMatch(want map[string]string, h http.Header) bool {
	for k, v := range want {
		if len(h.Values(k)) == 0 {
			return false
		}
		for name, got := range h {
			if headerNamed(name, k) && slices.ContainsFunc(got, func(g string) bool { return g != v }) {
				return false
			}
		}
	}
	return true
}

// headerNamed compares header names as CGI, WSGI and Rack servers do, which
// read _ and - alike.
func headerNamed(a, b string) bool { return strings.EqualFold(dashed(a), dashed(b)) }

func dashed(name string) string { return strings.ReplaceAll(name, "_", "-") }

// unsentHeaders are those httputil.ReverseProxy removes from every request it
// rewrites, besides the ones Connection names.
var unsentHeaders = []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer",
	"Transfer-Encoding", "Upgrade", "Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"}

// sentHeaders are the headers of h that reach the host, so a rule cannot be
// met by one the proxy drops.
func sentHeaders(h http.Header) http.Header {
	out := h.Clone()
	for _, v := range h.Values("Connection") {
		for name := range strings.SplitSeq(v, ",") {
			out.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range unsentHeaders {
		out.Del(name)
	}
	return out
}

// carriesPlaceholder reports whether req holds ph in its query or a header,
// inside a Basic Authorization too.
func carriesPlaceholder(req *http.Request, ph string) bool {
	if strings.Contains(req.URL.RawQuery, ph) {
		return true
	}
	for name, vals := range req.Header {
		for _, v := range vals {
			if strings.Contains(v, ph) {
				return true
			}
			if name == "Authorization" {
				if _, n := swapAuthorization(v, ph, ""); n > 0 {
					return true
				}
			}
		}
	}
	return false
}
