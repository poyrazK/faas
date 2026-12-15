package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// gregale mcp connect --ci sets up an agent that runs in GitHub Actions
// (ADR-20261109121411 §8). By default the connection is keyless
// (ADR-20261211105719): it mints an agent key nobody holds, lets the
// repository's agent workflow on one branch act as it through GitHub's OIDC
// token, and writes that workflow. --key instead stores the key as the
// repository secret GREGALE_AGENT_KEY with gh. A key is never printed or
// written to disk; gh reads it on stdin.

const (
	ciSecretName   = agentKeyEnv
	ciWorkflowPath = ".github/workflows/gregale-agent.yml"
)

// mcpConnectRunStdin runs a command with stdin; a seam for tests.
var mcpConnectRunStdin = func(stdin, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...) //nolint:gosec // fixed gh arguments
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

var ciRepoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

type mcpConnectCIOptions struct {
	Repo      string
	Scopes    []string
	Approvals *[]string
	// ScopesFlag and ApprovalsFlag are --scopes and --approvals as given,
	// "" when left out, for the sandbox hint's rerun.
	ScopesFlag, ApprovalsFlag string
	// Toolsets is the agent's MCP catalog, sent as a header; empty is core.
	Toolsets string
	Force    bool
	DryRun   bool
	URL      string
	// Key keeps the stored-secret flow; Branch is the branch a keyless
	// connection trusts (default: the repository's default branch).
	Key    bool
	Branch string
	// APIBase is the API the workflow exchanges its OIDC token at.
	APIBase string
}

type mcpConnectCIResult struct {
	Repo     string `json:"repo"`
	Secret   string `json:"secret,omitempty"`
	KeyID    string `json:"agent_key_id,omitempty"`
	Workflow string `json:"workflow"`
	// Keyless: the workflow acts as the connection through GitHub's OIDC
	// token on Branch; no secret is stored. SecretDeleted and RevokedKeys
	// report what a --force switch from a stored key removed.
	Keyless       bool     `json:"keyless"`
	Branch        string   `json:"branch,omitempty"`
	SecretDeleted bool     `json:"secret_deleted,omitempty"`
	RevokedKeys   []string `json:"revoked_keys,omitempty"`
	// WorkflowStatus is written, kept (it existed) or would_write.
	WorkflowStatus string   `json:"workflow_status"`
	DryRun         bool     `json:"dry_run,omitempty"`
	Next           []string `json:"next"`
}

func runMCPConnectCI(opts mcpConnectCIOptions) int {
	if _, err := mcpConnectLookPath("gh"); err != nil {
		return printErr("GitHub CLI not found", errors.New("--ci stores the key with gh; install it from https://cli.github.com and run gh auth login"))
	}
	if out, err := mcpConnectRun("gh", "auth", "status"); err != nil {
		return printErr("GitHub CLI not signed in", fmt.Errorf("run gh auth login, then retry: %s", oneLine(out)))
	}
	if opts.Repo == "" {
		out, err := mcpConnectRun("gh", "repo", "view", "--json", "nameWithOwner", "-q", ".nameWithOwner")
		if err != nil {
			return printErr("No repository", errors.New("name one with --repo OWNER/NAME, or run inside a clone of it"))
		}
		opts.Repo = strings.TrimSpace(out)
	}
	if !ciRepoRe.MatchString(opts.Repo) {
		return printErr("Invalid --repo", fmt.Errorf("%q is not OWNER/NAME", opts.Repo))
	}
	out, err := mcpConnectRun("gh", "secret", "list", "--repo", opts.Repo, "--json", "name")
	if err != nil {
		return printErr("Cannot read the repository's secrets", fmt.Errorf("%s needs admin access with gh: %s", opts.Repo, oneLine(out)))
	}
	hasSecret := ciSecretExists(out)
	if !opts.Key {
		return runMCPConnectCIKeyless(opts, hasSecret)
	}
	if hasSecret && !opts.Force {
		return printErr("Secret already set", fmt.Errorf("%s already has %s; pass --force to mint a new key and replace it (revoke the old key with gregale mcp connection revoke)", opts.Repo, ciSecretName))
	}
	res := mcpConnectCIResult{Repo: opts.Repo, Secret: ciSecretName, Workflow: ciWorkflowPath, DryRun: opts.DryRun}
	workflow := ciWorkflow(opts.URL, opts.Toolsets)
	exists := fileExists(ciWorkflowPath)
	switch {
	case exists && !opts.Force:
		res.WorkflowStatus = "kept"
	case opts.DryRun:
		res.WorkflowStatus = "would_write"
	}
	if opts.DryRun {
		return printMCPConnectCI(res, opts, workflow)
	}
	key, err := mintAgentKey(ciKeyLabel(opts.Repo), opts.Scopes, opts.Approvals)
	if err != nil {
		return printErr("Could not mint an agent key", err)
	}
	res.KeyID = key.ID
	if out, err := mcpConnectRunStdin(key.Plaintext, "gh", "secret", "set", ciSecretName, "--repo", opts.Repo); err != nil {
		return printErr("Could not store the key", fmt.Errorf("gh secret set failed (%s); revoke the unused key with gregale mcp connection revoke %s", oneLine(out), key.ID))
	}
	if res.WorkflowStatus == "" {
		if err := os.MkdirAll(filepath.Dir(ciWorkflowPath), 0o755); err != nil {
			return printErr("Could not write the workflow", err)
		}
		if err := writeConfigAtomic(ciWorkflowPath, []byte(workflow)); err != nil {
			return printErr("Could not write the workflow", err)
		}
		res.WorkflowStatus = "written"
	}
	return printMCPConnectCI(res, opts, workflow)
}

