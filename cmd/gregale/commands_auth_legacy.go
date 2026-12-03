package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// `gregale auth legacy` (ADR-20261130090000 slice 2) lets users imported
// from Cognito or Auth0 sign in with their old password until a cutoff: the
// Auth app checks a password it does not hold against the old provider, then
// keeps it. The settings are the Auth app's AUTH_LEGACY_* secrets.

const authLegacyUsage = "usage: gregale auth legacy show NAME | gregale auth legacy send-resets NAME [--provider P] [--dry-run] | gregale auth legacy set NAME --provider cognito --region REGION --client-id ID [--client-secret-stdin] --until DATE | gregale auth legacy set NAME --provider auth0 --domain DOMAIN --client-id ID --client-secret-stdin [--connection NAME] --until DATE | gregale auth legacy off NAME"

const authLegacyPrefix = "AUTH_LEGACY_"

var (
	authLegacyRegion = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]$`)
	authLegacyHost   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	authLegacyClient = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
	authLegacyConn   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

type authLegacyFlags struct {
	provider, region, domain, clientID, connection, until string
	secretStdin                                           bool
}

func cmdAuthLegacy(args []string) int {
	verb := ""
	if len(args) > 0 {
		verb, args = args[0], args[1:]
	}
	if verb == "send-resets" {
		return cmdAuthLegacySendResets(args)
	}
	if verb != "show" && verb != "set" && verb != "off" {
		PrintUsage(os.Stderr, authLegacyUsage, "auth")
		return 1
	}
	fs := newFlagSet("auth legacy "+verb, flag.ContinueOnError)
	scope := fs.String("scope", api.DefaultEnvScope, "environment scope")
	var f authLegacyFlags
	fs.StringVar(&f.provider, "provider", "", "the provider users were imported from: cognito or auth0")
	fs.StringVar(&f.region, "region", "", "the Cognito user pool's AWS region")
	fs.StringVar(&f.domain, "domain", "", "your Auth0 domain, such as example.us.auth0.com")
	fs.StringVar(&f.clientID, "client-id", "", "the Cognito app client or Auth0 application ID")
	fs.StringVar(&f.connection, "connection", "", "the Auth0 database connection (default Username-Password-Authentication)")
	fs.StringVar(&f.until, "until", "", "stop asking the old provider at this date (YYYY-MM-DD) or RFC 3339 time")
	fs.BoolVar(&f.secretStdin, "client-secret-stdin", false, "read the client secret from stdin (prompted on a terminal)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) || api.ValidateScope(*scope) != nil {
		PrintUsage(os.Stderr, authLegacyUsage, "auth")
		return 1
	}
	var set map[string]string
	if verb == "set" {
		var err error
		if set, err = f.secrets(time.Now()); err != nil {
			return printErr("Invalid legacy sign-in settings", err)
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	app, err := client.GetApp(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not find the Auth app", err)
	}
	if verb == "show" {
		return showAuthLegacy(ctx, app)
	}
	return applyAuthLegacy(ctx, client, app, *scope, set)
}

// secrets turns the flags into the AUTH_LEGACY_* secrets, checked as the
// Auth app checks them so a typo does not stop the app at its next start.
func (f authLegacyFlags) secrets(now time.Time) (map[string]string, error) {
	until, err := parseAuthLegacyUntil(f.until, now)
	if err != nil {
		return nil, err
	}
	if !authLegacyClient.MatchString(f.clientID) {
		return nil, errors.New("--client-id is required")
	}
	set := map[string]string{"AUTH_LEGACY_PROVIDER": f.provider, "AUTH_LEGACY_UNTIL": until.Format(time.RFC3339), "AUTH_LEGACY_CLIENT_ID": f.clientID}
	switch f.provider {
	case "cognito":
		if !authLegacyRegion.MatchString(f.region) {
			return nil, errors.New("--region must be the user pool's AWS region, such as us-east-1")
		}
		if f.domain != "" || f.connection != "" {
			return nil, errors.New("--domain and --connection are for auth0")
		}
		set["AUTH_LEGACY_COGNITO_REGION"] = f.region
	case "auth0":
		domain := strings.ToLower(f.domain)
		if len(domain) > 253 || !authLegacyHost.MatchString(domain) {
			return nil, errors.New("--domain must be your Auth0 domain, such as example.us.auth0.com")
		}
		if f.region != "" {
			return nil, errors.New("--region is for cognito")
		}
		if f.connection != "" && !authLegacyConn.MatchString(f.connection) {
			return nil, errors.New("--connection must be an Auth0 connection name")
		}
		if !f.secretStdin {
			return nil, errors.New("auth0 needs the application's client secret: pass --client-secret-stdin")
		}
		set["AUTH_LEGACY_AUTH0_DOMAIN"] = domain
		if f.connection != "" {
			set["AUTH_LEGACY_AUTH0_CONNECTION"] = f.connection
		}
	default:
		return nil, errors.New("--provider must be cognito or auth0")
	}
	if f.secretStdin {
		secret, _, err := readRealtimeEndpointSecret("", true, "client-secret", "Client secret: ", api.AuthLegacyClientSecretMaxBytes, true)
		if err != nil {
			return nil, err
		}
		if secret == "" || strings.ContainsAny(secret, " \t\r\n") {
			return nil, errors.New("the client secret is empty or holds whitespace")
		}
		set["AUTH_LEGACY_CLIENT_SECRET"] = secret
	}
	return set, nil
}

// parseAuthLegacyUntil reads a future cutoff within AuthLegacySignInMaxDays.
func parseAuthLegacyUntil(value string, now time.Time) (time.Time, error) {
	until, err := time.Parse(time.RFC3339, value)
	if err != nil {
		until, err = time.Parse(time.DateOnly, value)
	}
	if err != nil {
		return time.Time{}, errors.New("--until must be a date (YYYY-MM-DD) or an RFC 3339 time")
	}
	if !until.After(now) || until.After(now.AddDate(0, 0, api.AuthLegacySignInMaxDays)) {
		return time.Time{}, fmt.Errorf("--until must be in the next %d days", api.AuthLegacySignInMaxDays)
	}
	return until.UTC(), nil
}

// applyAuthLegacy replaces every AUTH_LEGACY_* secret with set (none for
// off), so no stale client secret is left behind, and restarts the app.
func applyAuthLegacy(ctx context.Context, client *api.Client, app api.AppResponse, scope string, set map[string]string) int {
	list, err := client.ListSecretsWithScope(ctx, app.Slug, scope)
	if err != nil {
		return printErr("Could not update legacy sign-in", err)
	}
	unset := []string{}
	for _, secret := range list.Secrets {
		if _, kept := set[secret.Key]; strings.HasPrefix(secret.Key, authLegacyPrefix) && !kept && (secret.Scope == "" || secret.Scope == scope) {
			unset = append(unset, secret.Key)
		}
	}
	if set == nil && len(unset) == 0 {
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"app": app.Slug, "enabled": false, "changed": false}))
		}
		PrintOK(osStdout, "%s does not check passwords with an old provider; nothing to change", app.Slug)
		return 0
	}
	if err := applyAuthSecrets(ctx, client, app.Slug, scope, set, unset); err != nil {
		return printErr("Could not update legacy sign-in", err)
	}
	restartAuthApp(ctx, client, app.Slug)
	if jsonOutput {
		result := map[string]any{"app": app.Slug, "enabled": set != nil}
		if set != nil {
			result["provider"], result["until"] = set["AUTH_LEGACY_PROVIDER"], set["AUTH_LEGACY_UNTIL"]
		}
		return jsonOut(writeJSON(result))
	}
	if set == nil {
		PrintOK(osStdout, "Stopped checking passwords with the old provider for %s", app.Slug)
		return 0
	}
	PrintOK(osStdout, "%s checks imported users' passwords with %s until %s; it restarts to apply it", app.Slug, set["AUTH_LEGACY_PROVIDER"], set["AUTH_LEGACY_UNTIL"])
	if set["AUTH_LEGACY_PROVIDER"] == "auth0" {
		_, _ = fmt.Fprintln(osStdout, "In Auth0, allow the Password grant for this application and turn on \"Trust Token Endpoint IP Header\".")
	} else {
		_, _ = fmt.Fprintln(osStdout, "In Cognito, allow ALLOW_USER_PASSWORD_AUTH for this app client.")
	}
	return 0
}

func showAuthLegacy(ctx context.Context, app api.AppResponse) int {
	settings, err := fetchAuthSettings(ctx, app)
	if err != nil {
		return printErr("Could not read the Auth app's settings", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"app": app.Slug, "legacy_sign_in": settings.LegacySignIn}))
	}
	if settings.LegacySignIn == nil {
		PrintOK(osStdout, "%s does not check passwords with an old provider", app.Slug)
		return 0
	}
	PrintOK(osStdout, "%s checks imported users' passwords with %s until %s", app.Slug, settings.LegacySignIn.Provider, settings.LegacySignIn.Until)
	return 0
}
