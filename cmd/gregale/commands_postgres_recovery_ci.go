package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/hosting"
)

const postgresRecoveryCIBindingPath = "/mcp/recovery-handoff-oidc-bindings"
const postgresRecoveryCIBodyLimit = 8 << 10

type postgresRecoveryCIBindingRequest struct {
	Record postgresRecoveryReleaseRecord `json:"release_record"`
	GitHub api.HostingOIDCTrustRules     `json:"github"`
}

type postgresRecoveryCIBindingReceipt struct {
	BindingID string    `json:"binding_id"`
	Audience  string    `json:"audience"`
	ExpiresAt time.Time `json:"expires_at"`
}

type postgresRecoveryCIBindingResult struct {
	SchemaVersion int `json:"schema_version"`
	postgresRecoveryCIBindingReceipt
	GitHub       api.HostingOIDCTrustRules `json:"github"`
	Permissions  map[string]string         `json:"permissions"`
	ActionInputs map[string]string         `json:"action_inputs"`
}

func cmdPostgresRecoveryCI(args []string) int {
	if len(args) != 0 {
		switch args[0] {
		case "bind":
			return cmdPostgresRecoveryCIBind(args[1:])
		case "issue-credential":
			return cmdPostgresRecoveryCIIssueCredential(args[1:])
		case "preflight":
			return cmdPostgresRecoveryCIPreflight(args[1:])
		case "dispatch":
			return cmdPostgresRecoveryCIDispatch(args[1:])
		case "check":
			return cmdPostgresRecoveryCICheck(args[1:])
		case "report":
			return cmdPostgresRecoveryCIReport(args[1:])
		case "status", "revoke":
			return cmdPostgresRecoveryCILifecycle(args[0], args[1:])
		}
	}
	PrintUsage(osStderr, "usage: gregale postgres recovery ci <bind|create|status|revoke|plan|run|check|report>", "postgres")
	return 1
}

