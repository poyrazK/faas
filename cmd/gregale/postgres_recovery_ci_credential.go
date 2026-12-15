package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const postgresRecoveryCICredentialPath = "/mcp/recovery-handoff-credentials"

var recoveryCICredentialToken = regexp.MustCompile(`^gmcp_at_[a-zA-Z0-9_-]+$`)

type postgresRecoveryCICredentialReceipt struct {
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type postgresRecoveryCICredentialFile struct {
	SchemaVersion int                           `json:"schema_version"`
	Endpoint      string                        `json:"mcp_url"`
	Record        postgresRecoveryReleaseRecord `json:"release_record"`
	postgresRecoveryCICredentialReceipt
}

type postgresRecoveryCILiveSource struct {
	endpoint       string
	tokenEnv       string
	credentialFile string
}

type postgresRecoveryCILiveAuth struct {
	endpoint  string
	token     string
	expiresAt time.Time
}

func resolvePostgresRecoveryCILiveSource(fs *flag.FlagSet, endpoint, tokenEnv, credentialFile string) (postgresRecoveryCILiveSource, error) {
	if flagWasSet(fs, "credential-file") {
		if credentialFile == "" || flagWasSet(fs, "token-env") {
			return postgresRecoveryCILiveSource{}, postgresRecoveryCICredentialProblem(http.StatusBadRequest,
				"invalid_recovery_ci_credential_source", "Provide a credential file with --credential-file, or select an environment variable with --token-env.")
		}
		if !flagWasSet(fs, "mcp-url") {
			endpoint = ""
		}
	}
	return postgresRecoveryCILiveSource{endpoint: endpoint, tokenEnv: tokenEnv, credentialFile: credentialFile}, nil
}

func (s postgresRecoveryCILiveSource) authenticate(record postgresRecoveryReleaseRecord) (postgresRecoveryCILiveAuth, *api.APIError) {
	if s.credentialFile != "" {
		return readPostgresRecoveryCICredentialFile(s.credentialFile, s.endpoint, record)
	}
	mcpURL, err := postgresRecoveryCIEndpoint(s.endpoint)
	if err != nil {
		return postgresRecoveryCILiveAuth{}, postgresRecoveryCICredentialProblem(http.StatusBadRequest,
			"invalid_recovery_ci_mcp_url", "Set --mcp-url to the issuing management MCP endpoint over HTTPS.")
	}
	token, err := postgresRecoveryCIToken(s.tokenEnv)
	if err != nil {
		return postgresRecoveryCILiveAuth{}, postgresRecoveryCICredentialProblem(http.StatusUnauthorized,
			"recovery_ci_oauth_required", "Set the MCP access token in the environment or use --credential-file.")
	}
	return postgresRecoveryCILiveAuth{endpoint: mcpURL.String(), token: token}, nil
}

func readPostgresRecoveryCICredentialFile(path, endpoint string, record postgresRecoveryReleaseRecord) (postgresRecoveryCILiveAuth, *api.APIError) {
	var empty postgresRecoveryCILiveAuth
	invalid := postgresRecoveryCICredentialProblem(http.StatusBadRequest, "invalid_recovery_ci_credential_file",
		"Provide a recovery credential file created by gregale postgres recovery ci create.")
	file, err := openCustomerFile(path)
	if err != nil {
		return empty, invalid
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return empty, invalid
	}
	if info.Mode().Perm()&0077 != 0 {
		return empty, postgresRecoveryCICredentialProblem(http.StatusBadRequest, "recovery_ci_credential_file_permissions",
			"Set the credential file to owner-only permissions.")
	}
	data, err := readHostingSetupHandle(file, postgresRecoveryCIBodyLimit)
	var credential postgresRecoveryCICredentialFile
	if err != nil || json.Unmarshal([]byte(data), &credential) != nil || credential.SchemaVersion != 1 ||
		!credential.valid() || !validPostgresRecoveryCIRecord(credential.Record) || credential.Endpoint == "" {
		return empty, invalid
	}
	mcpURL, err := postgresRecoveryCIEndpoint(credential.Endpoint)
	if err != nil {
		return empty, invalid
	}
	if credential.Record != record {
		return empty, postgresRecoveryCICredentialProblem(http.StatusBadRequest, "recovery_scope_mismatch",
			"Use the exact saved release record for this credential, or issue a credential for the requested record.")
	}
	if endpoint != "" && endpoint != mcpURL.String() {
		return empty, postgresRecoveryCICredentialProblem(http.StatusBadRequest, "recovery_ci_credential_endpoint_mismatch",
			"Use the management MCP endpoint saved in the credential file.")
	}
	return postgresRecoveryCILiveAuth{endpoint: mcpURL.String(), token: credential.AccessToken, expiresAt: credential.ExpiresAt}, nil
}

func (a postgresRecoveryCILiveAuth) expired(now time.Time) bool {
	return !a.expiresAt.IsZero() && !a.expiresAt.After(now)
}

func cmdPostgresRecoveryCIIssueCredential(args []string) int {
	fs := newFlagSet("postgres recovery-ci issue-credential", flag.ContinueOnError)
	recordPath := fs.String("record", "", "saved version 1 PostgreSQL recovery release record JSON")
	output := fs.String("out", "", "new owner-only recovery credential file")
	endpoint := fs.String("mcp-url", os.Getenv("GREG_MCP_URL"), "management MCP endpoint (defaults to GREG_MCP_URL or the active profile)")
	tokenEnv := fs.String("token-env", "GREG_MCP_ACCESS_TOKEN", "environment variable holding the original MCP OAuth access token")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	const title = "Issue recovery handoff credential"
	if fs.NArg() != 0 || *recordPath == "" || *output == "" {
		return printErr(title, postgresRecoveryCICredentialProblem(http.StatusBadRequest, "invalid_recovery_ci_credential_arguments",
			"Provide --record and a new credential path with --out."))
	}
	record, err := readPostgresRecoveryCIRecord(*recordPath)
	if err != nil {
		return printErr(title, err)
	}
	if _, err := os.Lstat(*output); !errors.Is(err, os.ErrNotExist) {
		return printErr(title, postgresRecoveryCICredentialProblem(http.StatusConflict, "recovery_ci_credential_output_unavailable",
			"Choose a new path in a writable directory for the credential."))
	}
	mcpURL, err := postgresRecoveryCIEndpoint(*endpoint)
	if err != nil {
		return printErr(title, err)
	}
	token, err := postgresRecoveryCIToken(*tokenEnv)
	if err != nil {
		return printErr(title, err)
	}
	receipt, err := requestPostgresRecoveryCICredential(mcpURL, token, record)
	if err != nil {
		return printErr(title, err)
	}
	credential := postgresRecoveryCICredentialFile{
		SchemaVersion: 1, Endpoint: mcpURL.String(), Record: record, postgresRecoveryCICredentialReceipt: receipt,
	}
	if err := writeNewPrivateJSONFile(*output, credential); err != nil {
		return printErr(title, postgresRecoveryCICredentialProblem(http.StatusBadRequest, "recovery_ci_credential_output_unavailable",
			"Could not publish the credential file. Choose a new path in a writable directory."))
	}
	result := struct {
		SchemaVersion int       `json:"schema_version"`
		Path          string    `json:"path"`
		ExpiresAt     time.Time `json:"expires_at"`
	}{SchemaVersion: 1, Path: *output, ExpiresAt: receipt.ExpiresAt.UTC()}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	_, _ = fmt.Fprintf(osStdout, "Recovery credential saved to %s\nExpires at %s\n", result.Path, result.ExpiresAt.Format(time.RFC3339))
	return 0
}

func requestPostgresRecoveryCICredential(endpoint *url.URL, token string, record postgresRecoveryReleaseRecord) (postgresRecoveryCICredentialReceipt, error) {
	var receipt postgresRecoveryCICredentialReceipt
	body, err := json.Marshal(record)
	if err != nil {
		return receipt, err
	}
	target := *endpoint
	target.Path = postgresRecoveryCICredentialPath
	res, err := doPostgresRecoveryCIRequest(&target, token, http.MethodPost, body)
	if err != nil {
		return receipt, postgresRecoveryCICredentialBridgeProblem(http.StatusBadGateway, "")
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, postgresRecoveryCIBodyLimit+1))
	if res.StatusCode != http.StatusCreated {
		var problem struct {
			Code string `json:"error"`
		}
		if err == nil && len(data) <= postgresRecoveryCIBodyLimit {
			_ = json.Unmarshal(data, &problem)
		}
		return receipt, postgresRecoveryCICredentialBridgeProblem(res.StatusCode, problem.Code)
	}
	if err != nil || len(data) > postgresRecoveryCIBodyLimit || json.Unmarshal(data, &receipt) != nil ||
		!receipt.valid() || !receipt.ExpiresAt.After(time.Now()) || receipt.AccessToken == token {
		return postgresRecoveryCICredentialReceipt{}, postgresRecoveryCICredentialProblem(http.StatusBadGateway,
			"invalid_recovery_ci_credential_response", "The management MCP bridge did not return a valid new recovery credential.")
	}
	return receipt, nil
}

