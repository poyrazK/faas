package main

import (
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/hosting"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func cmdPostgresRecoveryCILifecycle(verb string, args []string) int {
	fs := newFlagSet("postgres recovery-ci "+verb, flag.ContinueOnError)
	endpoint := fs.String("mcp-url", os.Getenv("GREG_MCP_URL"), "management MCP endpoint (defaults to GREG_MCP_URL or the active profile)")
	tokenEnv := fs.String("token-env", "GREG_MCP_ACCESS_TOKEN", "environment variable holding the originating MCP OAuth access token")
	var yes bool
	revoke := verb == "revoke"
	if revoke {
		fs.BoolVar(&yes, "yes", false, "confirm revocation of the exact binding")
	}
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !validPostgresRestoreDrillRunID(fs.Arg(0)) {
		return printPostgresRecoveryCIBindingProblem(http.StatusBadRequest, "invalid_recovery_oidc_binding_id", "Provide one canonical recovery binding UUID.", "")
	}
	if revoke && !yes && (jsonOutput || nonInteractive || !stdinIsTTY()) {
		return printPostgresRecoveryCIBindingProblem(http.StatusBadRequest, "recovery_ci_confirmation_required", "Revoking the binding withdraws recovery access for its workflow.", "Pass --yes to confirm when running without a prompt.")
	}
	mcpURL, err := postgresRecoveryCIEndpoint(*endpoint)
	if err != nil {
		return printErr("Recovery CI binding", err)
	}
	token, err := postgresRecoveryCIToken(*tokenEnv)
	if err != nil {
		return printErr("Recovery CI binding", err)
	}
	id := fs.Arg(0)
	method := http.MethodGet
	if revoke {
		method = http.MethodDelete
		if !yes {
			before, err := readPostgresRecoveryCIBindingStatus(mcpURL, token, http.MethodGet, id)
			if err != nil {
				return printErr("Could not read recovery CI binding", err)
			}
			_, _ = fmt.Fprintf(osStderr, "Binding %s\nWorkflow %q\nReviewed commit %s\n", id, before.GitHub.WorkflowRef, before.ReviewedCommitSHA)
			if code := confirmYesNo("Withdraw this recovery binding and its issued credentials?", "--yes", "recovery CI binding revocation"); code != 0 {
				return code
			}
		}
	}
	status, err := readPostgresRecoveryCIBindingStatus(mcpURL, token, method, id)
	if err != nil {
		return printErr("Could not "+verb+" recovery CI binding", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(status))
	}
	_, _ = fmt.Fprintf(osStdout, "Recovery CI binding %s is %s (%s)\nWorkflow %q\nEvent %s\nReviewed commit %s\nRecovery operation %s\nExpires %s\n",
		status.BindingID, status.Status, status.Code, status.GitHub.WorkflowRef, status.GitHub.EventName, status.ReviewedCommitSHA, status.OperationID, status.ExpiresAt.Format(time.RFC3339))
	if status.GitHub.Environment != "" {
		_, _ = fmt.Fprintf(osStdout, "GitHub environment %q\n", status.GitHub.Environment)
	}
	if status.RevokedAt != nil {
		_, _ = fmt.Fprintf(osStdout, "Revoked %s\n", status.RevokedAt.Format(time.RFC3339))
	}
	_, _ = fmt.Fprintln(osStdout, status.NextStep)
	return 0
}

func readPostgresRecoveryCIBindingStatus(endpoint *url.URL, token, method, id string) (mcpmanagement.PostgresRecoveryCIBindingStatus, error) {
	var status mcpmanagement.PostgresRecoveryCIBindingStatus
	if err := sendPostgresRecoveryCIRequest(endpoint, token, method, id, nil, &status); err != nil {
		return status, err
	}
	code, next := mcpmanagement.PostgresRecoveryCIBindingDecision(status.Status)
	revoked := status.Status == mcpmanagement.PostgresRecoveryCIBindingRevoked
	if status.SchemaVersion != 1 || status.BindingID != id || status.Audience != "gregale:postgres-recovery:"+id ||
		status.ExpiresAt.IsZero() || code == "" || code != status.Code || !hosting.ValidHostingOIDCTrust(status.GitHub) ||
		!validGitOpsPlanCommit(status.ReviewedCommitSHA) || !validPostgresRestoreDrillRunID(status.OperationID) ||
		revoked != (status.RevokedAt != nil && !status.RevokedAt.IsZero()) || method == http.MethodDelete && !revoked {
		return status, invalidPostgresRecoveryCIResponse()
	}
	if status.ReleaseRecord != nil {
		record := postgresRecoveryReleaseRecord(*status.ReleaseRecord)
		if !validPostgresRecoveryCIRecord(record) || record.ReviewedCommitSHA != status.ReviewedCommitSHA || record.OperationID != status.OperationID {
			return status, invalidPostgresRecoveryCIResponse()
		}
	}
	if status.Project != "" && !api.ValidProjectSlug(status.Project) {
		return status, invalidPostgresRecoveryCIResponse()
	}
	status.NextStep = next
	return status, nil
}
