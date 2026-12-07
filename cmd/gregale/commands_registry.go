// commands_registry.go — Tier D audit-gap close.
// `gregale registry <list|set|rm> --app <slug>` for per-app private
// container registry credentials (issue #461 / ADR-062).
//
// Mirrors commands_alerts.go exactly: same dispatcher shape, same flag
// conventions, same extract-validator pattern to keep each leaf under
// the 50-line handler cap (CLAUDE.md). The closed-set gate for
// --registry is a regex mirror of pkg/api/registry_auth.go:47 via the
// newly-exported api.RegistryHostRe() accessor.
//
// Auth: every route requires Bearer + MFA + ScopeRegistryCredsRead or
// ScopeRegistryCredsWrite (server-side, see handlers_registry_auth.go).
// Free-plan customers without RegistryCredentialMax > 0 get a 403
// `plan_registry_credentials_not_allowed` from the API.
//
// Output:
//   - list: --json emits the envelope (so quota_max survives); human
//     mode prints quota + one row per credential (registry, username,
//     created_at, last_used_at).
//   - set: --json emits the single AppRegistryCredentialResponse; human
//     mode prints the 4-row echo (registry/username/created/updated).
//     The plaintext password is NEVER echoed — the server seals it and
//     the response carries no password field.
//   - rm: --json emits `{"registry":"<h>","deleted":true}`; human mode
//     prints a one-line confirmation.

package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdRegistry dispatches `gregale registry <list|set|rm>` to the
// three leaves. Mirrors cmdAlerts (commands_alerts.go:40).
func cmdRegistry(args []string) int {
	parent, _ := lookupCliCommand("registry")
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale registry <list|set|rm|published> --app <slug>", "registry")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdRegistryList(args[1:])
	case "set", subAdd:
		return cmdRegistrySet(args[1:])
	case subRm:
		return cmdRegistryRm(args[1:])
	case "published":
		return cmdRegistryPublished(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown registry subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "registry", parent, args[0])
}

