package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
	"golang.org/x/term"
)

// authedClient builds a client using the stored token, or errors (exit 2) if the
// user isn't logged in.
func authedClient() (*Client, error) {
	return authedClientForBase("")
}

func authedClientForBase(base string) (*Client, error) {
	tok := loadToken()
	if tok == "" {
		return nil, errAuth(errors.New("not logged in — " + authenticationHint()))
	}
	if base == "" {
		base = apiBase()
	}
	return NewClient(base, tok).WithKindChangeNotice(printKindChange), nil
}

// printKindChange says that a write replaced a key held as the other kind
// (ADR-20261128195037 §1.3). It goes to stderr so JSON output stays one
// document.
func printKindChange(key string, nowPlain bool) {
	from, to := "sealed", "plain"
	if !nowPlain {
		from, to = "plain", "sealed"
	}
	_, _ = fmt.Fprintf(osStderr, "%s was %s; it is now %s\n", key, from, to)
}

// authedClientWithDeployTimeout is the deploy-only variant of authedClient.
// It uses a longer HTTP timeout so the tarball upload leg doesn't get
// cut off at 30s when the source is large. Issue #64 D4.
func authedClientWithDeployTimeout(timeout time.Duration) (*Client, error) {
	tok := loadToken()
	if tok == "" {
		return nil, errAuth(errors.New("not logged in — " + authenticationHint()))
	}
	return NewClientWithDeployTimeout(apiBase(), tok, timeout).WithKindChangeNotice(printKindChange), nil
}

// cmdLogin implements `gregale login [--token T]` (UX §2.2). The
// browser-paste flow is the default UX; --token is the CI path
// (gap G5). On success writes the API key to the config file at
// 0600 perms (config.go::saveToken) so subsequent commands can use
// the bearer token without re-authenticating.
func cmdLogin(args []string) int {
	fs := newFlagSet("login", flag.ContinueOnError)
	fs.Usage = func() {
		if jsonOutput && !jsonUsageHelp {
			return
		}
		PrintUsage(os.Stderr, "usage: gregale login [--device | --token T | --token-stdin] [--insecure-storage]", "auth")
		fs.PrintDefaults()
	}
	token := fs.String("token", "", "API token (CI/non-interactive)")
	tokenStdin := fs.Bool("token-stdin", false, "read API token from stdin (CI/non-interactive)")
	device := fs.Bool("device", false, "sign in with a code typed in a browser on another computer (SSH, headless)")
	insecureStorage := fs.Bool("insecure-storage", false, "save the API key to a plaintext file readable only by you instead of the OS keychain (for WSL, containers and SSH hosts whose keyring is locked; same as GREGALE_KEYRING=off)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if *insecureStorage {
		loginInsecureStorage = true
		defer func() { loginInsecureStorage = false }()
	}
	if *tokenStdin {
		if *token != "" {
			return printErr("Invalid login flags", errors.New("--token and --token-stdin cannot be combined"))
		}
		value, err := readLoginTokenStdin()
		if err != nil {
			return printErr("Could not read token", err)
		}
		*token = value
	}
	// The token variable outranks every saved login, so a login saved now would never
	// be used. Passing the variable's own value (`login --token "$GREGALE_TOKEN"`)
	// stays allowed: later commands authenticate the same way either way.
	if env := envToken(); env != "" && *token != env {
		return printErr(envTokenName()+" is set", errEnvTokenShadowsLogin("gregale login"))
	}

	previousCredential := loginErrorCredential
	loginErrorCredential = *token
	defer func() { loginErrorCredential = previousCredential }()

	// CI path — unchanged behavior. Keep --token working so build
	// servers + scripts aren't broken by this change. Routes through
	// finalizeLogin so the UX §8 first-run quickstart fires for the
	// --token flag too (issue #65 D4 — signup ≡ login via API key
	// still needs the deploy-pointer nudge for fresh accounts).
	if *token != "" {
		client := NewClient(apiBase(), *token)
		acct, err := client.Whoami(context.Background())
		if err != nil {
			return printErr("Login failed", err)
		}
		// Use a fresh ctx for the quickstart probe; the --token
		// path is CI-shaped (no caller-supplied cancellation).
		probeCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		return finalizeLogin(probeCtx, client, *token, "", acct)
	}
	if nonInteractive {
		return printErr("Login requires a credential", errors.New("use login --token-stdin or login --token in non-interactive mode"))
	}
	if f, ok := osStdin.(*os.File); ok && f == os.Stdin && !stdinIsTTY() {
		return printErr("Login requires input", errors.New("use --token-stdin or --token in a non-interactive shell"))
	}

	// Interactive flow: one click in the browser (login_loopback.go), or the
	// typed code with --device and over SSH.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	return browserLogin(ctx, NewClient(apiBase(), ""), *device)
}