func cmdPostgresRecoveryCIBind(args []string) int {
	fs := newFlagSet("postgres recovery-ci bind", flag.ContinueOnError)
	recordPath := fs.String("record", "", "saved version 1 PostgreSQL recovery release record JSON")
	project := fs.String("project", "", "project slug from the original promotion plan")
	repo := fs.String("repository", "", "GitHub repository as OWNER/REPO")
	workflow := fs.String("workflow", "", "workflow filename under .github/workflows")
	ref := fs.String("ref", "", "exact GitHub branch ref such as refs/heads/main")
	event := fs.String("event", "", "GitHub event (push, workflow_dispatch, or schedule)")
	environment := fs.String("github-environment", "", "require this GitHub Actions environment")
	ownerID := fs.String("repository-owner-id", "", "GitHub owner ID, supplied with --repository-id to skip lookup")
	repoID := fs.String("repository-id", "", "GitHub repository ID, supplied with --repository-owner-id to skip lookup")
	endpoint := fs.String("mcp-url", os.Getenv("GREG_MCP_URL"), "management MCP endpoint (defaults to GREG_MCP_URL or the active profile)")
	tokenEnv := fs.String("token-env", "GREG_MCP_ACCESS_TOKEN", "environment variable holding the original MCP OAuth access token")
	yes := fs.Bool("yes", false, "authorize the exact recovery record and GitHub workflow")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *recordPath == "" || !api.ValidProjectSlug(*project) {
		return printPostgresRecoveryCIBindingProblem(http.StatusBadRequest, "invalid_recovery_ci_arguments", "Provide --record and the original promotion's project slug with --project.", "")
	}

	record, err := readPostgresRecoveryCIRecord(*recordPath)
	if err != nil {
		return printErr("Could not authorize recovery CI", err)
	}
	github := api.HostingOIDCTrustRules{
		Repository: *repo, Ref: *ref, EventName: *event, Environment: *environment,
		WorkflowRef:       *repo + "/.github/workflows/" + strings.TrimPrefix(*workflow, ".github/workflows/") + "@" + *ref,
		RepositoryOwnerID: *ownerID, RepositoryID: *repoID,
	}
	lookup := *ownerID == "" && *repoID == ""
	if lookup {
		// Validate the caller's inputs before querying GitHub for the real IDs.
		github.RepositoryOwnerID, github.RepositoryID = "1", "1"
	}
	if !validPostgresRecoveryCIGitHub(github) {
		return printPostgresRecoveryCIBindingProblem(http.StatusBadRequest, "invalid_recovery_oidc_binding", "Provide the exact GitHub repository, workflow, branch ref, and event. Supply both numeric IDs when skipping lookup.", "")
	}
	mcpURL, err := postgresRecoveryCIEndpoint(*endpoint)
	if err != nil {
		return printErr("Could not authorize recovery CI", err)
	}
	if !*yes && (jsonOutput || nonInteractive || !stdinIsTTY()) {
		return printPostgresRecoveryCIBindingProblem(http.StatusBadRequest, "recovery_ci_confirmation_required", "Review the exact release record and GitHub identity before authorizing CI.", "Pass --yes to confirm when running without a prompt.")
	}
	token, err := postgresRecoveryCIToken(*tokenEnv)
	if err != nil {
		return printErr("Could not authorize recovery CI", err)
	}
	if lookup {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := resolvePostgresRecoveryCIRepository(ctx, &github, *tokenEnv)
		cancel()
		if err != nil {
			return printErr("Could not resolve GitHub repository identity", err)
		}
	}
	if !*yes {
		_, _ = fmt.Fprintf(osStderr, "Management endpoint %q\nProject %s (%s)\nSchedule plan %s\nDatabase %s\nRecovery operation %s\nPromotion plan %s\nDestination environment %s\nReviewed commit %s\nGitHub repository %s (owner ID %s, repository ID %s)\nWorkflow %q\nEvent %s\n",
			mcpURL.String(), *project, record.ProjectID, record.SchedulePlanID, record.DatabaseID, record.OperationID,
			record.PromotionPlanID, record.EnvironmentID, record.ReviewedCommitSHA, github.Repository,
			github.RepositoryOwnerID, github.RepositoryID, github.WorkflowRef, github.EventName)
		if github.Environment != "" {
			_, _ = fmt.Fprintf(osStderr, "GitHub environment %q\n", github.Environment)
		}
		if code := confirmYesNo("Authorize this workflow to read the linked recovery?", "--yes", "recovery CI binding"); code != 0 {
			return code
		}
	}

	receipt, err := requestPostgresRecoveryCIBinding(mcpURL, token, postgresRecoveryCIBindingRequest{Record: record, GitHub: github})
	if err != nil {
		return printErr("Could not authorize recovery CI", err)
	}
	// The typed record drops unrelated fields from the saved file.
	releaseJSON, err := json.Marshal(record)
	if err != nil {
		return printErr("Could not encode the Action release record", err)
	}
	result := postgresRecoveryCIBindingResult{
		SchemaVersion: 1, postgresRecoveryCIBindingReceipt: receipt, GitHub: github,
		Permissions: map[string]string{"id-token": "write"},
		ActionInputs: map[string]string{
			"oidc-binding-id": receipt.BindingID, "mcp-url": mcpURL.String(),
			"project": *project, "project-id": record.ProjectID, "release-record": string(releaseJSON),
		},
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	_, err = fmt.Fprintf(osStdout, "Recovery CI binding %s expires %s\n\n# Set on the recovery job\npermissions:\n  id-token: write\n\n# Set on the Gregale PostgreSQL recovery Action step\nwith:\n  oidc-binding-id: %q\n  mcp-url: %q\n  project: %q\n  project-id: %q\n  release-record: |\n    %s\n",
		receipt.BindingID, receipt.ExpiresAt.Format(time.RFC3339), receipt.BindingID, mcpURL.String(), *project, record.ProjectID, releaseJSON)
	if err != nil {
		return printErr("Could not print the recovery CI binding", err)
	}
	return 0
}

func postgresRecoveryCIEndpoint(endpoint string) (*url.URL, error) {
	if endpoint == "" {
		endpoint = strings.TrimRight(apiBase(), "/") + "/mcp"
	}
	mcpURL, err := url.Parse(endpoint)
	if err != nil || mcpURL.Scheme != "https" || mcpURL.Hostname() == "" || mcpURL.User != nil ||
		mcpURL.Path != "/mcp" || mcpURL.RawPath != "" || mcpURL.ForceQuery || mcpURL.RawQuery != "" || strings.Contains(endpoint, "#") {
		return nil, postgresRecoveryCIBindingProblem(http.StatusBadRequest, "invalid_recovery_ci_mcp_url", "Set --mcp-url to the HTTPS management endpoint ending in /mcp, without credentials, a query, or a fragment.", "")
	}
	return mcpURL, nil
}

func postgresRecoveryCIToken(tokenEnv string) (string, error) {
	token := os.Getenv(tokenEnv)
	if !strings.HasPrefix(token, "gmcp_at_") || strings.ContainsAny(token, " \t\r\n") {
		return "", postgresRecoveryCIBindingProblem(http.StatusUnauthorized, "recovery_ci_oauth_required", "Set the original connection's MCP OAuth access token in the environment variable selected by --token-env.", "Use the connection that owns the saved promotion plan.")
	}
	return token, nil
}

func readPostgresRecoveryCIRecord(path string) (postgresRecoveryReleaseRecord, error) {
	var record postgresRecoveryReleaseRecord
	data, err := readHostingSetupFile(path, postgresRecoveryCIBodyLimit)
	if err != nil || json.Unmarshal([]byte(data), &record) != nil || !validPostgresRecoveryCIRecord(record) {
		return record, postgresRecoveryCIBindingProblem(http.StatusBadRequest, "invalid_release_record", "Provide a saved version 1 release record from gregale postgres recovery export.", "")
	}
	return record, nil
}

func validPostgresRecoveryCIGitHub(github api.HostingOIDCTrustRules) bool {
	owner, name, _ := strings.Cut(github.Repository, "/")
	return hosting.ValidHostingOIDCTrust(github) && owner != "." && owner != ".." && name != "." && name != ".."
}

func validPostgresRecoveryCIRecord(record postgresRecoveryReleaseRecord) bool {
	return record.SchemaVersion == 1 && validGitOpsPlanCommit(record.ReviewedCommitSHA) &&
		validGitOpsPlanCommitHash(record.PromotionPlanID) && validPostgresRestoreDrillRunID(record.ProjectID) &&
		validPostgresRestoreDrillRunID(record.SchedulePlanID) && validPostgresRestoreDrillRunID(record.DatabaseID) &&
		validPostgresRestoreDrillRunID(record.OperationID) && validPostgresRestoreDrillRunID(record.EnvironmentID)
}

func resolvePostgresRecoveryCIRepository(ctx context.Context, github *api.HostingOIDCTrustRules, tokenEnv string) error {
	_, err := lookupPostgresRecoveryCIRepository(ctx, github, tokenEnv)
	return err
}

func lookupPostgresRecoveryCIRepository(ctx context.Context, github *api.HostingOIDCTrustRules, tokenEnv string) (defaultBranch string, err error) {
	const hint = "Authenticate gh for github.com or provide --repository-id and --repository-owner-id when binding."
	cmd, err := postgresRecoveryCIGitHubCommand(ctx, tokenEnv, "repos/"+github.Repository)
	if err != nil {
		return "", postgresRecoveryCIBindingProblem(http.StatusBadRequest, "recovery_ci_github_cli_required", "The GitHub CLI is required to look up repository IDs.", hint)
	}
	data, err := cmd.Output()
	if err != nil {
		return "", postgresRecoveryCIBindingProblem(http.StatusBadGateway, "recovery_ci_github_lookup_failed", "Could not read the selected GitHub repository.", hint)
	}
	var metadata struct {
		ID            json.Number `json:"id"`
		FullName      string      `json:"full_name"`
		DefaultBranch string      `json:"default_branch"`
		Owner         struct {
			ID json.Number `json:"id"`
		} `json:"owner"`
	}
	if json.Unmarshal(data, &metadata) != nil || !strings.EqualFold(metadata.FullName, github.Repository) {
		return "", postgresRecoveryCIBindingProblem(http.StatusBadGateway, "recovery_ci_github_repository_mismatch", "GitHub did not return the selected repository.", "Check for a repository rename or transfer and use its current full name.")
	}
	github.WorkflowRef = metadata.FullName + strings.TrimPrefix(github.WorkflowRef, github.Repository)
	github.Repository = metadata.FullName
	github.RepositoryOwnerID, github.RepositoryID = metadata.Owner.ID.String(), metadata.ID.String()
	if !validPostgresRecoveryCIGitHub(*github) {
		return "", postgresRecoveryCIBindingProblem(http.StatusBadGateway, "recovery_ci_github_lookup_failed", "GitHub did not return valid immutable repository and owner IDs.", hint)
	}
	return metadata.DefaultBranch, nil
}

func postgresRecoveryCIGitHubCommand(ctx context.Context, tokenEnv string, args ...string) (*exec.Cmd, error) {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, gh, append([]string{"api", "--hostname", "github.com"}, args...)...)
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(key, tokenEnv)
	}), "GH_PROMPT_DISABLED=1")
	return cmd, nil
}

