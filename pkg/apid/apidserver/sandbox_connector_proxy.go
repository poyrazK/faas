package apidserver

import (
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

func sandboxConnectorsOn(getenv func(string) string) bool {
	return strings.TrimSpace(getenv("FAAS_SANDBOX_CONNECTORS")) == "1"
}

// devBridgeRelayURL is bridged's loopback address.
func devBridgeRelayURL(getenv func(string) string) string {
	if v := getenv("FAAS_DEV_BRIDGE_RELAY_URL"); v != "" {
		return v
	}
	return "http://127.0.0.1:9098"
}

// proxySandboxConnector carries a connector's tunnel and a gateway's
// connections to bridged, which checks the token or ticket itself
// (ADR-20261226073706 §3).
func (s *server) proxySandboxConnector(w http.ResponseWriter, r *http.Request) {
	target, err := url.Parse(s.devBridgeURL)
	var ip net.IP
	if err == nil {
		ip = net.ParseIP(target.Hostname())
	}
	if s.sandboxAPI == nil || !s.sandboxAPI.Connectors || ip == nil || !ip.IsLoopback() || target.Scheme != "http" {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxConnectorsDisabled, "Connectors are off",
			"sandbox connectors are not on for this installation yet"))
		return
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) { p.SetURL(target) },
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxConnectorRefused, "Connector relay unavailable",
				"the connector relay is restarting; retry shortly"))
		},
	}
	proxy.ServeHTTP(w, r)
}