// readLoginTokenStdin reads `login --token-stdin`. Piped input is read whole
// (up to 64 KiB) as before; on a terminal the token is typed at a hidden
// prompt instead of echoing on screen.
func readLoginTokenStdin() (string, error) {
	var value string
	if readerIsTerminal(osStdin) {
		if nonInteractive {
			return "", errors.New("pipe the API token on stdin; --non-interactive disables the hidden prompt")
		}
		line, err := readInteractivePassword(bufio.NewReader(osStdin), "API token (input hidden): ")
		if err != nil {
			return "", fmt.Errorf("read API token: %w", err)
		}
		value = line
	} else {
		body, err := io.ReadAll(io.LimitReader(osStdin, 64*1024+1))
		if err != nil || len(body) > 64*1024 {
			return "", errors.New("stdin token exceeds 64 KiB or could not be read")
		}
		value = string(body)
	}
	if value = strings.TrimSpace(value); value == "" {
		return "", errors.New("stdin contains no API token")
	}
	return value, nil
}

// readerIsTerminal reports whether r is a file attached to a terminal.
func readerIsTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// errEnvTokenShadowsLogin explains why a command that saves a login refuses
// while a token variable is set.
func errEnvTokenShadowsLogin(command string) error {
	name := envTokenName()
	return fmt.Errorf("%s overrides any saved login, so later commands would keep using it instead of the login %s saves; run 'unset %s' and retry", name, command, name)
}

// waitForApproval polls /v1/cli-auth/exchange at 1s until the user
// approves the code in the browser or the server-stated expiry
// passes. Stops early on consumed (someone else exchanged this code
// on a different machine — race; tell the user).
//
// Spec §2.2: the CLI is the source of truth for the polling cadence;
// the server-side limit is 5 min (cliAuthCodeTTL in handlers_cli_auth.go).
// loginPollBackoff is the wait between cli-auth exchange attempts.
// Package-level so tests can shrink it; production keeps 1 s.
var loginPollBackoff = 1 * time.Second

func waitForApproval(ctx context.Context, c *Client, codeResp api.CliAuthCodeResponse) int {
	expiry, _ := time.Parse(time.RFC3339, codeResp.ExpiresAt)
	backoff := loginPollBackoff
	for {
		if !expiry.IsZero() && time.Now().After(expiry.Add(2*time.Second)) {
			return printCliLoginRecovery("Login code expired", nil, true)
		}
		select {
		case <-ctx.Done():
			return printErr("Login interrupted", ctx.Err())
		case <-time.After(backoff):
		}
		// The device code when the server issued one, else the code.
		resp, err := c.ExchangeCliAuthLogin(ctx, codeResp)
		if err == nil {
			return finalizeLogin(ctx, c, resp.Plaintext, resp.KeyID, resp.Account)
		}
		var ae *APIError
		if errors.As(err, &ae) {
			switch ae.Problem.Code {
			case api.CodeCliAuthPending:
				continue // keep polling
			case api.CodeCliAuthUnavailable:
				return printCliLoginRecovery("Login code unavailable", ae, true)
			default:
				return printErr("Login failed", err)
			}
		}
		// Network error — keep polling until the deadline so a
		// flaky TCP doesn't break the flow. Stops naturally when
		// expiry passes.
		continue
	}
}

// finalizeLogin writes the freshly-minted plaintext API key to disk
// and prints the success line. Shared by the one-click and typed-code
// flows and --token.
func finalizeLogin(ctx context.Context, c *Client, plaintext, managedKeyID string, acct api.AccountResponse) int {
	previousCredential := loginErrorCredential
	loginErrorCredential = plaintext
	defer func() { loginErrorCredential = previousCredential }()
	previous := currentManagedLogin()
	store, err := saveTokenStore(plaintext)
	if err != nil {
		return printErr("Could not save token", err)
	}
	if err := saveManagedSession(plaintext, managedKeyID, c.BaseURL()); err != nil {
		// Do not leave an untracked server credential behind when local
		// session metadata cannot be committed.
		if managedKeyID != "" {
			_ = NewClient(c.BaseURL(), plaintext).DeleteKey(ctx, managedKeyID)
		}
		deleteToken()
		return printErr("Could not save CLI session", err)
	}
	// The replaced login's CLI key would otherwise stay live for its full
	// lifetime with no local copy left to revoke it from.
	if previous.token != "" && previous.token != plaintext && previous.meta.KeyID != managedKeyID {
		revokeReplacedLogin(ctx, previous)
	}
	if env := envToken(); env != "" && env != plaintext {
		name := envTokenName()
		PrintWarn(osStderr, "%s is set and overrides the login just saved; unset %s to use it.", name, name)
	}
	if jsonOutput {
		return jsonOut(writeJSON(acct))
	}
	PrintOK(osStdout, "Logged in as %s (%s plan)", acct.Email, acct.Plan)
	_, _ = fmt.Fprintf(osStdout, "  Credentials: %s\n", store.describe())

	// First-run quickstart (UX §8, issue #65 D4). If the account has
	// no apps yet, name the one next step: the guided start, which
	// handles an existing project or offers a starter. A failing
	// ListApps is silent — login must not be blocked by transient API
	// issues.
	if apps, err := NewClient(c.BaseURL(), plaintext).ListApps(ctx); err == nil && len(apps) == 0 {
		_, _ = fmt.Fprintln(osStdout, "")
		// Deploys need a verified address. A fresh signup was told only to
		// deploy, and learned of the email from the refusal (fresh
		// onboarding test 2027-01-01).
		if current, err := NewClient(c.BaseURL(), plaintext).Whoami(ctx); err == nil && emailUnverified(current) {
			_, _ = fmt.Fprintln(osStdout, "You're in. Verify your email first; deploys need a verified address:")
			printVerifyEmailSteps(osStdout, current.Email)
			_, _ = fmt.Fprintln(osStdout, "Then deploy your first app:")
		} else {
			_, _ = fmt.Fprintln(osStdout, "You're in. Next step — deploy your first app:")
		}
		_, _ = fmt.Fprintf(osStdout, "  %s start\n", recoveryCLI())
	}
	return 0
}