func (r postgresRecoveryCICredentialReceipt) valid() bool {
	return r.TokenType == "Bearer" && !r.ExpiresAt.IsZero() && recoveryCICredentialToken.MatchString(r.AccessToken)
}

func postgresRecoveryCICredentialBridgeProblem(status int, code string) *api.APIError {
	switch status {
	case http.StatusUnauthorized:
		return postgresRecoveryCICredentialProblem(status, "invalid_token", "Authorize the original MCP OAuth connection again.")
	case http.StatusNotFound:
		return postgresRecoveryCICredentialProblem(status, "recovery_ci_credential_endpoint_unavailable",
			"Use a management MCP bridge that supports scoped recovery credentials.")
	}
	switch code {
	case "invalid_release_record", "recovery_scope_mismatch", "promotion_destination_mismatch":
		return postgresRecoveryCICredentialProblem(status, code, "Use the saved release record for the exact linked recovery and destination.")
	case "invalid_plan", "recovery_handoff_window_closed":
		return postgresRecoveryCICredentialProblem(status, code, "Use the original OAuth connection and an active promotion plan.")
	case "mcp_busy", "recovery_handoff_credential_capacity", "recovery_handoff_request_failed":
		return postgresRecoveryCICredentialProblem(status, code, "Retry while the original promotion plan and authorization are active.")
	default:
		return postgresRecoveryCICredentialProblem(http.StatusBadGateway, "recovery_ci_credential_request_failed",
			"Check the issuing management MCP endpoint and connection, then try again.")
	}
}

func postgresRecoveryCICredentialProblem(status int, code, detail string) *api.APIError {
	return &api.APIError{Problem: api.Problem{Status: status, Code: code, Title: "Recovery handoff credential", Detail: detail}}
}
