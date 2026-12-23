package apidserver

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// The purpose prefix is part of the stored hash. Changing read to write or CLI
// changes the lookup identity, so neither browser nor exchange can widen a code.
var errBrowserAuthInput = errors.New("invalid browser authorization request")

// errBrowserAuthScopes refuses an MCP code request whose scopes are not
// MCPCodeScopes, each once. Its problem detail names the grantable scopes,
// which an apid before ADR-20261208082038 amendment 2 never says, so the
// hosted bridge can tell that apid's refusal of sandboxes:write apart.
var errBrowserAuthScopes = fmt.Errorf("%w: scopes", errBrowserAuthInput)

// browserAuthScopesDetail is errBrowserAuthScopes' problem detail.
const browserAuthScopesDetail = "scopes must each be a grantable MCP scope, listed once"

// mintBrowserAuthCode mints the code the request asks for; device reports a
// CLI login code to bind to a device code (H67). deviceCodes says whether the
// store can bind one. Only a device-bound login code is short: a person types
// it, and it is exchanged only with the device code. A CLI that predates device
// codes exchanges by the code alone, so it gets a 64-bit code.
//
// loopbackPort is the request's LoopbackPort for a device-bound login code,
// else 0 (ADR-20261111170000). challenge is the decoded CodeChallenge of a
// device-bound login code, else nil (account audit F10-3).
func mintBrowserAuthCode(r *http.Request, deviceCodes bool) (code string, hash []byte, device bool, loopbackPort int, challenge []byte, err error) {
	var input api.CliAuthCodeRequest
	if r.ContentLength != 0 && r.Body != http.NoBody {
		if err := decodeJSON(r, &input); err != nil {
			return "", nil, false, 0, nil, errBrowserAuthInput
		}
	}
	if input.LoopbackPort != 0 && (!input.Device || !validLoopbackPort(input.LoopbackPort)) {
		return "", nil, false, 0, nil, errBrowserAuthInput
	}
	if input.CodeChallenge != "" {
		if challenge = decodeCliAuthSecret(input.CodeChallenge); challenge == nil || !input.Device {
			return "", nil, false, 0, nil, errBrowserAuthInput
		}
	}
	if input.Purpose == "" && len(input.Scopes) == 0 {
		if input.Device && deviceCodes {
			code, hash, err := mintCliAuthCodeRaw()
			return code, hash, true, input.LoopbackPort, challenge, err
		}
		code, hash, err := mintCodeOnlyCliAuthCode()
		return code, hash, false, 0, nil, err
	}
	if input.Device {
		return "", nil, false, 0, nil, errBrowserAuthInput
	}
	code, hash, err = mintMCPAuthCode(input)
	return code, hash, false, 0, nil, err
}

// validLoopbackPort reports whether port can carry a one-click login
// callback: an unprivileged TCP port.
func validLoopbackPort(port int) bool {
	return port >= 1024 && port <= 65535
}

func mintMCPAuthCode(input api.CliAuthCodeRequest) (string, []byte, error) {
	prefix := "MCPR"
	switch input.Purpose {
	case api.CliAuthPurposeMCPRead:
	case api.CliAuthPurposeMCPWrite:
		prefix = "MCPW"
	case api.CliAuthPurposeMCP:
		bits, ok := mcpScopeBits(input.Scopes)
		if !ok {
			return "", nil, errBrowserAuthScopes
		}
		// One hex digit names the scope set (ADR-20261026195952).
		prefix = "MCP" + strings.ToUpper(strconv.FormatUint(uint64(bits), 16))
		switch {
		case bits > 0xff:
			// Bit 8 and up (ADR-20261208082038 amendment 2) take three
			// digits; shorter codes keep their permissions and hash.
			prefix = "MC3" + strings.ToUpper(fmt.Sprintf("%03x", bits))
		case bits > 15:
			// Old one-digit codes retain their original permissions and hash.
			prefix = "MC2" + strings.ToUpper(fmt.Sprintf("%02x", bits))
		}
	default:
		return "", nil, errBrowserAuthInput
	}
	if input.Purpose != api.CliAuthPurposeMCP && len(input.Scopes) != 0 {
		return "", nil, errBrowserAuthInput
	}
	entropy := make([]byte, 32)
	if _, err := rand.Read(entropy); err != nil {
		return "", nil, err
	}
	return prefix + "-" + hex.EncodeToString(entropy), api.HashToken(append([]byte(prefix+":"), entropy...)), nil
}

// mcpScopeBits maps a requested scope set to the bits of the code's scope
// digit; every scope must be grantable and appear once.
func mcpScopeBits(scopes []string) (uint16, bool) {
	var bits uint16
	for _, scope := range scopes {
		i := slices.Index(api.MCPCodeScopes, scope)
		if i < 0 || bits&(1<<i) != 0 {
			return 0, false
		}
		bits |= 1 << i
	}
	return bits, true
}