// emailUnverified reports an account whose deploys are refused until its
// address is verified. The deadline is set only for those accounts, so a
// server that does not send email_verified is not read as "unverified".
func emailUnverified(account api.AccountResponse) bool {
	return !account.EmailVerified && account.EmailVerificationGraceEndsAt != nil
}

// printVerifyEmailSteps says how to verify an address, with or without the
// browser the account is signed in to.
func printVerifyEmailSteps(w io.Writer, email string) {
	_, _ = fmt.Fprintf(w, "  Open the link we sent to %s, or pass it to %s account email verify 'LINK'\n", email, recoveryCLI())
	_, _ = fmt.Fprintf(w, "  No email? Send a new one: %s account email verify\n", recoveryCLI())
}

func cmdLogout() int {
	// Revoke the saved login's own CLI key, never the token variable's credential.
	var revokeErr error
	if _, metaErr := loadManagedSession(); metaErr != nil {
		PrintWarn(os.Stderr, "Could not read CLI session metadata; the server credential may require manual revocation: %v", metaErr)
	} else if login := currentManagedLogin(); login.token != "" {
		revokeErr = revokeManagedLogin(context.Background(), login)
	}
	// Clear both stores (OS keychain + legacy plaintext file).
	// Best-effort: a stuck keychain must not block logout, and a
	// missing file is not an error. Issue #293.
	deleteToken()
	deleteAnonymousSession()
	clearManagedSession()
	if revokeErr != nil {
		return printErr("Logged out locally, but server revocation failed", revokeErr)
	}
	envActive := envToken() != ""
	if jsonOutput {
		receipt := map[string]bool{"logged_out": true}
		if envActive {
			receipt["faas_token_active"] = true
		}
		return jsonOut(writeJSON(receipt))
	}
	if envActive {
		PrintOK(osStdout, "Removed the saved login")
		name := envTokenName()
		PrintWarn(osStderr, "%s is still set, so commands keep authenticating with it; run 'unset %s' to log out completely.", name, name)
		return 0
	}
	PrintOK(osStdout, "Logged out")
	return 0
}

func cmdWhoami() int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	acct, err := client.Whoami(context.Background())
	if err != nil {
		return printErr("Could not read account", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(acct))
	}
	fmt.Printf("%s (%s plan, %s)\n", acct.Email, acct.Plan, acct.Status)
	return 0
}

