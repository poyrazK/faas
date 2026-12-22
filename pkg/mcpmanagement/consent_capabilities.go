package mcpmanagement

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
)

// consentCapabilities are the scopes a connection may add before sign-in,
// beyond inspection and writes, with what they let the agent do
// (ADR-20261026195952). Domains and crons need only write access.
var consentCapabilities = []struct{ scope, description string }{
	{api.ScopeGithubManage, "manage GitHub repository bindings and deployment policies"},
	{api.ScopeEnvWrite, "change non-secret environment variables and restore configuration revisions"},
	{api.ScopeUsageRead, "read usage and billing cost summaries"},
	{api.ScopeSecretsRequest, "ask you to enter secrets on a Gregale page; it never sees their values"},
	{api.ScopeStorageManage, "create object storage buckets and bind them to apps"},
	{api.ScopeManagedPostgresManage, "create managed PostgreSQL databases and bind them to apps (billed)"},
	{api.ScopeSandboxesWrite, "start sandboxes, computers that run code and reach the internet, billed by use"},
	{api.ScopeDataRead, "read your app data: rows of managed PostgreSQL databases (read-only SQL), queued and dead-lettered message bodies, workflow inputs and outputs, object contents, and client IPs and user agents in edge events; with write access, it may also ask to change rows through a Data API, and you approve each change"},
}

// readCapabilities may accompany a connection without deploy access.
// sandboxes:write is one: it starts sandboxes and nothing else
// (ADR-20261208082038 amendment 2).
var readCapabilities = []string{api.ScopeUsageRead, api.ScopeDataRead, api.ScopeSandboxesWrite}

// offersSandboxes reports whether a sandboxes:write capability would give
// a connection the sandbox write tools: the bridge allows writes and its
// toolsets include sandbox.
func (r *remoteServer) offersSandboxes() bool {
	_, err := connectionToolsets(ToolsetCore+","+ToolsetSandbox, r.opts.Toolsets)
	return r.opts.AllowWrites && err == nil
}

// chosenCapabilities validates the capability checkboxes: known scopes,
// once each; usage reads may also accompany a read-only connection.
func chosenCapabilities(values []string, writes bool) ([]string, error) {
	var chosen []string
	for _, value := range values {
		known := slices.ContainsFunc(consentCapabilities, func(c struct{ scope, description string }) bool { return c.scope == value })
		if !known || slices.Contains(chosen, value) {
			return nil, errors.New("unknown or repeated capability")
		}
		chosen = append(chosen, value)
		if !writes && !slices.Contains(readCapabilities, value) {
			return nil, errors.New("this capability needs write access")
		}
	}
	return chosen, nil
}

func describeCapabilities(scopes []string) []string {
	var out []string
	for _, c := range consentCapabilities {
		if slices.Contains(scopes, c.scope) {
			out = append(out, c.description)
		}
	}
	return out
}

// connectGrantPermission is how the consent page names the Connect grant
// (ADR-20261127160000 §6).
const connectGrantPermission = "Deploy, promote, roll back, restart and undo its changes in production without Gregale asking you again each time. Each one is recorded in your audit log; your organization's approval rules still apply."

// consentPermissions are the additional permissions the consent page lists:
// the capabilities, and the Connect grant when the sign-in code carried one.
func consentPermissions(capabilities []string, connectGrant bool) []string {
	out := describeCapabilities(capabilities)
	if connectGrant {
		out = append(out, connectGrantPermission)
	}
	return out
}

// grantCLI is the hosted bridge's CLI runner for one grant's credential.
func (r *remoteServer) grantCLI(accountID, token string) LocalCLI {
	if r.opts.CLIRunner == nil {
		return nil
	}
	run := r.opts.CLIRunner(token)
	if run == nil || !r.opts.Hosted {
		return run
	}
	// The bridge's few CLI slots are shared: one account's agents running
	// several commands made every other account's CLI tools wait (bug hunt
	// H101), so an account holds at most hostedCLIPerAccount of them.
	return func(ctx context.Context, args []string, stdin []byte) (LocalCLIResult, error) {
		if !r.cliAccounts.acquire(accountID) {
			return LocalCLIResult{}, invalid("cli_busy",
				"another Gregale CLI command of this account is still running on the hosted bridge; wait for it to finish, then retry")
		}
		defer r.cliAccounts.release(accountID)
		return run(ctx, args, stdin)
	}
}

// accountSlots counts CLI commands running per account.
type accountSlots struct {
	mu      sync.Mutex
	running map[string]int
}

func (s *accountSlots) acquire(accountID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running[accountID] >= hostedCLIPerAccount {
		return false
	}
	if s.running == nil {
		s.running = make(map[string]int)
	}
	s.running[accountID]++
	return true
}

func (s *accountSlots) release(accountID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running[accountID]--; s.running[accountID] <= 0 {
		delete(s.running, accountID)
	}
}