func isMCPAuthCode(raw string) bool {
	normalized := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(raw), "-", ""))
	if len(normalized) == 69 && strings.HasPrefix(normalized, "MC2") {
		bits, err := strconv.ParseUint(normalized[3:5], 16, 8)
		return err == nil && bits > 15 && bits < 1<<len(api.MCPCodeScopes)
	}
	if len(normalized) == 70 && strings.HasPrefix(normalized, "MC3") {
		bits, err := strconv.ParseUint(normalized[3:6], 16, 16)
		return err == nil && bits > 0xff && bits < 1<<len(api.MCPCodeScopes)
	}
	return len(normalized) == 68 && strings.HasPrefix(normalized, "MCP") && strings.ContainsRune("RW0123456789ABCDEF", rune(normalized[3]))
}

// mcpCodeScopes are the scopes a valid MCP code's purpose digit grants,
// approvals:connect included; the key never carries that one
// (withoutConnectApproval).
func mcpCodeScopes(raw string) []string {
	raw = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(raw), "-", ""))
	scopes := []string{api.ScopeAppsRead}
	switch digit := raw[3]; digit {
	case 'R':
	case 'W':
		scopes = append(scopes, api.ScopeDeployWrite)
	default:
		bits, _ := strconv.ParseUint(string(digit), 16, 8)
		switch {
		case strings.HasPrefix(raw, "MC2"):
			bits, _ = strconv.ParseUint(raw[3:5], 16, 8)
		case strings.HasPrefix(raw, "MC3"):
			bits, _ = strconv.ParseUint(raw[3:6], 16, 16)
		}
		for i, scope := range api.MCPCodeScopes {
			if bits&(1<<i) == 0 {
				continue
			}
			scopes = append(scopes, scope)
			if scope == api.ScopeManagedPostgresManage {
				scopes = append(scopes, api.ScopeManagedPostgresRead)
			}
		}
	}
	return scopes
}

// cliLoginKeyLabel marks the key `gregale login` mints.
const cliLoginKeyLabel = api.CLILoginKeyLabel

func browserAuthCredential(raw string) (string, []string, time.Duration) {
	if !isMCPAuthCode(raw) {
		return cliLoginKeyLabel, api.ScopesAdminOnly, cliAuthKeyTTL
	}
	// The key slides while used (ADR-20261028205920; TouchKeyLastUsed).
	return api.MCPLoginKeyLabel, mcpCodeScopes(raw), api.MCPLoginKeyIdle
}

// mcpCapabilities describes, for the consent page, what an MCP code grants
// beyond inspection.
func mcpCapabilities(raw string) []string {
	described := map[string]string{
		api.ScopeGithubManage:          "manage GitHub repository bindings and deployment policies",
		api.ScopeDeployWrite:           "deploy, promote, roll back, restart and scale apps, and add, change or remove custom domains and crons",
		api.ScopeSecretsRequest:        "ask you to enter secrets on a Gregale page; it never sees their values",
		api.ScopeStorageManage:         "create object storage buckets and bind them to apps",
		api.ScopeManagedPostgresManage: "create managed PostgreSQL databases and bind them to apps (billed)",
		api.ScopeEnvWrite:              "change non-secret environment variables and restore configuration revisions",
		api.ScopeUsageRead:             "read usage and billing cost summaries",
		api.ScopeDataRead:              "read your app data: rows of managed PostgreSQL databases (read-only SQL), queued and dead-lettered message bodies, workflow inputs and outputs, object contents, and client IPs and user agents in edge events; with write access, it may also ask to change rows through a Data API, and you approve each change",
		api.ScopeConnectApproval:       "deploy, promote, roll back, restart and undo its changes in production without asking you again each time; each one is recorded in your audit log",
		api.ScopeSandboxesWrite:        "start sandboxes, computers that run code and reach the internet, billed by use",
	}
	var out []string
	for _, scope := range mcpCodeScopes(raw) {
		if text, ok := described[scope]; ok {
			out = append(out, text)
		}
	}
	return out
}

// withoutConnectApproval drops approvals:connect from a sign-in's scopes and
// reports whether it was there: the exchange records it as a grant, never
// as a key scope (ADR-20261127160000).
func withoutConnectApproval(scopes []string) ([]string, bool) {
	i := slices.Index(scopes, api.ScopeConnectApproval)
	if i < 0 {
		return scopes, false
	}
	return slices.Delete(slices.Clone(scopes), i, i+1), true
}

// Preserve the existing CLI audit contract while distinguishing MCP consent.
func browserAuthAuditMethod(raw string) string {
	if isMCPAuthCode(raw) {
		return "mcp-login"
	}
	return "cli_code"
}