func cmdApps(args []string) int {
	fs := newFlagSet("app list", flag.ContinueOnError)
	selector := addSelectorFlag(fs)
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var apps []api.AppResponse
	if *selector != "" {
		apps, err = selectedApps(context.Background(), client, *selector)
	} else {
		apps, err = client.ListApps(context.Background())
	}
	if err != nil {
		return printErr("Could not list apps", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(apps))
	}
	if len(apps) == 0 && *selector != "" {
		_, _ = fmt.Fprintf(osStdout, "No app matches %s\n", *selector)
		return 0
	}
	if len(apps) == 0 {
		// One line and one next action, as in the app picker. recoveryCLI
		// names a non-default profile, which is the account this listed.
		_, _ = fmt.Fprintf(osStdout, "No apps yet. Create one with %s start\n", recoveryCLI())
		return 0
	}
	// Header row + data rows. Deployment availability is separate from app
	// lifecycle status so apps with damaged deployment history are not
	// presented as runnable merely because their app row is active.
	// AUTH column (issue #695 / ADR-080) shows the app's
	// require_authn + public_auth_mode state in human-readable
	// form. The "since YYYY-MM-DD" suffix renders only when
	// auth_default_flipped_at is non-null — pre-flip apps
	// that have been grand-fathered by migration 00156.
	// Columns size to their widest cell: a fixed 10-column STATUS ran a
	// parked app's status into its deployment ("evicted_cold live", Hunt 12
	// H12-54).
	// A cache has no public URL or auth: its row names its private address
	// (prod hunt 2026-12-05 listed https://<cache>.gregale.app, a 404).
	caches := redisCacheNames(client)
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SLUG\tSTATUS\tDEPLOYMENT\tURL\tAUTH")
	for _, a := range apps {
		if caches[a.Slug] {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s (Redis cache, private)\t-\n", a.Slug, formatAppListStatus(a), formatAppDeploymentAvailability(a), api.ManagedValkeyAddr(a.Slug))
			continue
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", a.Slug, formatAppListStatus(a), formatAppDeploymentAvailability(a), canonicalAppURL(a), formatAppAuth(a))
	}
	_ = tw.Flush()
	return 0
}

// redisCacheNames are the account's Redis-compatible caches, by name. A
// failed read (an older apid, no cache access) lists none.
func redisCacheNames(client *Client) map[string]bool {
	list, err := client.ListRedisCaches(context.Background())
	if err != nil {
		return nil
	}
	names := make(map[string]bool, len(list.Caches))
	for _, cache := range list.Caches {
		names[cache.Name] = true
	}
	return names
}

// formatAppListStatus names a parked app "parked", as ps, inspect and the
// docs do, with the reason when known ("parked: liveness failed");
// evicted_cold is the stored status and stays in --json.
func formatAppListStatus(a api.AppResponse) string {
	if label := appParkedLabel(a); label != "" {
		return label
	}
	return a.Status
}

func formatAppDeploymentAvailability(a api.AppResponse) string {
	switch a.DeploymentAvailability {
	case api.AppDeploymentAvailabilityLive:
		return "live"
	case api.AppDeploymentAvailabilityMissing:
		return "NO LIVE DEPLOYMENT"
	default:
		return "-"
	}
}

// formatAppAuth (issue #695 / ADR-080) renders the AUTH column for
// the `gregale app list` table. Prefix matches the customer's
// observable auth state:
//
//	"AUTH: open"               — public, anonymous traffic allowed
//	                              (require_authn=false).
//	"AUTH: required"           — require_authn=true + public_auth_mode='open'.
//	                              Gateway demands a Bearer token but
//	                              accepts any — the bare pre-#477
//	                              chain (kept for Hobby compat).
//	"AUTH: bearer"             — require_authn=true + public_auth_mode='bearer'.
//	                              Pro/Scale default post-#695; gateway
//	                              validates the Bearer token against
//	                              the per-account API key table.
//	"AUTH: required + basic"   — require_authn=true + public_auth_mode='basic'
//	                              + a sealed basic-cred pair is set
//	                              (HasBasicCreds).
//
// The mode-aware branch is required: a Hobby bearer-shaped fixture
// (require_authn=true, public_auth_mode='open') and a Pro fresh
// default (require_authn=true, public_auth_mode='bearer') used to
// both print "AUTH: required" — the review caught the missing
// distinction. The order of cases matters: HasBasicCreds wins over
// Mode (a basic-mode app with no creds is misconfigured and the
// operator-facing surface still calls it out as basic).
//
// Suffix renders "since YYYY-MM-DD" only when auth_default_flipped_at
// is non-null (pre-flip apps grand-fathered by migration 00156).
func formatAppAuth(a api.AppResponse) string {
	var prefix string
	switch {
	case a.RequireAuthn && a.PublicAuth.Mode == api.AppPublicAuthModeBasic && a.PublicAuth.HasBasicCreds:
		prefix = "AUTH: required + basic"
	case a.RequireAuthn && a.PublicAuth.Mode == api.AppPublicAuthModeBearer:
		prefix = "AUTH: bearer"
	case a.RequireAuthn:
		prefix = "AUTH: required"
	default:
		prefix = "AUTH: open"
	}
	if a.AuthDefaultFlippedAt == nil {
		return prefix
	}
	return fmt.Sprintf("%s · since %s", prefix, a.AuthDefaultFlippedAt.UTC().Format("2006-01-02"))
}

// deriveName uses the current directory as the default app slug (UX §2.3).
func deriveName() string {
	wd, err := os.Getwd()
	if err != nil {
		return appSlugFallback
	}
	return sanitizeSlug(filepath.Base(wd))
}

// sanitizeSlug lowercases and strips a directory name into a valid slug shape.
func sanitizeSlug(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == ' ' || r == '.':
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) < 3 {
		out = "app-" + out
	}
	if len(out) > 40 {
		out = out[:40]
	}
	return strings.Trim(out, "-")
}

