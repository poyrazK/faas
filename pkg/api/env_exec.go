package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// EnvExecResponse is POST /v1/apps/{slug}/env/exec: the effective variables
// of one non-production scope, sealed values opened, for a child process the
// CLI starts. It is never cached (Cache-Control: no-store).
type EnvExecResponse struct {
	App   string `json:"app"`
	Scope string `json:"scope"`
	// Variables holds plain and opened sealed values; a sealed value wins
	// over a plain one of the same key, as at runtime.
	Variables map[string]string `json:"variables"`
	// SealedKeys names the keys whose value was sealed.
	SealedKeys []string `json:"sealed_keys"`
}

const (
	// CodeEnvExecProductionRefused: env exec never opens a production scope
	// or a protected project environment.
	CodeEnvExecProductionRefused = "env_exec_production_refused"
	// CodeEnvExecSessionRequired: env exec needs a person's own sign-in (a
	// browser session or `gregale login` key), not a deploy token, agent
	// connection or a key limited to an app, project or tenant.
	CodeEnvExecSessionRequired = "env_exec_session_required"
	// CodeEnvExecMFACodeRequired: a key caller must send a current
	// authenticator code in EnvExecMFACodeHeader.
	CodeEnvExecMFACodeRequired = "env_exec_mfa_code_required"
	// CodeEnvExecUnavailable: this installation has not enabled env exec.
	CodeEnvExecUnavailable = "env_exec_unavailable"
	// CodeEnvExecRateLimited: the person opened EnvExecOpensPerHour scopes
	// in the last hour.
	CodeEnvExecRateLimited = "env_exec_rate_limited"
)

// EnvExecMFACodeHeader carries the authenticator code a key caller sends
// with POST /v1/apps/{slug}/env/exec. Each code opens once.
const EnvExecMFACodeHeader = "Gregale-MFA-Code"

// ErrEnvExecMFACodeRequired asks a key caller for an authenticator code.
func ErrEnvExecMFACodeRequired() *Problem {
	return NewProblem(http.StatusForbidden, CodeEnvExecMFACodeRequired, "Authenticator code required",
		"env exec returns secret values, so every open from the CLI needs a current code from your authenticator app.").
		WithHint("Run `gregale env exec` in a terminal; it asks for the code. Set up an authenticator with `gregale account mfa enroll` first.").
		WithDocs(docsBase + "/env")
}

// ErrEnvExecProductionRefused refuses a production or protected scope.
func ErrEnvExecProductionRefused(scope string) *Problem {
	return NewProblem(http.StatusForbidden, CodeEnvExecProductionRefused, "Production values stay on the platform",
		"env exec never opens the "+scope+" environment's values: production and protected environments are refused.").
		WithHint("Run against a development or staging environment: `gregale env exec --env staging -- <command>`.").
		WithDocs(docsBase + "/env")
}

// ErrEnvExecSessionRequired refuses a non-session caller.
func ErrEnvExecSessionRequired() *Problem {
	return NewProblem(http.StatusForbidden, CodeEnvExecSessionRequired, "Sign in to open values",
		"env exec returns secret values, so it needs your own sign-in and a current authenticator code; deploy tokens, agent connections and keys limited to an app, project or tenant are refused.").
		WithHint("Run `gregale login` in a terminal, then retry.").
		WithDocs(docsBase + "/env")
}

// ErrEnvExecUnavailable answers when the installation has env exec off.
func ErrEnvExecUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeEnvExecUnavailable, "env exec is not enabled",
		"This Gregale installation has not enabled env exec.").WithDocs(docsBase + "/env")
}

// ErrEnvExecRateLimited answers after EnvExecOpensPerHour opens.
func ErrEnvExecRateLimited() *Problem {
	return NewProblem(http.StatusTooManyRequests, CodeEnvExecRateLimited, "Too many env exec opens",
		fmt.Sprintf("You opened environment values %d times in the last hour; the limit is %d per hour.", EnvExecOpensPerHour, EnvExecOpensPerHour)).
		WithLimit(EnvExecOpensPerHour, EnvExecOpensPerHour).
		WithDocs(docsBase + "/env")
}

// OpenAppEnvForExec calls POST /v1/apps/{slug}/env/exec for one scope.
// mfaCode is the caller's current authenticator code; a key caller must send
// one, and each code opens once.
func (c *Client) OpenAppEnvForExec(ctx context.Context, app, scope, mfaCode string) (EnvExecResponse, error) {
	var out EnvExecResponse
	path := c.scopeQuery("/v1/apps/"+url.PathEscape(app)+"/env/exec", scope)
	headers := http.Header{}
	if mfaCode != "" {
		headers.Set(EnvExecMFACodeHeader, mfaCode)
	}
	// No idempotency key: a replayed response would carry plaintext, and a
	// retry would replay a code the server already accepted.
	return out, c.doWithClientAndHeadersAndIdempotencyKeyPolicy(ctx, c.http, http.MethodPost, path, nil, &out, "", headers, false)
}
