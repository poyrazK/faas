package sandboxdoctor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const anthropicHost = "api.anthropic.com"

// The command selects a client already available in the guest. Arguments
// contain the probe code and a fixed public host, never user-supplied shell.
const chooseProbeClient = `
if command -v node >/dev/null 2>&1; then
  exec node -e "$1" "$3"
elif command -v python3 >/dev/null 2>&1; then
  exec python3 -c "$2" "$3"
fi
printf '%s\n' '{"status":"client_unavailable"}'
`

const anthropicNodeProbe = `
const https = require('node:https');
let finished = false;
const report = (status, httpStatus) => {
  if (finished) return;
  finished = true;
  console.log(JSON.stringify({ status, http_status: httpStatus }));
};
const req = https.request({ hostname: process.argv[1], path: '/v1/models', agent: false, rejectUnauthorized: true }, res => {
  clearTimeout(timer);
  report('reachable', res.statusCode);
  res.destroy();
});
const timer = setTimeout(() => req.destroy(Object.assign(new Error(), {code: 'ETIMEDOUT'})), 5000);
req.on('error', ({ code = '' }) => {
  clearTimeout(timer);
  if (['ENOTFOUND', 'EAI_AGAIN', 'EAI_FAIL', 'ENODATA'].includes(code)) report('dns_error');
  else if (code === 'ETIMEDOUT') report('timeout');
  else if (/TLS|SSL|CERT|SELF_SIGNED|ISSUER/.test(code)) report('tls_error');
  else report('network_error');
});
req.end();
`

const anthropicPythonProbe = `
import http.client, json, socket, ssl, sys
connection = http.client.HTTPSConnection(sys.argv[1], timeout=5, context=ssl.create_default_context())
try:
    connection.request('GET', '/v1/models')
    print(json.dumps({'status': 'reachable', 'http_status': connection.getresponse().status}))
except socket.gaierror:
    print('{"status":"dns_error"}')
except ssl.SSLError:
    print('{"status":"tls_error"}')
except TimeoutError:
    print('{"status":"timeout"}')
except (OSError, http.client.HTTPException):
    print('{"status":"network_error"}')
finally:
    connection.close()
`

func inspectAnthropic(ctx context.Context, client *api.Client, sb api.Sandbox, session Session, egress Egress) Probe {
	p := Probe{Provider: ProviderAnthropic, Host: anthropicHost}
	if session.Availability != "ready" || sb.Token == "" {
		p.Status, p.Summary, p.Next = "not_tested", "The sandbox has no ready guest to probe.", session.Next
		if p.Next == "" {
			p.Next = "Recheck the session before running the probe."
		}
		return p
	}
	if summary := deniedByPolicy(egress, p.Host); summary != "" {
		p.Status, p.Summary = "policy_denied", summary
		p.Next = "Use a web-enabled sandbox whose egress policy permits this host."
		return p
	}
	probeCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req := struct {
		Command        []string `json:"cmd"`
		TimeoutMillis  int      `json:"timeout_ms"`
		MaxOutputBytes int      `json:"max_output_bytes"`
	}{[]string{"/bin/sh", "-c", chooseProbeClient, "gregale-sandbox-doctor", anthropicNodeProbe, anthropicPythonProbe, p.Host}, 8000, 1024}
	raw, err := client.SandboxData(probeCtx, sb.ID, sb.Token, http.MethodPost, "/exec", nil, req)
	if err != nil {
		p.Status, p.Summary = "not_tested", "The sandbox command API did not return a probe result."
		p.Next = "Check that the session is still ready, then run doctor again."
		return p
	}
	return interpretAnthropicResult(p, raw)
}

func interpretAnthropicResult(p Probe, raw json.RawMessage) Probe {
	var exec api.SandboxForegroundExecResult
	var received struct {
		Status     string `json:"status"`
		HTTPStatus int    `json:"http_status"`
	}
	p.Status, p.Summary = "not_tested", "The guest did not return a usable probe result."
	p.Next = "Use a sandbox image with a shell and Node.js or Python 3."
	if err := json.Unmarshal(raw, &exec); err != nil {
		return p
	}
	if exec.TimedOut {
		p.Status, p.Summary, p.Next = "timeout", "The guest probe timed out.", "Check the sandbox's egress policy and try again."
		return p
	}
	if exec.ExitCode != 0 || exec.OutputTruncated || json.Unmarshal([]byte(exec.Stdout), &received) != nil {
		return p
	}
	switch received.Status {
	case "reachable":
		if received.HTTPStatus >= 200 && received.HTTPStatus <= 599 {
			p.Status, p.HTTPStatus = "reachable", received.HTTPStatus
			p.Summary = fmt.Sprintf("Anthropic replied over HTTPS with HTTP %d.", p.HTTPStatus)
			p.Next = "Check Claude sign-in separately if Claude Code still fails."
		}
	case "dns_error":
		p.Status, p.Summary = "dns_error", "The guest could not resolve api.anthropic.com."
		p.Next = "Check the egress policy and recorded domain denials."
	case "tls_error":
		p.Status, p.Summary = "tls_error", "The guest could not establish verified TLS with api.anthropic.com."
		p.Next = "Check the sandbox's CA certificates and egress proxy."
	case "timeout", "network_error":
		p.Status, p.Summary = received.Status, "The guest received no HTTPS response from api.anthropic.com."
		p.Next = "Check the egress policy and proxy, then try again."
	case "client_unavailable":
		p.Summary = "The guest has neither Node.js nor Python 3 for the probe."
	}
	return p
}