// withoutRepeatedTitle drops a detail's opening restatement of the title,
// so "Not logged in" over "not logged in — Run gregale login, then retry."
// renders the next action once.
func withoutRepeatedTitle(title, detail string) string {
	for _, sep := range []string{" — ", ": "} {
		if head, rest, ok := strings.Cut(detail, sep); ok && rest != "" && strings.EqualFold(head, title) {
			return rest
		}
	}
	return detail
}

// printErr renders an error in the CLI's shape and returns the exit code (UX §3).
// Under --json (issue #64 D1), it dumps the raw RFC 7807 Problem body to
// stderr instead of the three-line render so scripts can `jq .code`.
// Otherwise (UX §3.2), the leading `✗` glyph is dropped when stdout is
// not a TTY or NO_COLOR is set; the body of each line is unchanged.
func printErr(title string, err error) int {
	if flagHelpPrinted {
		// The parse failure that carried --help already answered it.
		return 1
	}
	// ADR-20261112223000 §5: after the error, point a coding agent at the
	// guide. Stderr only; nothing for people or JSON.
	defer printAgentHint(osStderr)
	if errors.Is(err, context.Canceled) {
		var recovery *deployRecoveryError
		if !errors.As(err, &recovery) {
			problem := diagnosticProblem(transportProblem(err))
			if jsonOutput {
				_ = writeJSONProblemForError(os.Stderr, problem, 130, err)
			} else {
				renderAPIError(osStderr, &APIError{Problem: problem})
			}
			return 130
		}
	}
	var recovery *deployRecoveryError
	if errors.As(err, &recovery) {
		return renderDeployRecoveryError(title, recovery)
	}
	// Strict secret-scan dispatch (PR-A v2): extract the typed error
	// BEFORE the nested-marker-hint branch so the JSON envelope carries
	// the full findings array (under `extra.findings`) plus a
	// `extra.hint` line for programmatic consumers. Text mode emits
	// one line per finding under the title. Both modes return exit
	// code 1; callers that want to distinguish strict-scan-rejected
	// from a 4xx API rejection can route on the JSON envelope's
	// `code` ("secret_scan_strict").
	var strictErr *StrictSecretScanError
	hasStrict := errors.As(err, &strictErr)
	// Issue #744 / ADR-086: extract the nested-marker workspace hint
	// from the error chain BEFORE the jsonOutput branch so both modes
	// can route it to stderr. The hint must NEVER appear on stdout (it
	// would corrupt `gregale deploy --json | jq`), so JSON mode prints
	// only the envelope with its hint field; text mode
	// appends the hint to the existing PrintFail line.
	var hintErr *NestedMarkerHintError
	hasHint := errors.As(err, &hintErr)
	var ec *exitErr
	hasExit := errors.As(err, &ec)
	if hasStrict {
		return renderStrictSecretScanError(title, strictErr)
	}
	if jsonOutput {
		var ae *APIError
		if errors.As(err, &ae) {
			problem := ae.Problem
			if hasHint {
				problem.Hint = strings.TrimSpace(problem.Hint + " " + hintErr.Hint)
			}
			_ = writeJSONProblemForError(os.Stderr, diagnosticProblem(problem), exitCodeForStatus(problem.Status), err)
			return exitCodeForStatus(ae.Problem.Status)
		}
		// Non-API errors — synthesise a Problem so scripts still see a
		// parseable JSON line on stderr. Keep local validation/file
		// failures as user errors (exit 1), while transport failures
		// retain the platform/infra exit 3 classification.
		platformErr := isTransportError(err)
		problem := api.Problem{Status: 400, Code: "invalid_request", Title: title, Detail: redactErrorText(err.Error())}
		if platformErr {
			problem = transportProblem(err)
		}
		if hasExit && ec.code == 2 {
			problem.Status = 401
			problem.Code = "unauthorized"
			problem.Hint = authenticationHint()
		}
		if hasHint {
			problem.Hint = strings.TrimSpace(problem.Hint + " " + hintErr.Hint)
		}
		code := 1
		if hasExit {
			code = ec.code
		} else if platformErr {
			code = 3
		}
		advice := jsonInputDiagnostic(err)
		if advice == nil {
			advice = commandErrorDiagnostic(err)
		}
		_ = writeJSONProblemForErrorWithCLI(os.Stderr, diagnosticProblem(problem), code, err, advice)
		if hasExit {
			return ec.code
		}
		if platformErr {
			return 3
		}
		return 1
	}
	var ae *APIError
	if errors.As(err, &ae) {
		renderAPIError(osStderr, ae)
		if hasHint {
			PrintWarn(osStderr, "%s", redactErrorText(hintErr.Hint))
		}
		return exitCodeForStatus(ae.Problem.Status)
	}
	if hasExit {
		PrintFail(osStderr, "%s\n  %s", redactErrorText(title), redactErrorText(withoutRepeatedTitle(title, ec.msg)))
		if hasHint {
			PrintWarn(osStderr, "%s", redactErrorText(hintErr.Hint))
		}
		return ec.code
	}
	if isTransportError(err) {
		problem := transportProblem(err)
		renderAPIError(osStderr, &APIError{Problem: problem})
		if hasHint {
			PrintWarn(osStderr, "%s", redactErrorText(hintErr.Hint))
		}
		return 3
	}
	if hasHint {
		// The hint replaces the title — the bare error message already
		// encodes the cwd + reasons (e.g. "no deployable source found in
		// <dir>: expected package.json, ..."), and the title is the
		// same string the caller passed in. Rendering both would
		// duplicate the cwd in the customer-visible output (issue #744
		// review finding). The hint is the actionable next step; the
		// error text is the context; the title is dropped.
		PrintFail(osStderr, "%s\n  %s", redactErrorText(err.Error()), redactErrorText(hintErr.Hint))
		return 1
	}
	PrintFail(osStderr, "%s\n  %s", redactErrorText(title), redactErrorText(err.Error()))
	return 1
}