func readPostgresRecoveryCIGitHub(ctx context.Context, tokenEnv string, maxBytes int, args ...string) ([]byte, error) {
	var body bytes.Buffer
	if _, err := copyPostgresRecoveryCIGitHub(ctx, tokenEnv, &body, int64(maxBytes), args...); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

var (
	errPostgresCIGitHubResponseTooLarge = errors.New("GitHub response could not be read within the size limit")
	errPostgresCIGitHubTransport        = errors.New("GitHub request was interrupted in transit")
)

func copyPostgresRecoveryCIGitHub(ctx context.Context, tokenEnv string, dst io.Writer, maxBytes int64, args ...string) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := postgresRecoveryCIGitHubCommand(ctx, tokenEnv, args...)
	if err != nil {
		return 0, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	diagnostic := &cappedBuffer{limit: 4096}
	cmd.Stderr = diagnostic
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	// A gh wrapper can leave a child holding stdout open after gh is canceled.
	stopClosingStdout := context.AfterFunc(ctx, func() { _ = stdout.Close() })
	defer stopClosingStdout()
	written, readErr := io.Copy(dst, io.LimitReader(stdout, maxBytes+1))
	if readErr != nil || written > maxBytes {
		cancel()
		_ = cmd.Wait()
		if readErr != nil {
			return 0, fmt.Errorf("could not copy the bounded GitHub response: %w", readErr)
		}
		return 0, errPostgresCIGitHubResponseTooLarge
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if postgresCIGitHubTransportFailure(diagnostic.String()) {
			return 0, errors.Join(errPostgresCIGitHubTransport, err)
		}
		return 0, err
	}
	return written, nil
}

func postgresCIGitHubTransportFailure(diagnostic string) bool {
	for line := range strings.SplitSeq(diagnostic, "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "gh: ")
		if !strings.HasPrefix(line, "Get \"https://") {
			continue
		}
		_, reason, ok := strings.Cut(line, "\": ")
		if ok && (reason == "EOF" || strings.HasPrefix(reason, "dial tcp ") || strings.HasPrefix(reason, "dial tcp: ") ||
			strings.Contains(reason, "connection reset by peer") || strings.Contains(reason, "unexpected EOF") ||
			strings.Contains(reason, "i/o timeout") || strings.Contains(reason, "TLS handshake timeout") ||
			strings.Contains(reason, "Client.Timeout exceeded while awaiting headers")) {
			return true
		}
	}
	return false
}

func requestPostgresRecoveryCIBinding(endpoint *url.URL, token string, input postgresRecoveryCIBindingRequest) (postgresRecoveryCIBindingReceipt, error) {
	var binding postgresRecoveryCIBindingReceipt
	body, err := json.Marshal(input)
	if err != nil {
		return binding, err
	}
	if err := sendPostgresRecoveryCIRequest(endpoint, token, http.MethodPost, "", body, &binding); err != nil {
		return binding, err
	}
	if !validPostgresRestoreDrillRunID(binding.BindingID) || binding.Audience != "gregale:postgres-recovery:"+binding.BindingID ||
		!binding.ExpiresAt.After(time.Now()) {
		return binding, invalidPostgresRecoveryCIResponse()
	}
	return binding, nil
}

func sendPostgresRecoveryCIRequest(endpoint *url.URL, token, method, bindingID string, body []byte, result any) error {
	target := *endpoint
	target.Path = postgresRecoveryCIBindingPath
	if bindingID != "" {
		target.Path += "/" + bindingID
	}
	expected := http.StatusOK
	if method == http.MethodPost {
		expected = http.StatusCreated
	}
	res, err := doPostgresRecoveryCIRequest(&target, token, method, body)
	if err != nil {
		return postgresRecoveryCIBindingProblem(http.StatusBadGateway, "recovery_ci_binding_request_failed", "Could not complete the request to the management MCP bridge.", "Check the management MCP endpoint and your network connection.")
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, postgresRecoveryCIBodyLimit+1))
	if res.StatusCode != expected {
		var problem struct {
			Code string `json:"error"`
		}
		if err == nil && len(data) <= postgresRecoveryCIBodyLimit {
			_ = json.Unmarshal(data, &problem)
		}
		return postgresRecoveryCIBridgeProblem(res.StatusCode, problem.Code)
	}
	if err != nil || len(data) > postgresRecoveryCIBodyLimit || json.Unmarshal(data, result) != nil {
		return invalidPostgresRecoveryCIResponse()
	}
	return nil
}