// cmdRegistryList implements `gregale registry list --app <slug>`
// (GET /v1/apps/{slug}/registry-credentials). The envelope includes
// quota_max + count so the human renderer can show "2/5 hosts".
func cmdRegistryList(args []string) int {
	fs := newFlagSet("registry list", flag.ContinueOnError)
	owner := registryOwnerFlags(fs)
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if owner.check() != nil {
		PrintUsage(os.Stderr, "usage: gregale registry list (--app <slug> | --project <slug>)", "registry")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := owner.list(context.Background(), client)
	if err != nil {
		return printErr("List failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	_, _ = fmt.Fprintf(osStdout, "Quota: %d/%d\n", resp.Count, resp.QuotaMax)
	if len(resp.Credentials) == 0 {
		_, _ = fmt.Fprintln(osStdout, "(no credentials)")
		return 0
	}
	for _, c := range resp.Credentials {
		last := c.LastUsedAt
		if last == "" {
			last = "-"
		}
		_, _ = fmt.Fprintf(osStdout, "%-40s  %-32s  %s  last_used=%s\n", c.Registry, c.Username, c.CreatedAt, last)
	}
	return 0
}

// cmdRegistrySet implements `gregale registry set --app <slug>
// --registry <h> --user <u> --password <p>`
// (PUT /v1/apps/{slug}/registry-credentials). The password is plaintext
// at the CLI boundary only — the SDK ships it to the API, apid seals
// it via secretbox.SealBytes, and the response carries no password
// field. Never echoed back.
func cmdRegistrySet(args []string) int {
	fs := newFlagSet("registry set", flag.ContinueOnError)
	owner := registryOwnerFlags(fs)
	registry := fs.String("registry", "", "registry host[:port] (required, lowercase DNS[:port])")
	username := fs.String("user", "", "username (required)")
	password := fs.String("password", "", "password (compatibility; visible in shell history; prefer --password-stdin)")
	passwordStdin := fs.Bool("password-stdin", false, "read password/token from stdin")
	dockerConfig := fs.String("docker-config", "", "copy the credential `docker login` stored for --registry from this Docker config.json or its directory")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	passwordFromArg := *password != ""
	if *passwordStdin && *password != "" {
		return printErr("Invalid flags", fmt.Errorf("--password and --password-stdin are mutually exclusive"))
	}
	if *dockerConfig != "" {
		if *username != "" || *password != "" || *passwordStdin {
			return printErr("Invalid flags", fmt.Errorf("--docker-config supplies the user and password; remove --user, --password and --password-stdin"))
		}
		if *registry == "" {
			return printErr("Invalid flags", fmt.Errorf("--docker-config needs --registry to choose the credential"))
		}
		cred, err := dockerConfigRegistryHostAuth(context.Background(), *dockerConfig, *registry, runDockerCredentialHelper)
		if err != nil {
			return printErr("Could not read registry credentials", err)
		}
		*username, *password = cred.Username, cred.Password
	} else if *passwordStdin {
		body, err := io.ReadAll(io.LimitReader(osStdin, int64(api.MaxRegistryPasswordBytes)+2))
		if err != nil {
			return printErr("Could not read registry password", err)
		}
		*password = strings.TrimSuffix(strings.TrimSuffix(string(body), "\n"), "\r")
		if len(*password) > api.MaxRegistryPasswordBytes {
			return printErr("Invalid --password-stdin", fmt.Errorf("password exceeds %d bytes", api.MaxRegistryPasswordBytes))
		}
	} else if *password == "" && stdinIsTTY() {
		value, err := readInteractivePassword(bufio.NewReader(osStdin), "Registry password/token: ")
		if err != nil {
			return printErr("Could not read registry password", err)
		}
		*password = value
	}
	if !validateRegistrySetFlags(owner, registry, username, password) {
		return 1
	}
	if passwordFromArg {
		PrintWarn(osStderr, "--password is visible to shell history and process inspection; prefer --password-stdin")
	}
	registryAPI, err := registryInputForAPI(*registry)
	if err != nil {
		return printErr("Invalid --registry", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := owner.set(context.Background(), client, registryAPI, *username, *password)
	if err != nil {
		return printErr("Set failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	PrintOK(osStdout, "Registry credential for %s set on %s.", resp.Registry, owner.label())
	_, _ = fmt.Fprintf(osStdout, "  username:    %s\n", resp.Username)
	_, _ = fmt.Fprintf(osStdout, "  created_at:  %s\n", resp.CreatedAt)
	_, _ = fmt.Fprintf(osStdout, "  updated_at:  %s\n", resp.UpdatedAt)
	return 0
}

// cmdRegistryRm implements `gregale registry rm --app <slug>
// --registry <h>` (DELETE /v1/apps/{slug}/registry-credentials).
// The registry query param must match the normalized form persisted
// server-side (lowercase, no scheme); the same regex gate as
// cmdRegistrySet runs locally so a typo costs zero latency.
func cmdRegistryRm(args []string) int {
	fs := newFlagSet("registry rm", flag.ContinueOnError)
	owner := registryOwnerFlags(fs)
	registry := fs.String("registry", "", "registry host[:port] (required)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if owner.check() != nil {
		PrintUsage(os.Stderr, "usage: gregale registry delete (--app <slug> | --project <slug>) --registry <h>", "registry")
		return 1
	}
	registryAPI, normErr := registryInputForAPI(*registry)
	if normErr != nil {
		return printErr("Invalid --registry", normErr)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := owner.remove(context.Background(), client, registryAPI); err != nil {
		return printErr("Could not delete registry credential", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"registry": *registry, "deleted": true}))
	}
	PrintOK(osStdout, "Registry credential for %s removed.", *registry)
	return 0
}

// validateRegistrySetFlags enforces the per-field presence + range
// gates shared by cmdRegistrySet's body. Returns true on success;
// otherwise fires printErr with the matching error and returns false.
// Extracted to keep cmdRegistrySet under the 50-line handler cap.
func validateRegistrySetFlags(owner *registryOwner, registry, username, password *string) bool {
	if owner.check() != nil || *registry == "" || *username == "" || *password == "" {
		PrintUsage(os.Stderr, "usage: gregale registry set (--app <slug> | --project <slug>) --registry <h> --user <u> [--password-stdin]   (without it, a terminal prompts for the password)", "registry")
		return false
	}
	if _, err := registryInputForAPI(*registry); err != nil {
		printErr("Invalid --registry", err)
		return false
	}
	if len(*username) > api.MaxRegistryUsernameLen {
		printErr("Invalid --user", fmt.Errorf("--user length %d exceeds %d", len(*username), api.MaxRegistryUsernameLen))
		return false
	}
	if len(*password) > api.MaxRegistryPasswordBytes {
		printErr("Invalid --password", fmt.Errorf("--password length %d exceeds %d", len(*password), api.MaxRegistryPasswordBytes))
		return false
	}
	return true
}

func registryInputForAPI(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" || u.Fragment != "" || !api.RegistryHostRe().MatchString(u.Host) {
		return "", fmt.Errorf("must be an HTTPS registry URL or lowercase DNS[:port]; got %q", raw)
	}
	return "https://" + u.Host, nil
}