const transportErrorCode = "transport_error"

// submitsDeployments reports whether a command path can submit or change a
// deployment, so a lost reply may hide an accepted release. Only these
// commands tell the user to inspect deployment status before retrying.
func submitsDeployments(path string) bool {
	switch first, _, _ := strings.Cut(path, " "); first {
	case "deploy", "start", "resume", "promote", "dev", "rollback", "init", "deploys", "deployment", "deployments", "traffic", "canary", "preview", "rollouts", "sites":
		return true
	}
	switch path {
	case "mcp deploy", "data-api deploy", "data-api release", "projects apply", "projects promote":
		return true
	}
	return false
}

// transportProblem gives network failures the same stable, actionable shape
// in human and JSON output. Keeping this client-local avoids pretending the
// server returned a Problem when the request never reached it.
func transportProblem(err error) api.Problem {
	detail := "The Gregale API could not be reached."
	hint := "Check your network connection and " + envAPIName() + " endpoint; run gregale config profile check."
	canceledHint := "Canceling the CLI request does not guarantee the server stopped it; check the result before retrying a change."
	if submitsDeployments(invokedCommandPath) {
		hint += " Inspect deployment status before retrying a deploy."
		canceledHint = "Inspect deployment status before retrying a deploy; canceling the CLI request does not guarantee the server stopped it."
	}
	var dns *net.DNSError
	var unknownCA x509.UnknownAuthorityError
	var invalidCertificate x509.CertificateInvalidError
	var hostname x509.HostnameError
	var tlsHeader tls.RecordHeaderError
	var network net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		detail = "The request timed out before the Gregale API responded."
	case errors.Is(err, context.Canceled):
		detail = "The request was canceled before the Gregale API responded."
		hint = canceledHint
	case errors.As(err, &network) && network.Timeout():
		detail = "The request timed out before the Gregale API responded."
	case errors.As(err, &dns):
		detail = "The Gregale API hostname could not be resolved."
		hint = "Check the selected profile's endpoint, " + envAPIName() + " override, and DNS connectivity with gregale config profile check."
	case errors.As(err, &unknownCA) || errors.As(err, &invalidCertificate) || errors.As(err, &hostname) || errors.As(err, &tlsHeader):
		detail = "The Gregale API TLS connection could not be verified or established."
		hint = "Check the HTTPS endpoint and trusted certificates with gregale config profile check."
	default:
		cause := err
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Err != nil {
			cause = urlErr.Err
		}
		if cause != nil {
			message := strings.Join(strings.Fields(cause.Error()), " ")
			if len(message) > 240 {
				message = safetext.Truncate(message, 237) + "..."
			}
			if message != "" {
				detail = "The Gregale API could not be reached: " + message
			}
		}
	}
	problem := api.Problem{
		Status: http.StatusServiceUnavailable,
		Code:   transportErrorCode,
		Title:  "Could not reach Gregale",
		Detail: detail,
		Hint:   hint,
	}
	if errors.Is(err, context.Canceled) {
		problem.Title = "Canceled" // Ctrl-C is not an outage
	}
	return problem
}

