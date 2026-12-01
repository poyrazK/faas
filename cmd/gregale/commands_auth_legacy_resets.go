package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// `gregale auth legacy send-resets` (ADR-20261130090000 slice 3) emails a
// password reset link to every imported user who still has no password, a
// batch per request, then stops checking passwords with the old provider.

const authLegacyResetsUsage = "usage: gregale auth legacy send-resets NAME [--provider auth0|clerk|cognito] [--redirect-to URL] [--dry-run] [--keep-legacy] [--admin-key-stdin] [--scope SCOPE]"

type authLegacyResetsResult struct {
	App         string                `json:"app"`
	DryRun      bool                  `json:"dry_run,omitempty"`
	Users       int                   `json:"users"`
	Sent        int                   `json:"sent"`
	Failed      []authLegacyResetFail `json:"failed"`
	NoEmail     int                   `json:"no_email"`
	LegacyOff   bool                  `json:"legacy_sign_in_off,omitempty"`
	StoppedNext string                `json:"stopped_at,omitempty"`
}

type authLegacyResetFail struct {
	ID   string `json:"id"`
	Code string `json:"code"`
}

func cmdAuthLegacySendResets(args []string) int {
	fs := newFlagSet("auth legacy send-resets", flag.ContinueOnError)
	provider := fs.String("provider", "", "only users imported from this provider")
	redirectTo := fs.String("redirect-to", "", "where the reset link lands (one of the app's redirect URLs)")
	dryRun := fs.Bool("dry-run", false, "count the users without emailing them")
	keepLegacy := fs.Bool("keep-legacy", false, "keep checking passwords with the old provider afterwards")
	keyStdin := fs.Bool("admin-key-stdin", false, "read the admin key from stdin (prompted on a terminal)")
	scope := fs.String("scope", api.DefaultEnvScope, "environment scope of the AUTH_LEGACY_* settings")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) || api.ValidateScope(*scope) != nil || (*provider != "" && *provider != "auth0" && *provider != "clerk" && *provider != "cognito") {
		PrintUsage(os.Stderr, authLegacyResetsUsage, "auth")
		return 1
	}
	origin, key, code := authAdminTarget(fs.Arg(0), *keyStdin)
	if code != 0 {
		return code
	}
	result, err := sendAuthLegacyResets(origin, key, *provider, *redirectTo, *dryRun)
	result.App = fs.Arg(0)
	if err != nil {
		PrintWarn(osStderr, "stopped after %d emails: %v; run the command again to continue", result.Sent, err)
		return renderAuthLegacyResets(result, 1)
	}
	// The old provider's check stays on for anyone a link did not reach:
	// failed emails (run the command again once fixed), users with no email,
	// and other providers' users when --provider picked one.
	keep := *dryRun || *keepLegacy
	switch {
	case keep:
	case len(result.Failed) > 0:
		PrintWarn(osStderr, "%d emails failed, so passwords are still checked with the old provider; fix them and run the command again", len(result.Failed))
	case result.NoEmail > 0:
		PrintWarn(osStderr, "%d imported users have no email for a reset link, so passwords are still checked with the old provider; run `gregale auth legacy off %s` when they have signed in or no longer need it", result.NoEmail, fs.Arg(0))
	case *provider != "":
		PrintWarn(osStderr, "passwords are still checked with the old provider, since --provider sent links to %s users only; run `gregale auth legacy off %s` when every provider's users are done", *provider, fs.Arg(0))
	}
	if !keep && len(result.Failed) == 0 && result.NoEmail == 0 && *provider == "" {
		if result.LegacyOff, err = turnAuthLegacyOff(fs.Arg(0), *scope); err != nil {
			PrintWarn(osStderr, "could not stop checking passwords with the old provider: %v; run `gregale auth legacy off %s`", err, fs.Arg(0))
		}
	}
	return renderAuthLegacyResets(result, 0)
}

// sendAuthLegacyResets asks the Auth app for one batch after another until
// it reports no next cursor. The Auth app marks each user it emails and
// picks only unmarked ones, so running the command again after a stop only
// reaches those left; the cursor moves past failed users within one run.
func sendAuthLegacyResets(origin, key, provider, redirectTo string, dryRun bool) (authLegacyResetsResult, error) {
	result := authLegacyResetsResult{DryRun: dryRun, Failed: []authLegacyResetFail{}}
	body := map[string]any{"provider": provider, "dry_run": dryRun}
	if redirectTo != "" {
		body["redirect_to"] = redirectTo
	}
	for {
		var batch struct {
			Users   int                   `json:"users"`
			Sent    int                   `json:"sent"`
			Failed  []authLegacyResetFail `json:"failed"`
			Next    *string               `json:"next"`
			NoEmail *int                  `json:"no_email"`
		}
		if err := authAdminRequest(origin, key, "/admin/v1/users/legacy-resets", body, &batch); err != nil {
			if next, ok := body["after"].(string); ok {
				result.StoppedNext = next
			}
			return result, err
		}
		result.Users += batch.Users
		result.Sent += batch.Sent
		result.Failed = append(result.Failed, batch.Failed...)
		if batch.NoEmail != nil {
			result.NoEmail = *batch.NoEmail
		}
		if batch.Next == nil {
			return result, nil
		}
		body["after"] = *batch.Next
	}
}

// turnAuthLegacyOff removes the AUTH_LEGACY_* settings when there are any,
// and restarts the app; it reports whether it did.
func turnAuthLegacyOff(slug, scope string) (bool, error) {
	client, err := authedClient()
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	list, err := client.ListSecretsWithScope(ctx, slug, scope)
	if err != nil {
		return false, err
	}
	unset := []string{}
	for _, secret := range list.Secrets {
		if strings.HasPrefix(secret.Key, authLegacyPrefix) && (secret.Scope == "" || secret.Scope == scope) {
			unset = append(unset, secret.Key)
		}
	}
	if len(unset) == 0 {
		return false, nil
	}
	if err := applyAuthSecrets(ctx, client, slug, scope, nil, unset); err != nil {
		return false, err
	}
	restartAuthApp(ctx, client, slug)
	return true, nil
}

func renderAuthLegacyResets(result authLegacyResetsResult, code int) int {
	if len(result.Failed) > 0 {
		code = 1
	}
	if jsonOutput {
		if out := jsonOut(writeJSON(result)); out != 0 {
			return out
		}
		return code
	}
	if result.DryRun {
		PrintOK(osStdout, "%d imported users have no password and would get a reset link", result.Users)
		if result.NoEmail > 0 {
			_, _ = fmt.Fprintf(osStdout, "  %d more have no email address and cannot get one\n", result.NoEmail)
		}
		return code
	}
	PrintOK(osStdout, "Emailed a reset link to %d of %d imported users without a password", result.Sent, result.Users)
	for _, failed := range result.Failed {
		_, _ = fmt.Fprintf(osStdout, "  user %s: %s\n", failed.ID, failed.Code)
	}
	if result.LegacyOff {
		_, _ = fmt.Fprintln(osStdout, "  Stopped checking passwords with the old provider; the app restarts to apply it")
	}
	return code
}
