package agentproxy

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Request rules (ADR-20261226014200): the proxy judges each request to a host a
// rule names, over TLS it terminates or plain HTTP.

// RequestRuleHeader names the rule that blocked a request, counted from 0 as
// in network.request_rules.
const RequestRuleHeader = "Gregale-Request-Rule"

// methodOverrideHeaders make some servers run another method than the
// request's, which a rule on methods would not see.
var methodOverrideHeaders = []string{"X-Http-Method", "X-Http-Method-Override", "X-Method-Override"}

// RulesFor reports whether a request rule names host.
func (b *Broker) RulesFor(host string) bool { return b != nil && b.rulesFor(host) }

func (b *Broker) rulesFor(host string) bool {
	for _, r := range b.rules {
		if ruleNamesHost(r, host) {
			return true
		}
	}
	return false
}

func ruleNamesHost(r api.SandboxRequestRule, host string) bool {
	for _, h := range r.Hosts {
		if brokerHostMatches(h, host) {
			return true
		}
	}
	return false
}

// blockedRequest is why a request does not go on: the rule's index, or -1
// for a path no rule can judge.
type blockedRequest struct {
	rule   int
	detail string
}

// ruleVerdict is what the deciding rule does with a request that goes on.
type ruleVerdict struct {
	headers map[string]string
	forward *forwardTarget // the customer's endpoint answers it instead
}

// judge applies the rules to req, to host: it returns what the deciding rule
// does with it, or why the request is blocked. The caller sets the
// headers after hop-by-hop ones are gone: a VM could otherwise have one
// dropped by naming it in Connection.
func (b *Broker) judge(req *http.Request, host string) (ruleVerdict, *blockedRequest) {
	if !b.rulesFor(host) {
		return ruleVerdict{}, nil
	}
	if up := req.Header.Get("Upgrade"); up != "" && !strings.EqualFold(up, "websocket") {
		// An h2c upgrade would carry further requests past the rules.
		req.Header.Del("Upgrade")
	}
	var path string
	var pathErr error
	for i, r := range b.rules {
		if !ruleNamesHost(r, host) {
			continue
		}
		if r.Path != "" && path == "" && pathErr == nil {
			path, pathErr = api.SandboxRequestPath(req.URL)
		}
		if len(r.Methods) > 0 {
			for _, h := range methodOverrideHeaders {
				req.Header.Del(h)
			}
		}
		if !r.MatchesMethod(req.Method) {
			continue
		}
		if r.Path != "" {
			if pathErr != nil {
				return ruleVerdict{}, &blockedRequest{rule: -1, detail: "the path holds an encoded slash or dot, a dot part, an empty part or a ;, which servers read " +
					"in different ways, and a request rule for this host looks at paths"}
			}
			if !r.MatchesPath(path) {
				continue
			}
		}
		if r.Action == api.SandboxRequestForward {
			return ruleVerdict{forward: b.forwards[i]}, nil
		}
		if r.Action != api.SandboxRequestAllow {
			return ruleVerdict{}, &blockedRequest{rule: i, detail: "network.request_rules[" + strconv.Itoa(i) + "] blocks this request"}
		}
		return ruleVerdict{headers: r.SetHeaders}, nil
	}
	return ruleVerdict{}, nil
}

func (b *blockedRequest) write(w http.ResponseWriter) {
	if b.rule >= 0 {
		w.Header().Set(RequestRuleHeader, strconv.Itoa(b.rule))
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(api.Problem{Type: "about:blank", Title: "Blocked by the sandbox's request rules",
		Status: http.StatusForbidden, Code: api.CodeSandboxRequestBlocked, Detail: b.detail})
}

type ruleHeadersKey struct{}

// setRuleHeaders puts the deciding rule's headers on the outgoing request.
func setRuleHeaders(out *http.Request) {
	headers, _ := out.Context().Value(ruleHeadersKey{}).(map[string]string)
	for name, value := range headers {
		out.Header.Set(name, value)
	}
}
