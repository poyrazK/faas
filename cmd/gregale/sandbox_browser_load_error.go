package main

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// pageLoadFailure matches the guest's answer when a navigation's page did
// not load: "could not load <url>: net::ERR_<NAME>".
var pageLoadFailure = regexp.MustCompile(`^could not load \S+: net::(ERR_[A-Z0-9_]+)`)

// transientPageLoad are Chromium's net errors a retry can get past: the
// connection broke or timed out, not the address, its certificate or its
// answer.
var transientPageLoad = map[string]bool{
	"ERR_CONNECTION_RESET": true, "ERR_CONNECTION_CLOSED": true, "ERR_CONNECTION_REFUSED": true,
	"ERR_CONNECTION_ABORTED": true, "ERR_CONNECTION_FAILED": true, "ERR_CONNECTION_TIMED_OUT": true,
	"ERR_TIMED_OUT": true, "ERR_EMPTY_RESPONSE": true, "ERR_NETWORK_CHANGED": true,
	"ERR_ADDRESS_UNREACHABLE": true, "ERR_INTERNET_DISCONNECTED": true, "ERR_HTTP2_PROTOCOL_ERROR": true,
	"ERR_QUIC_PROTOCOL_ERROR": true, "ERR_PROXY_CONNECTION_FAILED": true, "ERR_TUNNEL_CONNECTION_FAILED": true,
}

// pageLoadProblem is the problem for an action whose page did not load, or
// nil when output is another failure. The site's failure is not the
// caller's request: it is page_load_failed, retryable (502, exit 3) when
// the connection broke, and 422 (exit 1) when the address, its certificate
// or its answer is at fault, rather than invalid_request.
func pageLoadProblem(title, output string) *api.APIError {
	output = strings.TrimSpace(output)
	m := pageLoadFailure.FindStringSubmatch(output)
	if m == nil {
		return nil
	}
	retry := transientPageLoad[m[1]]
	status := http.StatusUnprocessableEntity
	hint := "The site, its address or its answer is at fault; check the URL, or open it in a browser."
	if retry {
		status = http.StatusBadGateway
		hint = "The connection to the site broke; run the action again."
	}
	return &api.APIError{Problem: api.Problem{Status: status, Code: "page_load_failed", Title: title,
		Detail: output, Hint: hint, Retryable: &retry}}
}