// isTransportError distinguishes an SDK/network failure from a local
// validation or filesystem error before printErr assigns the JSON exit
// contract. net/http wraps transport failures in *url.Error; the net.Error
// and context checks also cover direct callers and cancellation paths.
func isTransportError(err error) bool {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}
	// Filesystem errors implement net.Error's Timeout method too. Keep local
	// export failures out of the API transport classification.
	var pathErr *os.PathError
	var linkErr *os.LinkError
	if errors.As(err, &pathErr) || errors.As(err, &linkErr) {
		return false
	}
	// So does a malformed address or CIDR that a flag carried (prod hunt r150).
	var parseErr *net.ParseError
	var addrErr *net.AddrError
	if errors.As(err, &parseErr) || errors.As(err, &addrErr) {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// renderStrictSecretScanError is the dispatch target for *StrictSecretScanError.
// Two output shapes:
//
//   - Text mode: prints the title, then one line per finding
//     (file:line [provider] snippet), then the hint line. Goes to
//     stderr; returns 1.
//
//   - JSON mode: synthesises a 422 Problem with
//     code=secret_scan_strict, the full findings array under
//     `secret_findings`, and the hint under `secret_hint`, then
//     writeJSONProblem. Returns 1 so CI pipelines see a non-zero
//     exit and can route on the envelope code.
//
// Both modes share the Problem-shape contract so a CI script can
// `jq -r '.code'` regardless of which side fired.
func renderStrictSecretScanError(title string, e *StrictSecretScanError) int {
	if e == nil {
		PrintFail(osStderr, "%s\n  unknown strict-scan error", title)
		return 1
	}
	if jsonOutput {
		findings := make([]api.SecretFinding, 0, len(e.Findings))
		for _, f := range e.Findings {
			findings = append(findings, api.SecretFinding{
				File:     f.File,
				Line:     f.Line,
				Key:      f.Key,
				Provider: f.Provider,
				Severity: f.Severity.String(),
				Snippet:  f.Snippet,
			})
		}
		_ = writeJSONProblemWithExit(os.Stderr, api.Problem{
			Status:         422,
			Code:           api.CodeSecretScanStrict,
			Title:          title,
			Detail:         fmt.Sprintf("%d secret-shaped value(s) found", len(findings)),
			SecretFindings: findings,
			SecretHint:     e.Hint,
			DocsURL:        docsURLForCode(api.CodeSecretScanStrict),
		}, 1)
		return 1
	}
	PrintFail(osStderr, "%s", title)
	for _, f := range e.Findings {
		// text/lint tripwire-safe (no glyph literals): format is
		// `file:line [provider] snippet` mirroring the .env warning
		// shape from renderSecretScanWarnings so customers see a
		// consistent format across both modes.
		PrintWarn(osStderr, "  %s:%d [%s] %s", f.File, f.Line, f.Provider, f.Snippet)
	}
	if e.Hint != "" {
		PrintWarn(osStderr, "%s", e.Hint)
	}
	return 1
}

// renderAPIError is the single presentation path for *APIError.
// Delegates to RenderTitle/RenderDocsRow in output.go so the gate
// (output.go) owns every literal ✓/✗/→ string in the package —
// lint_tripwires_test.go::TestLintTripwire_NoGlyphLiteralOutsideOutput
// then has a single allow-listed file to audit.
//
// When Problem.DocsURL is empty but Problem.Code is non-empty, the
// docs row is synthesised from docsURLForCode(Code) so UX §3.3 holds
// even for codes the server didn't decorate with WithDocs. Skipping
// the row entirely (as the older renderer did) breaks the three-line
// contract on its most common paths.
func renderAPIError(w io.Writer, e *APIError) {
	if e == nil {
		return
	}
	p := diagnosticProblem(e.Problem)
	if p.DocsURL != "" {
		p.DocsURL = normalizeDocsURL(p.DocsURL)
	}
	if p.DocsURL == "" && p.Code != "" {
		p.DocsURL = docsURLForCode(p.Code)
	}
	RenderTitle(w, p.Title)
	// Detail row has no glyph — direct write is intentional. Routing
	// through a no-op RenderDetailRow would only mirror the formatter,
	// not add behaviour; the asymmetry keeps the gate's job small.
	// Fprintf error intentionally discarded (same convention as the
	// rest of cmd/gregale — see output.go::writeStatus).
	if p.Detail != "" {
		_, _ = fmt.Fprintf(w, "  %s\n", p.Detail)
	}
	if id := problemRequestID(p); id != "" {
		_, _ = fmt.Fprintf(w, "  Request ID: %s\n", id)
	}
	if gate := p.PromotionBackupGate; gate != nil {
		for _, blocker := range gate.Blockers {
			_, _ = fmt.Fprintf(w, "  PostgreSQL %s: %s [%s]\n", blocker.DatabaseID, blocker.Status, blocker.Code)
			for _, binding := range blocker.Bindings {
				_, _ = fmt.Fprintf(w, "    %s / %s\n", binding.WorkloadSlug, binding.EnvironmentKey)
			}
			if blocker.Action != nil {
				_, _ = fmt.Fprintf(w, "    %s\n", strings.Join(blocker.Action.CommandArgs, " "))
			}
		}
	}
	if check := p.PromotionSchemaCheck; check != nil {
		renderPromotionSchemaObservation(w, "at admission", *check, true)
	}
	if p.BindingsCheck != nil {
		for _, blocker := range p.BindingsCheck.Blockers {
			_, _ = fmt.Fprintf(w, "  %s: %s", blocker.Code, blocker.Message)
			if blocker.Binding != "" {
				_, _ = fmt.Fprintf(w, " (binding=%s scope=%s)", blocker.Binding, blocker.Scope)
			}
			_, _ = fmt.Fprintln(w)
		}
	}
	// A server-side secret scan names what matched; without these rows the
	// customer saw only "Secret-shaped values found" and could not tell which
	// file or line to fix (production-us hunt #9). Same `file:line [provider]
	// snippet` shape as the client-side strict scan.
	for _, f := range p.SecretFindings {
		_, _ = fmt.Fprintf(w, "  %s:%d [%s] %s\n", f.File, f.Line, f.Provider, f.Snippet)
	}
	for _, f := range p.ToolScanFindings {
		_, _ = fmt.Fprintf(w, "  %s\n", toolScanFindingLine(f))
	}
	if p.RetryAfterSeconds != nil {
		retryAfter := time.Duration(*p.RetryAfterSeconds) * time.Second
		_, _ = fmt.Fprintf(w, "  Retry after: %s (%d seconds)\n", retryAfter, *p.RetryAfterSeconds)
	}
	// Billing hand-off URLs (402 CodePayment). The provider-neutral
	// checkout_url wins; the portal URL is the fallback for accounts
	// that already hold a subscription. Without these rows a customer
	// on a Free plan had no way to reach checkout from the terminal.
	if p.CheckoutURL != "" {
		_, _ = fmt.Fprintf(w, "  Checkout: %s\n", p.CheckoutURL)
	} else if p.BillingPortalURL != "" {
		_, _ = fmt.Fprintf(w, "  Billing portal: %s\n", p.BillingPortalURL)
	}
	if up := p.PlanUpgrade; up != nil {
		_, _ = fmt.Fprintf(w, "  Upgrade: the %s plan allows this, %s a month before tax: %s\n", up.Plan, api.FormatBillingCents(up.MonthlyPriceCents), planUpgradeCommand(up))
	}
	// An agent key's request that needs a person's approval names the page
	// where they decide it (ADR-20261104140058 §6).
	if a := p.AgentApproval; a != nil && a.ReviewURL != "" && p.Code == api.CodeApprovalRequired {
		_, _ = fmt.Fprintf(w, "  Review: %s\n", a.ReviewURL)
		_, _ = fmt.Fprintln(w, "  Run the command again with 'gregale --wait-for-approval ...' to wait for the decision.")
	}
	// Error-explanations cluster (spec §6.4 amendment 1): surface
	// the customer-facing hint / why / fix / relevant_logs block
	// in the same order the whycopy catalog row lists them. Each
	// new row is gated on a non-empty value so the legacy 3-line
	// shape (Title / Detail / DocsURL) is unchanged for codes that
	// the cluster did not catalog yet. The renderers are the
	// glyph-discipline-aware helpers in output.go (the central
	// glyph table tripwire at lint_tripwires_test.go:138 pins the
	// glyphs to a single declaration site).
	if p.Hint != "" {
		RenderHintRow(w, p.Hint)
	}
	if p.Why != "" {
		RenderWhyRow(w, p.Why)
	}
	if p.Fix != "" {
		RenderFixRow(w, p.Fix)
	}
	if len(p.RelevantLogs) > 0 {
		RenderRelevantLogs(w, p.RelevantLogs)
	}
	if p.DocsURL != "" {
		RenderDocsRow(w, p.DocsURL)
	}
}

func exitCodeForStatus(status int) int {
	switch {
	case status == 401:
		return 2
	case status == 403:
		return 6
	case status == 404 || status == 410:
		return 4
	case status == 409 || status == 412:
		return 5
	case status == 501:
		// A feature this installation does not run answers 501; retrying
		// cannot help, but exit 3 (temporary_failure) told scripts and agents
		// to retry (prod hunt r43: `run --image` on prod).
		return 1
	case status == 408 || status == 429 || status >= 500:
		return 3
	default:
		return 1
	}
}

// exitErr carries an explicit exit code for non-API errors.
type exitErr struct {
	msg  string
	code int
}

func (e *exitErr) Error() string { return e.msg }

func errAuth(err error) error { return &exitErr{msg: err.Error(), code: 2} }