func ciSecretExists(listJSON string) bool {
	var secrets []struct {
		Name string `json:"name"`
	}
	if json.Unmarshal([]byte(listJSON), &secrets) != nil {
		return false
	}
	for _, s := range secrets {
		if s.Name == ciSecretName {
			return true
		}
	}
	return false
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func ciKeyLabel(repo string) string {
	label := "ci-" + strings.ReplaceAll(repo, "/", "-")
	if len(label) > 64 {
		label = label[:64]
	}
	return label
}

// mintAgentKey creates an agent key; nil approvals keeps the server's
// default: the account's, billing only unless a person changed it.
func mintAgentKey(label string, scopes []string, approvals *[]string) (api.APIKeyResponse, error) {
	client, err := authedClient()
	if err != nil {
		return api.APIKeyResponse{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	key, err := client.CreateKeyWith(ctx, api.CreateKeyRequest{Label: label, Scopes: scopes, ApprovalCategories: approvals})
	if err != nil && slices.Contains(scopes, api.ScopeSandboxesWrite) && strings.Contains(err.Error(), "unknown scope") {
		// An API from before sandbox-only keys (ADR-20261208082038): say so
		// rather than widening the key to deploy:write.
		return key, fmt.Errorf("%w; this Gregale API does not offer sandbox-only keys yet: retry after its next release, or list another toolset with sandbox to get a deploy:write key", err)
	}
	return key, err
}

// ghRepository is what a keyless connection pins of the repository.
type ghRepository struct {
	FullName      string `json:"full_name"`
	ID            int64  `json:"id"`
	OwnerID       int64  `json:"owner_id"`
	DefaultBranch string `json:"default_branch"`
}

func ghRepositoryInfo(repo string) (ghRepository, error) {
	out, err := mcpConnectRun("gh", "api", "repos/"+repo, "--jq", `{full_name: .full_name, id: .id, owner_id: .owner.id, default_branch: .default_branch}`)
	if err != nil {
		return ghRepository{}, fmt.Errorf("gh api repos/%s failed: %s", repo, oneLine(out))
	}
	var info ghRepository
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &info); err != nil || info.ID <= 0 || info.OwnerID <= 0 || info.FullName == "" {
		return ghRepository{}, fmt.Errorf("gh api repos/%s returned no repository IDs", repo)
	}
	return info, nil
}

// runMCPConnectCIKeyless sets up a keyless connection (ADR-20261211105719):
// an agent key nobody holds, trusted to the repository's agent workflow on
// one branch. --force replaces the workflow and, after the new connection
// works, deletes a stored-key secret and revokes the repository's other CI
// keys.
func runMCPConnectCIKeyless(opts mcpConnectCIOptions, hasSecret bool) int {
	if hasSecret && !opts.Force {
		return printErr("Secret already set", fmt.Errorf("%s has %s from a stored-key setup; pass --force to switch it to keyless (the secret is deleted and its key revoked), or --key to keep a stored key", opts.Repo, ciSecretName))
	}
	if fileExists(ciWorkflowPath) && !opts.Force && !opts.DryRun {
		return printErr("Workflow already exists", fmt.Errorf("%s exists; a keyless connection writes its own (it names the connection), so pass --force to replace it", ciWorkflowPath))
	}
	info, err := ghRepositoryInfo(opts.Repo)
	if err != nil {
		return printErr("Cannot read the repository", err)
	}
	trust := api.AgentGitHubActionsTrustRequest{Repository: info.FullName, RepositoryID: info.ID, RepositoryOwnerID: info.OwnerID,
		WorkflowPath: ciWorkflowPath, Branch: opts.Branch}
	if trust.Branch == "" {
		trust.Branch = info.DefaultBranch
	}
	if err := trust.Normalize(); err != nil {
		return printErr("Invalid --branch", err)
	}
	res := mcpConnectCIResult{Repo: info.FullName, Workflow: ciWorkflowPath, Keyless: true, Branch: trust.Branch, DryRun: opts.DryRun}
	if opts.DryRun {
		res.WorkflowStatus = "would_write"
		return printMCPConnectCI(res, opts, ciKeylessWorkflow(opts, "<connection id>", trust.Branch))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not signed in", err)
	}
	key, err := mintAgentKey(ciKeyLabel(info.FullName), opts.Scopes, opts.Approvals)
	if err != nil {
		return printErr("Could not mint an agent key", err)
	}
	res.KeyID = key.ID
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := client.SetAgentConnectionGitHubActions(ctx, key.ID, trust); err != nil {
		_ = client.DeleteKey(ctx, key.ID)
		var ae *api.APIError
		if errors.As(err, &ae) && (ae.Problem.Status == http.StatusNotFound || ae.Problem.Status == http.StatusMethodNotAllowed) {
			return printErr("Keyless CI unavailable", errors.New("this Gregale API does not offer keyless CI connections yet; rerun with --key to store an agent key as a repository secret"))
		}
		return printErr("Could not trust the workflow", fmt.Errorf("%w; the minted key was revoked", err))
	}
	if err := os.MkdirAll(filepath.Dir(ciWorkflowPath), 0o755); err != nil {
		return printErr("Could not write the workflow", err)
	}
	if err := writeConfigAtomic(ciWorkflowPath, []byte(ciKeylessWorkflow(opts, key.ID, trust.Branch))); err != nil {
		return printErr("Could not write the workflow", err)
	}
	res.WorkflowStatus = "written"
	if opts.Force {
		res.SecretDeleted, res.RevokedKeys = retireStoredCIKeys(ctx, client, info.FullName, key.ID, hasSecret)
	}
	return printMCPConnectCI(res, opts, "")
}

// retireStoredCIKeys removes what an earlier connect left for the repository:
// the GREGALE_AGENT_KEY secret and the repository's other active CI keys.
// Best effort: what it could not remove is left for the person to see.
func retireStoredCIKeys(ctx context.Context, client *api.Client, repo, keep string, hasSecret bool) (bool, []string) {
	deleted := false
	if hasSecret {
		_, err := mcpConnectRun("gh", "secret", "delete", ciSecretName, "--repo", repo)
		deleted = err == nil
	}
	keys, err := client.ListKeys(ctx)
	if err != nil {
		return deleted, nil
	}
	var revoked []string
	for _, k := range keys {
		if k.ID == keep || k.Label != ciKeyLabel(repo) || k.RevokedAt != "" || k.Status == "revoked" || !slices.Contains(k.Scopes, api.ScopeAgent) {
			continue
		}
		if client.DeleteKey(ctx, k.ID) == nil {
			revoked = append(revoked, k.ID)
		}
	}
	return deleted, revoked
}

// ciSandboxRerun is the --ci rerun that adds sandboxes to this setup: the
// same repository, scopes and approvals, and --force so the kept workflow
// is replaced. Explicit scopes gain sandboxes:write unless they already
// reach sandboxes.
func ciSandboxRerun(repo string, opts mcpConnectCIOptions) string {
	rerun := "--ci --repo " + repo
	if opts.Key {
		rerun += " --key"
	} else if opts.Branch != "" {
		rerun += " --branch " + opts.Branch
	}
	if opts.ScopesFlag != "" {
		scopes := opts.ScopesFlag
		if !slices.Contains(opts.Scopes, api.ScopeDeployWrite) && !slices.Contains(opts.Scopes, api.ScopeSandboxesWrite) {
			scopes += "," + api.ScopeSandboxesWrite
		}
		rerun += " --scopes " + scopes
	}
	if opts.ApprovalsFlag != "" {
		rerun += " --approvals " + opts.ApprovalsFlag
	}
	return rerun + " --force"
}

func printMCPConnectCI(res mcpConnectCIResult, opts mcpConnectCIOptions, workflow string) int {
	if res.Keyless {
		return printMCPConnectCIKeyless(res, opts, workflow)
	}
	res.Next = []string{
		"gh secret set ANTHROPIC_API_KEY --repo " + res.Repo + "   # the workflow's agent is Claude Code; swap it for yours",
		"git add " + ciWorkflowPath + " && git commit -m 'Add Gregale agent workflow' && git push",
		"gh workflow run gregale-agent.yml --repo " + res.Repo + " -f task='List my apps and their status'",
	}
	if res.WorkflowStatus == "kept" {
		res.Next[1] = ciWorkflowPath + " already exists and was kept; --force replaces it"
	}
	if hint := sandboxToolsetHint(opts.Toolsets, ciSandboxRerun(res.Repo, opts)); hint != "" {
		res.Next = append(res.Next, hint)
	}
	if jsonOutput {
		return jsonOut(writeJSON(res))
	}
	if res.DryRun {
		_, _ = fmt.Fprintf(osStdout, "Would mint an agent key (%s), store it as %s in %s, and write %s:\n\n%s\n", strings.Join(opts.Scopes, ","), ciSecretName, res.Repo, ciWorkflowPath, workflow)
		_, _ = fmt.Fprintln(osStdout, "Dry run: nothing was minted or written.")
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "Agent key %s minted and stored as %s in %s; it is not shown.\n", res.KeyID, ciSecretName, res.Repo)
	switch res.WorkflowStatus {
	case "written":
		_, _ = fmt.Fprintf(osStdout, "Wrote %s.\n", ciWorkflowPath)
	case "kept":
		_, _ = fmt.Fprintf(osStdout, "Kept the existing %s.\n", ciWorkflowPath)
	}
	_, _ = fmt.Fprintln(osStdout, "Next:")
	for _, n := range res.Next {
		_, _ = fmt.Fprintln(osStdout, "  "+n)
	}
	return 0
}

func printMCPConnectCIKeyless(res mcpConnectCIResult, opts mcpConnectCIOptions, workflow string) int {
	res.Next = []string{
		"gh secret set ANTHROPIC_API_KEY --repo " + res.Repo + "   # the workflow's agent is Claude Code; swap it for yours",
		"git add " + ciWorkflowPath + " && git commit -m 'Add Gregale agent workflow' && git push   # to " + res.Branch,
		"gh workflow run gregale-agent.yml --repo " + res.Repo + " --ref " + res.Branch + " -f task='List my apps and their status'",
	}
	if hint := sandboxToolsetHint(opts.Toolsets, ciSandboxRerun(res.Repo, opts)); hint != "" {
		res.Next = append(res.Next, hint)
	}
	if jsonOutput {
		return jsonOut(writeJSON(res))
	}
	if res.DryRun {
		_, _ = fmt.Fprintf(osStdout, "Would create a keyless agent connection (%s) that %s's %s on %s may act as, and write it:\n\n%s\n",
			strings.Join(opts.Scopes, ","), res.Repo, ciWorkflowPath, res.Branch, workflow)
		_, _ = fmt.Fprintln(osStdout, "Dry run: nothing was minted or written.")
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "Agent connection %s created; no key is stored. Runs of %s on %s in %s act as it for an hour each.\n",
		res.KeyID, ciWorkflowPath, res.Branch, res.Repo)
	_, _ = fmt.Fprintf(osStdout, "Wrote %s.\n", ciWorkflowPath)
	if res.SecretDeleted {
		_, _ = fmt.Fprintf(osStdout, "Deleted the %s secret.\n", ciSecretName)
	}
	if len(res.RevokedKeys) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Revoked the repository's earlier CI keys: %s.\n", strings.Join(res.RevokedKeys, ", "))
	}
	_, _ = fmt.Fprintln(osStdout, "Next:")
	for _, n := range res.Next {
		_, _ = fmt.Fprintln(osStdout, "  "+n)
	}
	return 0
}

// ciKeylessWorkflow is the keyless workflow (ADR-20261211105719): each run
// trades its GitHub OIDC token for an hour's token acting as the connection,
// then runs as the stored-key workflow does.
func ciKeylessWorkflow(opts mcpConnectCIOptions, connection, branch string) string {
	steps := ciWorkflowSteps(opts.URL, opts.Toolsets, "--ci --force", "the agent token")
	return strings.NewReplacer("{{API}}", strings.TrimRight(opts.APIBase, "/"), "{{CONN}}", connection, "{{BRANCH}}", branch,
		"{{URL}}", opts.URL, "{{STEPS}}", steps).Replace(`# Written by gregale mcp connect --ci. An agent works on Gregale as the agent
# connection {{CONN}}, with no stored key: each run trades its GitHub OIDC
# token for an hour's token. Gregale trusts only this workflow on {{BRANCH}},
# never a pull request's run. Requests of the kinds the connection asks
# approval for (billing changes by default) wait for a person to approve them
# in Gregale; the agent prints the review link.
name: Gregale agent

on:
  workflow_dispatch:
    inputs:
      task:
        description: What the agent should do on Gregale
        required: true

permissions:
  contents: read
  id-token: write

jobs:
  agent:
    runs-on: ubuntu-latest
    timeout-minutes: 30
    env:
      GREGALE_API: {{API}}
      GREGALE_CONNECTION: {{CONN}}
      GREGALE_MCP_URL: {{URL}}
      # Comma-separated scopes to narrow this run's token to, such as
      # sandboxes:write; empty keeps all of the connection's scopes.
      GREGALE_RUN_SCOPES: ""
    steps:
      - uses: actions/checkout@v4

      - name: Get a Gregale agent token
        run: |
          oidc=$(curl -sS -H "Authorization: Bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" \
            "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=gregale" | jq -r '.value // empty')
          body=$(jq -n --arg token "$oidc" --arg connection "$GREGALE_CONNECTION" --arg scopes "$GREGALE_RUN_SCOPES" \
            '{provider: "github", token: $token, aud: "gregale", capability: "agent", connection: $connection}
             + (if $scopes == "" then {} else {scopes: ($scopes | split(",") | map(gsub("^\\s+|\\s+$"; "")) | map(select(. != "")))} end)')
          resp=$(curl -sS -X POST "$GREGALE_API/v1/auth/oidc/exchange" -H 'Content-Type: application/json' -d "$body")
          token=$(jq -r '.bearer // empty' <<<"$resp")
          if [ -z "$token" ]; then
            echo "::error::Gregale refused this run: $(jq -r '.detail // .title // .' <<<"$resp"); run gregale mcp connect --ci --force"
            exit 1
          fi
          echo "::add-mask::$token"
          echo "GREGALE_AGENT_KEY=$token" >> "$GITHUB_ENV"
{{STEPS}}`)
}

// ciWorkflow is the GitHub Actions workflow: run on demand with a task, check
// the key opens an MCP session, then give Claude Code Gregale's tools.
func ciWorkflow(url, toolsets string) string {
	return strings.NewReplacer("{{URL}}", url, "{{STEPS}}", ciWorkflowSteps(url, toolsets, "--ci --key --force", "the agent key")).Replace(`# Written by gregale mcp connect --ci --key. An agent works on Gregale with the
# agent key in the GREGALE_AGENT_KEY secret. Requests of the kinds the key
# asks approval for (billing changes by default) wait for a person to approve
# them in Gregale; the agent prints the review link.
name: Gregale agent

on:
  workflow_dispatch:
    inputs:
      task:
        description: What the agent should do on Gregale
        required: true

permissions:
  contents: read

jobs:
  agent:
    runs-on: ubuntu-latest
    timeout-minutes: 30
    env:
      GREGALE_AGENT_KEY: ${{ secrets.GREGALE_AGENT_KEY }}
      GREGALE_MCP_URL: {{URL}}
    steps:
      - uses: actions/checkout@v4
{{STEPS}}`)
}

// ciWorkflowSteps are the steps both workflows end with: check what
// GREGALE_AGENT_KEY holds opens an MCP session (rerun is the connect command
// that fixes a refusal), then give Claude Code Gregale's tools.
func ciWorkflowSteps(url, toolsets, rerun, what string) string {
	headers := `"Authorization": "Bearer ${GREGALE_AGENT_KEY}"`
	if toolsets != "" {
		headers += `, "Gregale-MCP-Toolsets": "` + toolsets + `"`
	}
	return strings.NewReplacer("{{URL}}", url, "{{HEADERS}}", headers, "{{WHAT}}", what, "{{RERUN}}", rerun).Replace(`
      - name: Check {{WHAT}}
        run: |
          status=$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$GREGALE_MCP_URL" \
            -H "Authorization: Bearer $GREGALE_AGENT_KEY" \
            -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
            -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"gregale-ci","version":"1"}}}')
          if [ "$status" != 200 ]; then
            echo "::error::Gregale refused {{WHAT}} (HTTP $status); run gregale mcp connect {{RERUN}}"
            exit 1
          fi

      - name: Run the agent
        env:
          ANTHROPIC_API_KEY: ${{ secrets.ANTHROPIC_API_KEY }}
          TASK: ${{ inputs.task }}
        run: |
          npm install -g @anthropic-ai/claude-code
          cat > "$RUNNER_TEMP/mcp.json" <<'JSON'
          {"mcpServers": {"gregale": {"type": "http", "url": "{{URL}}",
            "headers": {{{HEADERS}}}}}}
          JSON
          claude -p "$TASK" --mcp-config "$RUNNER_TEMP/mcp.json" --allowedTools "mcp__gregale"
`)
}