func doPostgresRecoveryCIRequest(target *url.URL, token, method string, body []byte) (*http.Response, error) {
	req, err := http.NewRequest(method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return client.Do(req)
}

func invalidPostgresRecoveryCIResponse() error {
	return postgresRecoveryCIBindingProblem(http.StatusBadGateway, "invalid_recovery_ci_binding_response", "The bridge did not return a valid recovery CI binding response.", "Check the management MCP endpoint and bridge version.")
}

func postgresRecoveryCIBridgeProblem(status int, code string) error {
	switch {
	case status == http.StatusUnauthorized:
		return postgresRecoveryCIBindingProblem(status, "invalid_token", "The bridge rejected the original MCP OAuth access token.", "Renew authorization on the connection that owns the saved promotion plan.")
	case status == http.StatusNotFound && code == "recovery_oidc_binding_not_found":
		return postgresRecoveryCIBindingProblem(status, code, "The binding is unavailable on this OAuth connection.", "Check the binding ID and issuing bridge. Register a new binding if the previous binding is no longer retained.")
	case status == http.StatusNotFound:
		return postgresRecoveryCIBindingProblem(status, "recovery_ci_binding_endpoint_unavailable", "The recovery binding endpoint is unavailable.", "Use the management MCP endpoint on a bridge that supports PostgreSQL recovery OIDC bindings.")
	}
	switch code {
	case "invalid_release_record", "recovery_scope_mismatch":
		return postgresRecoveryCIBindingProblem(status, code, "The record does not identify the exact linked recovery.", "Build the release record from the reviewed promotion and admitted recovery receipt.")
	case "invalid_plan", "recovery_handoff_window_closed":
		return postgresRecoveryCIBindingProblem(status, code, "The original promotion plan or authorization window is unavailable.", "Use the original OAuth connection and an active promotion plan.")
	case "invalid_recovery_oidc_binding":
		return postgresRecoveryCIBindingProblem(status, code, "The bridge rejected the GitHub workflow identity.", "Check the repository IDs, workflow, branch, event, and optional environment.")
	case "tool_not_available", "request_access_denied":
		return postgresRecoveryCIBindingProblem(status, code, "The original connection cannot read the linked recovery.", "Check the connection's tool access and consent for the reviewed environments.")
	case "mcp_busy", "recovery_oidc_binding_capacity", "recovery_handoff_request_failed":
		return postgresRecoveryCIBindingProblem(status, code, "The bridge could not complete the recovery binding request.", "Retry while the original promotion plan and authorization are active.")
	default:
		return postgresRecoveryCIBindingProblem(http.StatusBadGateway, "recovery_ci_binding_request_failed", "The bridge did not complete the recovery binding request.", "Check the selected management MCP endpoint and try again.")
	}
}

func printPostgresRecoveryCIBindingProblem(status int, code, detail, hint string) int {
	return printErr("Could not authorize recovery CI", postgresRecoveryCIBindingProblem(status, code, detail, hint))
}

func postgresRecoveryCIBindingProblem(status int, code, detail, hint string) error {
	return &api.APIError{Problem: api.Problem{
		Status: status, Code: code, Title: "Could not authorize recovery CI", Detail: detail, Hint: hint,
	}}
}
